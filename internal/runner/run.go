package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/engine"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

// finishTimeout - бюджет на восстановление стенда, когда внешний ctx уже
// отменён (Ctrl+C). Resolve-шаги идут последовательно по трём контейнерам
// через docker exec: 10s на нагруженной машине может не хватить, и половина
// стенда останется сломанной.
const finishTimeout = 30 * time.Second

const (
	cmdHint   = "hint"
	cmdDone   = "done"
	cmdGiveUp = "giveup"
	cmdQuit   = "quit"
)

// Options задаёт окружение одного запуска. In/Out/ErrOut позволяют CLI и
// веб-серверу использовать один и тот же интерактивный цикл: CLI передаёт
// stdin/stdout, web - io.Pipe и широковещательный writer.
type Options struct {
	ScenariosDir string
	StateDB      string
	Nodes        map[string]int
	// DBHost - адрес, на котором опубликованы порты PostgreSQL (localhost для
	// CLI, host.docker.internal для сервиса в контейнере).
	DBHost string

	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
	// TTY включает анимированный прогресс. Для CLI определяется
	// автоматически по Out; веб-сервер включает принудительно (xterm.js
	// понимает \r и \033[K).
	TTY bool

	// Client и Store опциональны. Если заданы, Run использует их и НЕ
	// закрывает; иначе открывает свои и закрывает по завершении.
	Client *docker.Client
	Store  *store.Store

	// Adapter, если задан, заменяет docker-адаптер и исключает обращение к
	// Docker вообще. CLI и веб его не заполняют: поле нужно юнит-тестам,
	// которые прогоняют orchestration Run/solveLoop без стенда.
	Adapter Adapter

	// RandomResolved ограничивает walrus run random: true - только
	// сценарии с рекордом (решённые), false - только без рекорда
	// (нерешённые), nil - все. Имеет смысл только вместе с ref=random.
	RandomResolved *bool
}

// Adapter объединяет три интерфейса движка, которые в проде реализует
// dockerAdapter. Отдельный тип позволяет подменить всю Docker-зависимость
// одной реализацией.
type Adapter interface {
	engine.Executor
	engine.Checker
	engine.TopologyResolver
}

