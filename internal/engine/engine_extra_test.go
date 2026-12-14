package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

type captureEngineLogger struct {
	mu    sync.Mutex
	lines []string
}

func (l *captureEngineLogger) Debugf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *captureEngineLogger) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func TestNewOptionsAndLoggerAndProgress(t *testing.T) {
	st := testStore(t)
	sc := testScenario()
	log := &captureEngineLogger{}
	var events []ProgressEvent
	e := New(newMockExecutor(), newMockChecker(alwaysBroken), newMockTopo(), st, sc,
		WithLogger(log), WithProgress(func(ev ProgressEvent) {
			events = append(events, ev)
		}))
	if e.log == nil || e.progress == nil {
		t.Fatal("опции должны установить logger и progress")
	}

	// nil-опции игнорируются и не затирают значения по умолчанию.
	eNil := New(newMockExecutor(), newMockChecker(alwaysBroken), newMockTopo(), st, sc,
		WithLogger(nil), WithProgress(nil))
	if _, ok := eNil.log.(nopLogger); !ok {
		t.Fatalf("WithLogger(nil) не должен менять no-op логгер: %T", eNil.log)
	}
	if eNil.progress != nil {
		t.Fatal("WithProgress(nil) не должен устанавливать callback")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(log.text(), "сессия") || !strings.Contains(log.text(), "симптом обнаружен") {
		t.Fatalf("логгер не получил отладочные сообщения:\n%s", log.text())
	}
	if len(events) != 2 {
		t.Fatalf("ожидались события inject и detect, получено %+v", events)
	}
	if events[0].Stage != ProgressStageInject || events[0].Index != 1 || events[0].Total != 1 {
		t.Fatalf("первое событие = %+v", events[0])
	}
	if events[0].Step.Target != "replica" {
		t.Fatalf("событие progress должно нести исходный Step, получено %+v", events[0].Step)
	}
	if events[len(events)-1].Stage != ProgressStageDetect {
		t.Fatalf("последнее событие = %+v, ожидался detect", events[len(events)-1])
	}
}

func TestStateStringUnknownAndValidate(t *testing.T) {
	if got := State(42).String(); got != "state(42)" {
		t.Fatalf("State(42).String() = %q", got)
	}

	e := New(nil, nil, nil, nil, nil)
	err := e.validate()
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("validate() = %v, ожидался ErrInvalidArgument", err)
	}
	for _, part := range []string{"сценарий", "store", "executor", "checker"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("в ошибке validate нет %q: %v", part, err)
		}
	}

	if _, err := e.Recheck(context.Background(), time.Second); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("Recheck без зависимостей = %v", err)
	}
	if _, err := e.Finish(context.Background(), store.StatusSolved); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("Finish без зависимостей = %v", err)
	}
	if err := e.Run(context.Background()); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("Run без зависимостей = %v", err)
	}
}

func TestRun_ContextAlreadyCanceled(t *testing.T) {
	st := testStore(t)
	e, _ := newTestEngine(t, st, testScenario(), newMockExecutor(), newMockChecker(alwaysBroken))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run с отменённым контекстом = %v", err)
	}
	if e.State() != StateIdle {
		t.Fatalf("состояние = %q, ожидалось idle", e.State())
	}
}

func TestRun_NoDetectAndEmptyResolveTarget(t *testing.T) {
	t.Run("нет detect-условий", func(t *testing.T) {
		st := testStore(t)
		sc := testScenario()
		sc.Detect = nil
		e, _ := newTestEngine(t, st, sc, newMockExecutor(), newMockChecker(alwaysBroken))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := e.Run(ctx)
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("Run без detect = %v, ожидался ErrInvalidArgument", err)
		}
		if e.State() != StateDetecting {
			t.Fatalf("состояние = %q, ожидалось detecting", e.State())
		}
	})

	t.Run("topo вернул пустое имя", func(t *testing.T) {
		st := testStore(t)
		topo := newMockTopo()
		topo.m["replica"] = ""
		exec := newMockExecutor()
		e := New(exec, newMockChecker(alwaysBroken), topo, st, testScenario())
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := e.Run(ctx)
		if err == nil || !strings.Contains(err.Error(), "пустое имя контейнера") {
			t.Fatalf("Run = %v, ожидалась ошибка пустого target", err)
		}
		if exec.count() != 0 {
			t.Fatalf("executor не должен вызываться при пустом target: %d", exec.count())
		}
	})

	t.Run("topo nil передаёт target как есть", func(t *testing.T) {
		st := testStore(t)
		exec := newMockExecutor()
		e := New(exec, newMockChecker(alwaysBroken), nil, st, testScenario())
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := e.Run(ctx); err != nil {
			t.Fatalf("Run с nil topo: %v", err)
		}
		calls := exec.snapshot()
		if len(calls) != 1 || calls[0].Target != "replica" {
			t.Fatalf("target без topo = %+v, ожидался replica", calls)
		}
	})
}

