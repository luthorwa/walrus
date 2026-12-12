package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/engine"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

// flowScenario - минимальный валидный сценарий для сквозных тестов Run.
// Детектор срабатывает сразу (fakeAdapter возвращает "true"), таймауты
// короткие, чтобы тест не ждал реальные секунды.
const flowScenario = `id: 1
title: demo
description: "Демо-сценарий"
solution: "Демонстрационный разбор."
category: testing
inject:
  - type: shell
    target: primary
    cmd: "echo inject"
detect:
  - type: shell
    target: primary
    cmd: "echo symptom"
    expect: "true"
    poll_interval: 10ms
    timeout: 100ms
hints:
  - "первая подсказка"
resolve:
  - type: shell
    target: primary
    cmd: "echo resolve"
`

// fakeAdapter реализует Adapter без Docker: записывает шаги и отдаёт заранее
// заданный результат detect. Resolve подменяет роль на имя контейнера, чтобы
// проверить, что движок передаёт в RunStep уже разрешённый target.
type fakeAdapter struct {
	mu      sync.Mutex
	steps   []scenario.Step
	checks  int
	checkFn func(call int) (string, error)
	stepErr error
}

func (f *fakeAdapter) Resolve(_ context.Context, target string) (string, error) {
	return "container-" + target, nil
}

func (f *fakeAdapter) RunStep(_ context.Context, step scenario.Step) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, step)
	return f.stepErr
}

func (f *fakeAdapter) Check(_ context.Context, _ scenario.Detect) (string, error) {
	f.mu.Lock()
	f.checks++
	call := f.checks
	fn := f.checkFn
	f.mu.Unlock()
	if fn != nil {
		return fn(call)
	}
	return "true", nil
}

func (f *fakeAdapter) recordedSteps() []scenario.Step {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scenario.Step(nil), f.steps...)
}

func testEnv(t *testing.T) (string, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.yaml"), []byte(flowScenario), 0o600); err != nil {
		t.Fatalf("запись сценария: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return dir, st
}

func testOptions(dir string, st *store.Store, a Adapter, input string, out *bytes.Buffer) Options {
	return Options{
		ScenariosDir: dir,
		Store:        st,
		Adapter:      a,
		In:           strings.NewReader(input),
		Out:          out,
		ErrOut:       out,
	}
}

func wantContains(t *testing.T, got string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(got, sub) {
			t.Fatalf("в выводе нет %q:\n%s", sub, got)
		}
	}
}

func wantNoActiveSession(t *testing.T, st *store.Store) {
	t.Helper()
	active, err := st.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active != nil {
		t.Fatalf("сессия осталась активной: %+v", active)
	}
}

func cleanupActiveSession(t *testing.T, st *store.Store) {
	t.Helper()
	active, err := st.GetActiveSession()
	if err == nil && active != nil {
		_ = st.FinishSession(active.ID, store.StatusReset, active.HintsUsed)
	}
}

func TestRun_DetectsHintAndGiveUp(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "hint\ngiveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(),
		"обнаружена проблема",
		"[1] первая подсказка",
		"Решение:",
		"Разбор:",
		"Демонстрационный разбор.",
		"gave_up",
	)
	if strings.Contains(out.String(), "debug:") {
		t.Errorf("в обычном выводе не должно быть debug-сообщений:\n%s", out.String())
	}
	steps := fa.recordedSteps()
	if len(steps) != 2 {
		t.Fatalf("ожидались inject+resolve, получено шагов %d: %+v", len(steps), steps)
	}
	if steps[0].Cmd != "echo inject" || steps[1].Cmd != "echo resolve" {
		t.Fatalf("неверный порядок шагов: %+v", steps)
	}
	// Target приходит в адаптер уже разрешённым движком, а не ролью.
	if steps[1].Target != "container-primary" {
		t.Fatalf("resolve-шаг получил target %q, ожидался container-primary", steps[1].Target)
	}
	wantNoActiveSession(t, st)

	if best, err := st.GetBestTime("demo"); err != nil || best != nil {
		t.Fatalf("gave_up не должен писать рекорд: best=%v err=%v", best, err)
	}
}

func TestRun_DetectNotTriggeredLeavesSession(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{checkFn: func(int) (string, error) { return "false", nil }}
	var out bytes.Buffer

	err := Run(context.Background(), testOptions(dir, st, fa, "", &out), "1")
	if !errors.Is(err, engine.ErrSymptomNotDetected) {
		t.Fatalf("ошибка = %v, ожидалась ErrSymptomNotDetected", err)
	}

	// Ошибочный detect не закрывает сессию: при следующем запуске пользователь
	// должен увидеть continue/reset/giveup, а не потерять сломанный стенд.
	active, err := st.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil {
		t.Fatal("сессия должна остаться in_progress")
	}
	if steps := fa.recordedSteps(); len(steps) != 1 || steps[0].Cmd != "echo inject" {
		t.Fatalf("detect-ошибка не должна запускать resolve: %+v", steps)
	}
	cleanupActiveSession(t, st)
}

func TestRun_ActiveSessionContinue(t *testing.T) {
	dir, st := testEnv(t)
	if _, err := st.StartSession("demo"); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "continue\nhint\ngiveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(),
		"продолжаем прошлую попытку",
		"[1] первая подсказка",
		"gave_up",
	)
	steps := fa.recordedSteps()
	if len(steps) != 1 || steps[0].Cmd != "echo resolve" {
		t.Fatalf("continue не должен повторять inject, получено: %+v", steps)
	}
	wantNoActiveSession(t, st)
}