// Run загружает сценарий и проводит его через тот же цикл, что и CLI:
// активная сессия -> inject/detect -> hint/done/giveup. Для ref=random
// можно передать фильтры (грейд и категория в любом порядке).
func Run(ctx context.Context, opts Options, ref string, filters ...string) error {
	if opts.In == nil {
		opts.In = strings.NewReader("")
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.ErrOut == nil {
		opts.ErrOut = io.Discard
	}
	if opts.Nodes == nil {
		nodes, err := parseNodeOverrides(nil)
		if err != nil {
			return err
		}
		opts.Nodes = nodes
	}

	scs, err := LoadScenarios(opts.ScenariosDir)
	if err != nil {
		return err
	}

	st := opts.Store
	if st == nil {
		st, err = store.Open(opts.StateDB)
		if err != nil {
			return err
		}
		defer st.Close()
	}

	sc, err := resolveScenario(scs, ref, filters, st, opts.RandomResolved)
	if err != nil {
		return err
	}

	out := opts.Out
	prompt := NewPrompter(opts.In, out)

	// Ошибки отката/завершения печатаем в errOut, чтобы при перенаправлении
	// stdout они не попали в пайп вместе с результатом.
	errOut := opts.ErrOut

	ui := newProgressUI(out, opts.TTY || isTerminalWriter(out))
	debugOut := debugOutput(ui, errOut)

	adapter := opts.Adapter
	if adapter == nil {
		client := opts.Client
		if client == nil {
			client, err = docker.NewClient()
			if err != nil {
				return fmt.Errorf("docker: %w", err)
			}
			defer client.Close()
		}
		adapter = newDockerAdapter(client, opts.Nodes, opts.DBHost, debugLogger{w: debugOut})
	}
	progress := newRunProgress(len(sc.Inject), ui.Redraw)

	// Цикл нужен из-за гонки между превентивной проверкой и engine.Run:
	// другой процесс (CLI или вторая вкладка) мог создать сессию уже после
	// GetActiveSession. Тогда StartSession вернёт ErrSessionAlreadyActive, и мы
	// показываем тот же выбор continue/reset/giveup, что и при превентивной
	// проверке.
	for {
		// Незакрытая сессия (Ctrl+C, закрытый терминал, падение агента)
		// требует решения пользователя до любых новых inject: стенд мог
		// остаться сломанным.
		active, err := st.GetActiveSession()
		if err != nil {
			return err
		}
		if active != nil {
			choice, err := handleActiveSession(prompt, out, active)
			if err != nil {
				return err
			}
			switch choice {
			case activeSessionContinue:
				rs, err := loadScenario(opts.ScenariosDir, active.ScenarioID)
				if err != nil {
					return fmt.Errorf("продолжение сессии %d: сценарий %q не загружается: %w",
						active.ID, active.ScenarioID, err)
				}
				eng := engine.NewResumed(adapter, adapter, adapter, st, rs,
					active.ID, active.HintsUsed, active.StartedAt,
					engine.WithLogger(debugLogger{w: debugOut}),
				)
				fmt.Fprintf(out, "\n[%d] %s — продолжаем прошлую попытку: подсказок уже %d, начата %s.\n",
					rs.ID, rs.Title, active.HintsUsed, active.StartedAt.Format(time.RFC3339))
				fmt.Fprintln(out, "Разберитесь со стендом. Команды: hint | done | giveup")
				return solveLoop(ctx, eng, rs, st, prompt, out, errOut, ui)

			case activeSessionReset:
				if err := st.FinishSession(active.ID, store.StatusReset, active.HintsUsed); err != nil {
					return err
				}
				fmt.Fprintf(out, "Сессия %q закрыта как reset, начинаем заново.\n", active.ScenarioID)
				continue

			case activeSessionGiveUp:
				gs, err := loadScenario(opts.ScenariosDir, active.ScenarioID)
				if err != nil {
					// Сценарий переименован/удалён: стенд восстановить
					// нечем, но сессию всё равно закрываем, иначе она будет
					// висеть вечно.
					if ferr := st.FinishSession(active.ID, store.StatusGaveUp, active.HintsUsed); ferr != nil {
						return ferr
					}
					fmt.Fprintf(out, "Сессия %q закрыта как gave_up; сценарий больше не найден, resolve пропущен.\n",
						active.ScenarioID)
					return nil
				}
				eng := engine.NewResumed(adapter, adapter, adapter, st, gs,
					active.ID, active.HintsUsed, active.StartedAt,
					engine.WithLogger(debugLogger{w: debugOut}),
				)
				printSolution(out, gs)
				fctx, cancel := finishContext(ctx)
				defer cancel()
				_, ferr := eng.Finish(fctx, store.StatusGaveUp)
				if !reportFinishError(errOut, ferr) {
					fmt.Fprintln(out)
					fmt.Fprintf(out, "Стенд восстановлен, сессия закрыта как gave_up. Время попытки: %s.\n",
						formatSeconds(int(eng.Elapsed().Seconds())))
				}
				return nil
			}
		}

		stopProgress := ui.Start(progress.Line)
		eng := engine.New(adapter, adapter, adapter, st, sc,
			engine.WithLogger(debugLogger{w: debugOut}),
			engine.WithProgress(progress.Update),
		)
		runErr := eng.Run(ctx)
		stopProgress()

		if errors.Is(runErr, store.ErrSessionAlreadyActive) {
			continue
		}
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
				return handleInterrupted(eng, prompt, out, errOut)
			}
			return runErr
		}

		fmt.Fprintf(out, "\n[%d] %s — обнаружена проблема: %s\n", sc.ID, sc.Title, sc.Description)
		fmt.Fprintln(out, "Разберитесь со стендом. Команды: hint | done | giveup")
		return solveLoop(ctx, eng, sc, st, prompt, out, errOut, ui)
	}
}