func TestRun_MultipleInjectStepsAndProgressOrder(t *testing.T) {
	st := testStore(t)
	sc := testScenario()
	sc.Inject = []scenario.Step{
		{Type: "shell", Target: "primary", Cmd: "one"},
		{Type: "shell", Target: "replica", Cmd: "two"},
	}
	var events []ProgressEvent
	exec := newMockExecutor()
	e := New(exec, newMockChecker(alwaysBroken), newMockTopo(), st, sc,
		WithProgress(func(ev ProgressEvent) { events = append(events, ev) }))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if exec.count() != 2 {
		t.Fatalf("inject выполнен %d раз, ожидалось 2", exec.count())
	}
	var injectEvents []ProgressEvent
	for _, ev := range events {
		if ev.Stage == ProgressStageInject {
			injectEvents = append(injectEvents, ev)
		}
	}
	if len(injectEvents) != 2 || injectEvents[0].Index != 1 || injectEvents[1].Index != 2 {
		t.Fatalf("события inject = %+v", injectEvents)
	}
	if injectEvents[1].Step.Cmd != "two" || injectEvents[1].Total != 2 {
		t.Fatalf("второе событие inject = %+v", injectEvents[1])
	}
}

func TestRun_InjectFailFastStopsRemaining(t *testing.T) {
	st := testStore(t)
	sc := testScenario()
	sc.Inject = []scenario.Step{
		{Type: "shell", Target: "primary", Cmd: "one"},
		{Type: "shell", Target: "replica", Cmd: "two"},
	}
	exec := newMockExecutor()
	// Проваливаем второй шаг: первый должен выполниться, третий — нет.
	exec.failOn = 1
	sc.Inject = append(sc.Inject, scenario.Step{Type: "shell", Target: "primary", Cmd: "three"})
	e, _ := newTestEngine(t, st, sc, exec, newMockChecker(alwaysBroken))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := e.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "inject[1]") {
		t.Fatalf("Run = %v, ожидалась ошибка inject[1]", err)
	}
	if exec.count() != 2 {
		t.Fatalf("после ошибки выполнение должно остановиться: %d вызовов", exec.count())
	}
}