func TestRun_ActiveSessionReset(t *testing.T) {
	dir, st := testEnv(t)
	if _, err := st.StartSession("demo"); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "reset\ngiveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(),
		"закрыта как reset",
		"обнаружена проблема",
		"gave_up",
	)
	steps := fa.recordedSteps()
	if len(steps) != 2 || steps[0].Cmd != "echo inject" || steps[1].Cmd != "echo resolve" {
		t.Fatalf("reset должен начать новый прогон: %+v", steps)
	}
	wantNoActiveSession(t, st)
}

func TestRun_ActiveSessionGiveUp(t *testing.T) {
	dir, st := testEnv(t)
	if _, err := st.StartSession("demo"); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "giveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(),
		"Решение:",
		"Разбор:",
		"Демонстрационный разбор.",
		"Стенд восстановлен, сессия закрыта как gave_up",
	)
	steps := fa.recordedSteps()
	if len(steps) != 1 || steps[0].Cmd != "echo resolve" {
		t.Fatalf("giveup по активной сессии не должен повторять inject: %+v", steps)
	}
	wantNoActiveSession(t, st)
}

func TestRun_ActiveSessionMissingScenario(t *testing.T) {
	dir, st := testEnv(t)
	if _, err := st.StartSession("scenario-removed"); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "giveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(), "сценарий больше не найден, resolve пропущен")
	if steps := fa.recordedSteps(); len(steps) != 0 {
		t.Fatalf("нечего восстанавливать: %+v", steps)
	}
	// Сессию всё равно закрываем, иначе она будет висеть вечно.
	wantNoActiveSession(t, st)
}

func TestSolveLoop_DoneWhenSymptomGone(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{checkFn: func(call int) (string, error) {
		if call == 1 {
			return "true", nil // detect
		}
		return "false", nil // recheck после done
	}}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "done\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(), "симптом ушёл", "Решено.")
	steps := fa.recordedSteps()
	if len(steps) != 1 || steps[0].Cmd != "echo inject" {
		t.Fatalf("solved не выполняет resolve: %+v", steps)
	}
	wantNoActiveSession(t, st)
	best, err := st.GetBestTime("demo")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if best == nil {
		t.Fatal("после solved должен появиться рекорд")
	}
}

func TestSolveLoop_DoneStillBrokenDeclined(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "done\nn\ngiveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(),
		"симптом остался",
		"Всё равно засчитать как решённое?",
		"gave_up",
	)
	steps := fa.recordedSteps()
	if len(steps) != 2 || steps[0].Cmd != "echo inject" || steps[1].Cmd != "echo resolve" {
		t.Fatalf("после отказа от зачёта должен идти обычный giveup: %+v", steps)
	}
	wantNoActiveSession(t, st)
}

func TestSolveLoop_QuitRestoresStand(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "quit\ny\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(), "Прервано.", "Стенд восстановлен")
	steps := fa.recordedSteps()
	if len(steps) != 2 || steps[1].Cmd != "echo resolve" {
		t.Fatalf("quit с подтверждением должен выполнить resolve: %+v", steps)
	}
	wantNoActiveSession(t, st)
}

func TestSolveLoop_QuitDeclinedKeepsSession(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{}
	var out bytes.Buffer

	if err := Run(context.Background(), testOptions(dir, st, fa, "quit\nn\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantContains(t, out.String(), "Стенд не восстановлен")
	if steps := fa.recordedSteps(); len(steps) != 1 || steps[0].Cmd != "echo inject" {
		t.Fatalf("отказ от восстановления не должен запускать resolve: %+v", steps)
	}
	active, err := st.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil {
		t.Fatal("после отказа сессия должна остаться in_progress")
	}
	cleanupActiveSession(t, st)
}

func TestHandleActiveSessionChoices(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  activeSessionChoice
	}{
		{"continue", "continue\n", activeSessionContinue},
		{"пустой ввод", "\n", activeSessionContinue},
		{"синоним c", "c\n", activeSessionContinue},
		{"продолжить", "продолжить\n", activeSessionContinue},
		{"reset", "reset\n", activeSessionReset},
		{"синоним r", "r\n", activeSessionReset},
		{"сброс", "сброс\n", activeSessionReset},
		{"giveup", "giveup\n", activeSessionGiveUp},
		{"синоним g", "g\n", activeSessionGiveUp},
		{"сдаться", "сдаться\n", activeSessionGiveUp},
		{"неизвестный и повтор", "wat\ncontinue\n", activeSessionContinue},
		{"EOF как continue", "", activeSessionContinue},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			p := NewPrompter(strings.NewReader(c.input), &out)
			active := &store.Session{ScenarioID: "demo", StartedAt: time.Now()}

			got, err := handleActiveSession(p, &out, active)
			if err != nil {
				t.Fatalf("handleActiveSession: %v", err)
			}
			if got != c.want {
				t.Fatalf("выбор = %v, ожидалось %v (вывод: %s)", got, c.want, out.String())
			}
			if c.name == "неизвестный и повтор" && !strings.Contains(out.String(), "Неизвестный выбор") {
				t.Fatalf("неизвестный ввод не привёл к повторному вопросу: %s", out.String())
			}
		})
	}
}