// solveLoop - интерактивный цикл решения после обнаружения симптома.
func solveLoop(ctx context.Context, eng *engine.Engine, sc *scenario.Scenario,
	st *store.Store, p *Prompter, out, errOut io.Writer, ui *progressUI) error {

	for {
		if ctx.Err() != nil {
			return handleInterrupted(eng, p, out, errOut)
		}

		line, err := p.Ask("> ")
		if err != nil {
			if errors.Is(err, io.EOF) {
				return handleInterrupted(eng, p, out, errOut)
			}
			return err
		}

		switch strings.ToLower(line) {
		case "":
			continue

		case cmdHint:
			hint, ok := eng.NextHint()
			if !ok {
				fmt.Fprintln(out, "подсказок больше нет")
				continue
			}
			fmt.Fprintf(out, "[%d] %s\n", eng.HintsUsed(), hint)

		case cmdDone:
			timeout := recheckTimeout(sc)
			if !ui.Enabled() {
				fmt.Fprintf(out, "Проверяю симптом (до %s)...\n", timeout)
			}
			stopProgress := ui.Start(func(elapsed time.Duration, frame int) string {
				return recheckLine(elapsed, timeout, frame)
			})
			stillBroken, err := eng.Recheck(ctx, timeout)
			stopProgress()
			if err != nil {
				return err
			}
			if stillBroken {
				fmt.Fprintln(out, "Лёд всё ещё трещит — симптом остался.")
				force, err := p.AskYesNo("Всё равно засчитать как решённое?", false)
				if err != nil {
					return err
				}
				if !force {
					continue
				}
			} else {
				fmt.Fprintln(out, "Полынья затянулась — симптом ушёл.")
			}
			return finishSolved(ctx, eng, sc, st, out, errOut)

		case cmdGiveUp:
			printSolution(out, sc)
			fctx, cancel := finishContext(ctx)
			defer cancel()
			_, ferr := eng.Finish(fctx, store.StatusGaveUp)
			if !reportFinishError(errOut, ferr) {
				fmt.Fprintln(out)
				fmt.Fprintf(out, "Стенд восстановлен, сессия закрыта как gave_up. Время попытки: %s.\n",
					formatSeconds(int(eng.Elapsed().Seconds())))
			}
			return nil

		case cmdQuit:
			return handleInterrupted(eng, p, out, errOut)

		default:
			fmt.Fprintln(out, "Неизвестная команда. Доступно: hint | done | giveup")
		}
	}
}

// printSolution показывает всё, что было скрыто до сдачи: подсказки,
// подробный разбор и шаги resolve. resolve-команды полезны как разбор:
// для большинства сценариев это и есть лечение (снять SIGSTOP, удалить
// слот, terminate backend и т.п.).
func printSolution(out io.Writer, sc *scenario.Scenario) {
	fmt.Fprintln(out, "\nРешение:")
	if len(sc.Hints) == 0 {
		fmt.Fprintln(out, "  Подсказок нет.")
	} else {
		fmt.Fprintln(out, "  Подсказки:")
		for i, hint := range sc.Hints {
			fmt.Fprintf(out, "  %d. %s\n", i+1, hint)
		}
	}

	if solution := strings.TrimSpace(sc.Solution); solution != "" {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "  Разбор:")
		for i, paragraph := range strings.Split(solution, "\n\n") {
			if i > 0 {
				fmt.Fprintln(out)
			}
			for _, line := range strings.Split(strings.TrimSpace(paragraph), "\n") {
				fmt.Fprintf(out, "    %s\n", strings.TrimSpace(line))
			}
		}
	}

	if len(sc.Resolve) > 0 {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "  Команды восстановления (resolve):")
		for i, step := range sc.Resolve {
			fmt.Fprintf(out, "  %d. %s -> %s\n", i+1, step.Type, step.Target)
			text := step.Cmd
			if step.Type == scenario.StepTypeSQL {
				text = step.Query
			}
			for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
				fmt.Fprintf(out, "     %s\n", strings.TrimSpace(line))
			}
		}
	}
	fmt.Fprintln(out)
}

func finishSolved(ctx context.Context, eng *engine.Engine, sc *scenario.Scenario,
	st *store.Store, out, errOut io.Writer) error {

	fctx, cancel := finishContext(ctx)
	defer cancel()

	improved, ferr := eng.Finish(fctx, store.StatusSolved)
	if reportFinishError(errOut, ferr) {
		return nil
	}
	attempt := formatSeconds(int(eng.Elapsed().Seconds()))
	fmt.Fprintln(out)
	if improved {
		fmt.Fprintf(out, "Решено. Новый рекорд! Время попытки: %s.\n", attempt)
		return nil
	}
	if bt, err := st.GetBestTime(sc.StorageKey()); err == nil && bt != nil {
		fmt.Fprintf(out, "Решено. Лучшее время: %s. Время попытки: %s.\n",
			formatSeconds(bt.BestSeconds), attempt)
		return nil
	}
	fmt.Fprintf(out, "Решено. Время попытки: %s.\n", attempt)
	return nil
}

// reportFinishError печатает ошибку завершения сценария и возвращает true,
// если она была. Вызывающий код обязан в этом случае не печатать сообщение
// об успехе - иначе gave_up с упавшим resolve неотличим от успешного отката.
//
// Ошибку печатаем как %v: engine собирает её через errors.Join, а Join
// разделяет сообщения переводом строки, поэтому в выводе будет по строке на
// каждый упавший resolve-шаг. Это ровно тот уровень детализации, который
// нужен пользователю, чтобы понять, какой узел не откатился.
func reportFinishError(out io.Writer, err error) bool {
	if err == nil {
		return false
	}
	if out == nil {
		out = io.Discard
	}
	fmt.Fprintln(out, "ВНИМАНИЕ: завершение сценария выполнено не полностью (откат или запись результата).")
	fmt.Fprintf(out, "%v\n", err)
	fmt.Fprintln(out, "Стенд может остаться в изменённом состоянии: проверь его вручную и при сомнениях выполни walrus reset.")
	return true
}

