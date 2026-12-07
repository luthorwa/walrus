package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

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

const (
	listHeader   = "ID\tTITLE\tDESCRIPTION\tBEST"
	bestTimeDash = "-"
)

type rootOptions struct {
	scenariosDir string
	stateDB      string
	nodeSpecs    []string
	nodes        map[string]int
	in           io.Reader
	out          io.Writer
	errOut       io.Writer
}

// Execute собирает root-команду и запускает её с обработкой SIGINT.
func Execute() error {
	opts := &rootOptions{in: os.Stdin, out: os.Stdout, errOut: os.Stderr}

	root := &cobra.Command{
		Use:          "walrus",
		Short:        "Тренажёр сценариев отказа для PostgreSQL DBA",
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			nodes, err := parseNodeOverrides(opts.nodeSpecs)
			if err != nil {
				return err
			}
			opts.nodes = nodes
			opts.scenariosDir = resolveScenariosDir(opts.scenariosDir)
			return nil
		},
	}
	root.SetIn(opts.in)
	root.SetOut(opts.out)
	root.SetErr(opts.errOut)

	pf := root.PersistentFlags()
	pf.StringVar(&opts.scenariosDir, "scenarios-dir", "", "каталог со сценариями (по умолчанию ищется ./scenarios, затем рядом с бинарником и в <prefix>/share/walrus/scenarios)")
	pf.StringVar(&opts.stateDB, "state-db", "", "путь к SQLite с состоянием (по умолчанию ~/.walrus/state.db)")
	pf.StringArrayVar(&opts.nodeSpecs, "node", nil, "переопределение узла name=port (можно несколько раз)")

	root.AddCommand(
		newListCommand(opts),
		newRunCommand(opts),
		newResetCommand(opts),
		newLintCommand(opts),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return root.ExecuteContext(ctx)
}

// newListCommand печатает таблицу сценариев и лучших времён.
func newListCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "Список сценариев и лучших времён",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			scs, err := scenario.LoadDir(opts.scenariosDir)
			if err != nil {
				return err
			}
			st, err := store.Open(opts.stateDB)
			if err != nil {
				return err
			}
			defer st.Close()

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, listHeader)
			for _, sc := range scs {
				best := bestTimeDash
				bt, err := st.GetBestTime(sc.StorageKey())
				switch {
				case err == nil && bt != nil:
					best = fmt.Sprintf("%s (%d подсказок)", formatSeconds(bt.BestSeconds), bt.HintsUsed)
				case err != nil:
					return err
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", sc.ID, sc.Title, sc.Description, best)
			}
			return tw.Flush()
		},
	}
}

// newLintCommand печатает нефатальные эвристические предупреждения по сценариям.
func newLintCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "lint [id|title]",
		Short: "Эвристические предупреждения по сценариям",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return lintScenarios(cmd.OutOrStdout(), opts.scenariosDir, args)
		},
	}
}

func lintScenarios(out io.Writer, dir string, args []string) error {
	scs, err := scenario.LoadDir(dir)
	if err != nil {
		return err
	}

	selected := scs
	if len(args) == 1 {
		sc, err := findScenario(scs, args[0])
		if err != nil {
			return err
		}
		selected = []*scenario.Scenario{sc}
	}

	total := 0
	for _, sc := range selected {
		warnings := sc.Lint()
		if len(warnings) == 0 {
			continue
		}
		fmt.Fprintf(out, "%d  %s\n", sc.ID, sc.Title)
		for _, w := range warnings {
			fmt.Fprintf(out, "  - %s\n", w)
		}
		fmt.Fprintln(out)
		total += len(warnings)
	}

	if total == 0 {
		fmt.Fprintln(out, "Предупреждений нет.")
		return nil
	}
	fmt.Fprintf(out, "Всего предупреждений: %d.\n", total)
	return nil
}

// newRunCommand запускает один сценарий.
func newRunCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "run <id|title|random>",
		Short: "Запустить сценарий по id, title или случайный",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runScenario(cmd.Context(), opts, cmd.OutOrStdout(), args[0])
		},
	}
}