func TestCheckOnce_LogsAndContinues(t *testing.T) {
	st := testStore(t)
	log := &captureEngineLogger{}
	topo := newMockTopo()
	topo.err = errors.New("resolve failed")
	chk := newMockChecker(alwaysBroken)
	e := New(newMockExecutor(), chk, topo, st, testScenario(), WithLogger(log))
	d := scenario.Detect{Type: "sql", Target: "primary", Query: "q1"}
	if e.checkOnce(context.Background(), d) {
		t.Fatal("checkOnce не должен срабатывать при ошибке резолвинга")
	}
	if !strings.Contains(log.text(), "резолвинг") {
		t.Fatalf("ошибка резолвинга не залогирована: %q", log.text())
	}
	if chk.callsFor("q1") != 0 {
		t.Fatal("Check не должен вызываться, если Resolve упал")
	}

	topo.err = nil
	chkErr := newMockChecker(func(context.Context, scenario.Detect, int) (string, error) {
		return "", errors.New("check failed")
	})
	e2 := New(newMockExecutor(), chkErr, topo, st, testScenario(), WithLogger(log))
	if e2.checkOnce(context.Background(), d) {
		t.Fatal("checkOnce не должен срабатывать при ошибке Check")
	}
	if !strings.Contains(log.text(), "check failed") {
		t.Fatalf("ошибка Check не залогирована: %q", log.text())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e2.checkOnce(ctx, d) {
		t.Fatal("checkOnce с отменённым контекстом должен вернуть false")
	}
}

func TestNextHint_NilScenarioAndStoreErrorLogging(t *testing.T) {
	e := New(newMockExecutor(), newMockChecker(alwaysBroken), newMockTopo(), testStore(t), nil)
	if hint, ok := e.NextHint(); ok || hint != "" {
		t.Fatalf("NextHint при nil сценарии = (%q, %v)", hint, ok)
	}

	st, _ := fileStore(t)
	sc := testScenario()
	sessionID, err := st.StartSession(sc.StorageKey())
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	log := &captureEngineLogger{}
	e2 := NewResumed(newMockExecutor(), newMockChecker(alwaysBroken), newMockTopo(),
		st, sc, sessionID, 0, time.Now(), WithLogger(log))
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := e2.NextHint(); !ok {
		t.Fatal("NextHint должен работать при ошибке store")
	}
	if !strings.Contains(log.text(), "сохранение hints_used") {
		t.Fatalf("ошибка store не залогирована: %q", log.text())
	}
}

func TestElapsedAndNewResumedClampsHints(t *testing.T) {
	sc := testScenario()
	e := New(newMockExecutor(), newMockChecker(alwaysBroken), newMockTopo(), testStore(t), sc)
	if got := e.Elapsed(); got != 0 {
		t.Fatalf("Elapsed до старта = %v, ожидался 0", got)
	}

	started := time.Now().Add(-2 * time.Second)
	resumed := NewResumed(newMockExecutor(), newMockChecker(alwaysBroken), newMockTopo(),
		testStore(t), sc, 7, -3, started)
	if got := resumed.HintsUsed(); got != 0 {
		t.Fatalf("отрицательные hintsAlreadyUsed не обнулены: %d", got)
	}
	if got := resumed.Elapsed(); got < time.Second {
		t.Fatalf("Elapsed = %v, ожидалось не меньше секунды", got)
	}
}

func TestRunResolveSteps_BestEffortAndCancel(t *testing.T) {
	st := testStore(t)
	sc := testScenario()
	sc.Resolve = []scenario.Step{
		{Type: "shell", Target: "primary", Cmd: "one"},
		{Type: "shell", Target: "replica", Cmd: "two"},
		{Type: "shell", Target: "primary", Cmd: "three"},
	}
	exec := newMockExecutor()
	exec.failOn = 1 // второй шаг падает, третий всё равно должен выполниться
	e := New(exec, newMockChecker(alwaysBroken), newMockTopo(), st, sc)
	err := e.runResolveSteps(context.Background())
	if err == nil || !strings.Contains(err.Error(), "resolve[1]") {
		t.Fatalf("runResolveSteps = %v, ожидалась ошибка resolve[1]", err)
	}
	if exec.count() != 3 {
		t.Fatalf("best-effort resolve должен выполнить все шаги: %d", exec.count())
	}

	// Отменённый контекст останавливает оставшиеся шаги.
	exec2 := newMockExecutor()
	e2 := New(exec2, newMockChecker(alwaysBroken), newMockTopo(), st, sc)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = e2.runResolveSteps(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runResolveSteps с отменённым ctx = %v", err)
	}
	if exec2.count() != 0 {
		t.Fatalf("при отменённом ctx шаги не должны выполняться: %d", exec2.count())
	}
}

func TestFinish_GaveUpResolveErrorStillClosesSession(t *testing.T) {
	st, dbPath := fileStore(t)
	sc := testScenario()
	exec := newMockExecutor()
	e, _ := newTestEngine(t, st, sc, exec, newMockChecker(alwaysBroken))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	active, err := st.GetActiveSession()
	if err != nil || active == nil {
		t.Fatalf("нет активной сессии: %v", err)
	}
	// Первый вызов executor был inject(0); failOn=1 заставит упасть resolve.
	exec.mu.Lock()
	exec.failOn = 1
	exec.mu.Unlock()

	_, ferr := e.Finish(ctx, store.StatusGaveUp)
	if ferr == nil || !strings.Contains(ferr.Error(), "resolve[0]") {
		t.Fatalf("Finish(gave_up) = %v, ожидалась ошибка resolve", ferr)
	}
	status, _, finished := readSessionRow(t, dbPath, active.ID)
	if status != store.StatusGaveUp || !finished {
		t.Fatalf("сессия должна закрыться как gave_up даже при ошибке resolve: status=%q finished=%v", status, finished)
	}
	if e.State() != StateDone {
		t.Fatalf("состояние = %q, ожидалось done", e.State())
	}
}

func TestFinish_SolvedStoreErrors(t *testing.T) {
	t.Run("ошибка закрытия сессии", func(t *testing.T) {
		st := testStore(t)
		sc := testScenario()
		e, _ := newTestEngine(t, st, sc, newMockExecutor(), newMockChecker(alwaysBroken))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := e.Run(ctx); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if _, err := e.Finish(ctx, store.StatusSolved); !errors.Is(err, store.ErrClosed) {
			t.Fatalf("Finish при закрытом store = %v, ожидался ErrClosed", err)
		}
	})

	t.Run("ошибка записи рекорда", func(t *testing.T) {
		st, dbPath := fileStore(t)
		sc := testScenario()
		e, _ := newTestEngine(t, st, sc, newMockExecutor(), newMockChecker(alwaysBroken))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := e.Run(ctx); err != nil {
			t.Fatalf("Run: %v", err)
		}
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		if _, err := db.Exec(`DROP TABLE best_times`); err != nil {
			_ = db.Close()
			t.Fatalf("DROP TABLE best_times: %v", err)
		}
		_ = db.Close()

		if _, err := e.Finish(ctx, store.StatusSolved); err == nil || !strings.Contains(err.Error(), "запись рекорда") {
			t.Fatalf("Finish без best_times = %v, ожидалась ошибка записи рекорда", err)
		}
		if e.State() == StateSolved {
			t.Fatal("при ошибке записи рекорда состояние не должно стать solved")
		}
	})
}

func TestRecheck_CanceledAndNoDetect(t *testing.T) {
	st := testStore(t)
	sc := testScenario()
	chk := newMockChecker(func(ctx context.Context, d scenario.Detect, call int) (string, error) {
		return "streaming", nil
	})
	e, _ := newTestEngine(t, st, sc, newMockExecutor(), chk)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Recheck(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("Recheck с отменённым ctx = %v", err)
	}

	// Отмена во время ожидания возвращается как ошибка вызывающего ctx.
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel2()
	}()
	if _, err := e.Recheck(ctx2, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("Recheck при отмене во время ожидания = %v", err)
	}
}