// finishContext готовит контекст для cleanup-операций. Если внешний ctx уже
// отменён, даём свежий с коротким таймаутом: иначе resolve-шаги при giveup
// упадут мгновенно и стенд останется сломанным.
func finishContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil || parent.Err() != nil {
		return context.WithTimeout(context.Background(), finishTimeout)
	}
	return context.WithTimeout(parent, finishTimeout)
}

// handleInterrupted вызывается при Ctrl+C. Сессию без согласия пользователя
// не закрываем - это решение CLI, движок задуман именно так.
func handleInterrupted(eng *engine.Engine, p *Prompter, out, errOut io.Writer) error {
	fmt.Fprintln(out, "\nПрервано. Сессия остаётся незакрытой (in_progress).")
	restore, err := p.AskYesNo("Восстановить стенд сейчас (resolve-шаги)?", true)
	if err != nil {
		return err
	}
	if !restore {
		fmt.Fprintln(out, "Стенд не восстановлен. Разберитесь перед следующим запуском.")
		return nil
	}
	fctx, cancel := finishContext(nil)
	defer cancel()
	_, ferr := eng.Finish(fctx, store.StatusGaveUp)
	if !reportFinishError(errOut, ferr) {
		fmt.Fprintln(out)
		fmt.Fprintf(out, "Стенд восстановлен, сессия закрыта как gave_up. Время попытки: %s.\n",
			formatSeconds(int(eng.Elapsed().Seconds())))
	}
	return nil
}

// activeSessionChoice -- что пользователь решил сделать с прерванной сессией.
type activeSessionChoice int

const (
	activeSessionContinue activeSessionChoice = iota
	activeSessionReset
	activeSessionGiveUp
)

// handleActiveSession спрашивает, что делать с незакрытой сессией. Ничего не
// закрывает сам: решение исполняет Run, который также знает, как собрать
// adapter для continue/giveup.
func handleActiveSession(p *Prompter, out io.Writer, active *store.Session) (activeSessionChoice, error) {
	fmt.Fprintf(out, "Найдена незакрытая сессия: сценарий %q, начата %s, подсказок %d.\n",
		active.ScenarioID, active.StartedAt.Format(time.RFC3339), active.HintsUsed)
	fmt.Fprintln(out, "Симптом уже воспроизведён, стенд остался в сломанном состоянии.")
	fmt.Fprintln(out, "  continue — продолжить попытку (hint/done/giveup); подсказки продолжат нумерацию")
	fmt.Fprintln(out, "  reset    — закрыть как reset и запустить сценарий заново")
	fmt.Fprintln(out, "  giveup   — закрыть как gave_up, восстановить стенд и сразу показать решение")

	for {
		ans, err := p.Ask("Ваш выбор [continue/reset/giveup]: ")
		if err != nil {
			// Неинтерактивный stdin без ответа: безопасный выбор -- continue,
			// он не разрушает ни сессию, ни стенд.
			if errors.Is(err, io.EOF) {
				fmt.Fprintln(out)
				return activeSessionContinue, nil
			}
			return activeSessionContinue, err
		}
		switch strings.ToLower(ans) {
		case "", "c", "continue", "продолжить":
			return activeSessionContinue, nil
		case "r", "reset", "сброс", "заново":
			return activeSessionReset, nil
		case "g", "giveup", "сдаться":
			return activeSessionGiveUp, nil
		default:
			fmt.Fprintln(out, "Неизвестный выбор. Введите continue, reset или giveup.")
		}
	}
}

// debugOutput скрывает отладочные сообщения движка и Docker-адаптера по
// умолчанию: в терминале и вебе пользователь должен видеть только диалог
// сценария. Включается явно через WALRUS_DEBUG=1 для разбора проблем.
func debugOutput(ui *progressUI, errOut io.Writer) io.Writer {
	if strings.TrimSpace(os.Getenv("WALRUS_DEBUG")) == "" {
		return io.Discard
	}
	return ui.LogWriter(errOut)
}

// debugLogger - engine.Logger поверх stderr (или веб-потока).
type debugLogger struct{ w io.Writer }

func (l debugLogger) Debugf(format string, args ...any) {
	if l.w == nil {
		return
	}
	fmt.Fprintf(l.w, "debug: "+format+"\n", args...)
}