func runScenario(ctx context.Context, opts *rootOptions, out io.Writer, id string) error {
	sc, err := loadScenario(opts.scenariosDir, id)
	if err != nil {
		return err
	}

	st, err := store.Open(opts.stateDB)
	if err != nil {
		return err
	}
	defer st.Close()

	prompt := NewPrompter(opts.in, out)

	// Ошибки отката/завершения печатаем в stderr, чтобы при перенаправлении
	// stdout они не попали в пайп вместе с результатом. В тестах errOut может
	// быть не задан, поэтому nil заменяем на безопасный приёмник.
	errOut := opts.errOut
	if errOut == nil {
		errOut = io.Discard
	}

	client, err := docker.NewClient()
	if err != nil {
		return fmt.Errorf("docker: %w", err)
	}
	defer client.Close()

	ui := newProgressUI(out)
	debugOut := ui.LogWriter(opts.errOut)
	adapter := newDockerAdapter(client, opts.nodes, debugLogger{w: debugOut})
	progress := newRunProgress(len(sc.Inject), ui.Redraw)

	// Цикл нужен из-за гонки между превентивной проверкой и engine.Run:
	// другой процесс мог создать сессию уже после GetActiveSession. Тогда
	// StartSession вернёт ErrSessionAlreadyActive, и мы показываем тот же
	// выбор continue/reset/giveup, что и при превентивной проверке.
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
				rs, err := loadScenario(opts.scenariosDir, active.ScenarioID)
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
				gs, err := loadScenario(opts.scenariosDir, active.ScenarioID)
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

// printSolution показывает всё, что было скрыто до сдачи: подсказки и шаги
// resolve. resolve-команды полезны как разбор: для большинства сценариев это
// и есть лечение (снять SIGSTOP, удалить слот, terminate backend и т.п.).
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
// закрывает сам: решение исполняет runScenario, который также знает, как
// собрать adapter для continue/giveup.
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

// newResetCommand пересоздаёт стенд и закрывает активную сессию.
func newResetCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "reset",
		Short: "Пересоздать стенд и закрыть активную сессию",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()

			if err := runCompose(cmd.Context(), out, "down", "-v"); err != nil {
				return err
			}
			if err := runCompose(cmd.Context(), out, "up", "-d"); err != nil {
				return err
			}

			st, err := store.Open(opts.stateDB)
			if err != nil {
				return err
			}
			defer st.Close()

			active, err := st.GetActiveSession()
			if err != nil {
				return err
			}
			if active == nil {
				fmt.Fprintln(out, "Активной сессии нет.")
				return nil
			}
			if err := st.FinishSession(active.ID, store.StatusReset, active.HintsUsed); err != nil {
				return err
			}
			fmt.Fprintf(out, "Сессия %q закрыта как reset.\n", active.ScenarioID)
			return nil
		},
	}
}

// runCompose - административная операция через os/exec, не через Docker SDK.
func runCompose(ctx context.Context, out io.Writer, args ...string) error {
	full := append([]string{"compose"}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// loadScenario загружает каталог и находит сценарий по числовому id или title.
// Имя файла не обязано совпадать с id/title: сценарии ищутся по содержимому.
func loadScenario(dir, ref string) (*scenario.Scenario, error) {
	scs, err := scenario.LoadDir(dir)
	if err != nil {
		return nil, err
	}
	return findScenario(scs, ref)
}

// randomScenarioRef - зарезервированное имя для случайного сценария. Title
// с таким значением запускается только по числовому id.
const randomScenarioRef = "random"

// findScenario принимает числовой id (1, 2, ...), title (replication-lag)
// или random.
func findScenario(scs []*scenario.Scenario, ref string) (*scenario.Scenario, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, contextf(ErrScenarioNotFound, "пустой id/title сценария")
	}
	if ref == randomScenarioRef {
		return pickRandomScenario(scs)
	}

	if id, err := strconv.Atoi(ref); err == nil {
		for _, sc := range scs {
			if sc.ID == id {
				return sc, nil
			}
		}
		return nil, contextf(ErrScenarioNotFound, "сценарий с id %d не найден", id)
	}

	for _, sc := range scs {
		if sc.Title == ref {
			return sc, nil
		}
	}
	return nil, contextf(ErrScenarioNotFound, "сценарий %q не найден (укажите id, title или random)", ref)
}

// pickRandomScenario выбирает один сценарий из загруженного списка.
func pickRandomScenario(scs []*scenario.Scenario) (*scenario.Scenario, error) {
	if len(scs) == 0 {
		return nil, contextf(ErrScenarioNotFound, "нет доступных сценариев для random")
	}
	return scs[rand.IntN(len(scs))], nil
}

// formatSeconds печатает длительность в человекочитаемом виде.
func formatSeconds(sec int) string {
	if sec <= 0 {
		return "0s"
	}
	return (time.Duration(sec) * time.Second).String()
}

// debugLogger - engine.Logger поверх stderr.
type debugLogger struct{ w io.Writer }

func (l debugLogger) Debugf(format string, args ...any) {
	if l.w == nil {
		return
	}
	fmt.Fprintf(l.w, "debug: "+format+"\n", args...)
}
