package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/store"
)

func TestRun_DockerUnavailablePreflight(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	dir, st := testEnv(t)
	var out bytes.Buffer
	err := Run(context.Background(), Options{
		ScenariosDir: dir,
		Store:        st,
		In:           strings.NewReader(""),
		Out:          &out,
	}, "1")
	if err == nil || !strings.Contains(err.Error(), "Docker недоступен") {
		t.Fatalf("Run при выключенном Docker = %v", err)
	}
	wantNoActiveSession(t, st)
}

func TestRun_DefaultIOAndOptionErrors(t *testing.T) {
	t.Run("пустые In/Out/ErrOut/Nodes используют значения по умолчанию", func(t *testing.T) {
		dir, st := testEnv(t)
		fa := &fakeAdapter{}
		err := Run(context.Background(), Options{
			ScenariosDir: dir,
			Store:        st,
			Adapter:      fa,
		}, "1")
		if err != nil {
			t.Fatalf("Run с nil-потоками: %v", err)
		}
		wantNoActiveSession(t, st)
	})

	t.Run("ошибка загрузки каталога", func(t *testing.T) {
		dir, st := testEnv(t)
		err := Run(context.Background(), Options{
			ScenariosDir: filepath.Join(dir, "missing"),
			Store:        st,
			Adapter:      &fakeAdapter{},
			In:           strings.NewReader(""),
			Out:          &bytes.Buffer{},
		}, "1")
		if err == nil {
			t.Fatal("Run с несуществующим каталогом должен падать")
		}
	})

	t.Run("ошибка открытия StateDB", func(t *testing.T) {
		dir, _ := testEnv(t)
		err := Run(context.Background(), Options{
			ScenariosDir: dir,
			StateDB:      dir, // каталог вместо файла БД
			Adapter:      &fakeAdapter{},
			In:           strings.NewReader(""),
			Out:          &bytes.Buffer{},
		}, "1")
		if err == nil {
			t.Fatal("Run с каталогом вместо StateDB должен падать")
		}
	})

	t.Run("неизвестный сценарий", func(t *testing.T) {
		dir, st := testEnv(t)
		err := Run(context.Background(), Options{
			ScenariosDir: dir,
			Store:        st,
			Adapter:      &fakeAdapter{},
			In:           strings.NewReader(""),
			Out:          &bytes.Buffer{},
		}, "999")
		if !errors.Is(err, ErrScenarioNotFound) {
			t.Fatalf("Run ref=999 = %v, ожидался ErrScenarioNotFound", err)
		}
	})

	t.Run("закрытый store", func(t *testing.T) {
		dir, st := testEnv(t)
		if err := st.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		err := Run(context.Background(), Options{
			ScenariosDir: dir,
			Store:        st,
			Adapter:      &fakeAdapter{},
			In:           strings.NewReader(""),
			Out:          &bytes.Buffer{},
		}, "1")
		if !errors.Is(err, store.ErrClosed) {
			t.Fatalf("Run с закрытым store = %v, ожидался ErrClosed", err)
		}
	})
}

func TestRun_ContinueMissingScenario(t *testing.T) {
	dir, st := testEnv(t)
	if _, err := st.StartSession("removed-scenario"); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	fa := &fakeAdapter{}
	var out bytes.Buffer
	err := Run(context.Background(), testOptions(dir, st, fa, "continue\n", &out), "1")
	if err == nil || !strings.Contains(err.Error(), "не загружается") {
		t.Fatalf("continue удалённого сценария = %v", err)
	}
	if !strings.Contains(out.String(), "Найдена незакрытая сессия") {
		t.Fatalf("вывод continue:\n%s", out.String())
	}
	cleanupActiveSession(t, st)
}

func TestRun_ContextCanceledDuringDetect(t *testing.T) {
	dir, st := testEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	fa := &fakeAdapter{checkFn: func(int) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	var out bytes.Buffer
	if err := Run(ctx, testOptions(dir, st, fa, "n\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "Прервано") || !strings.Contains(out.String(), "Стенд не восстановлен") {
		t.Fatalf("вывод при отмене:\n%s", out.String())
	}
	active, err := st.GetActiveSession()
	if err != nil || active == nil {
		t.Fatalf("после отказа восстанавливать сессия должна остаться активной: %+v, %v", active, err)
	}
	cleanupActiveSession(t, st)
}

func TestSolveLoop_UnknownAndExhaustedHints(t *testing.T) {
	dir, st := testEnv(t)
	fa := &fakeAdapter{}
	var out bytes.Buffer
	if err := Run(context.Background(), testOptions(dir, st, fa, "wat\nhint\nhint\ngiveup\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantContains(t, out.String(),
		"Неизвестная команда",
		"[1] первая подсказка",
		"подсказок больше нет",
		"gave_up",
	)
	wantNoActiveSession(t, st)
}

func TestSolveLoop_FinishErrorReported(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.yaml"), []byte(flowScenario), 0o600); err != nil {
		t.Fatalf("запись сценария: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fa := &fakeAdapter{checkFn: func(call int) (string, error) {
		if call == 1 {
			return "true", nil // detect
		}
		// На recheck закрываем store, чтобы Finish не смог закрыть сессию.
		_ = st.Close()
		return "false", nil
	}}
	var out bytes.Buffer
	if err := Run(context.Background(), testOptions(dir, st, fa, "done\n", &out), "1"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "ВНИМАНИЕ") {
		t.Fatalf("ошибка завершения не показана пользователю:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Решено.") {
		t.Fatalf("при ошибке Finish нельзя печатать успех:\n%s", out.String())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

func TestPrompter_ReadErrorsAndDefaults(t *testing.T) {
	var out bytes.Buffer
	p := NewPrompter(failingReader{}, &out)
	if _, err := p.Ask("q? "); err == nil || err.Error() != "read boom" {
		t.Fatalf("Ask при ошибке чтения = %v", err)
	}
	if _, err := p.AskYesNo("q?", true); err == nil || err.Error() != "read boom" {
		t.Fatalf("AskYesNo при ошибке чтения = %v", err)
	}
	active := &store.Session{ScenarioID: "demo", StartedAt: time.Now()}
	choice, err := handleActiveSession(p, &out, active)
	if err == nil || choice != activeSessionContinue {
		t.Fatalf("handleActiveSession при ошибке чтения = (%v, %v)", choice, err)
	}

	cases := []struct {
		input string
		def   bool
		want  bool
	}{
		{"yes\n", false, true},
		{"да\n", false, true},
		{"no\n", true, false},
		{"нет\n", true, false},
		{"maybe\n", true, true},
		{"maybe\n", false, false},
		{"\n", true, true},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		p := NewPrompter(strings.NewReader(tc.input), &buf)
		got, err := p.AskYesNo("?", tc.def)
		if err != nil || got != tc.want {
			t.Fatalf("AskYesNo(%q, %v) = (%v, %v), ожидалось %v", tc.input, tc.def, got, err, tc.want)
		}
	}
}

func TestProgressHelpersBranches(t *testing.T) {
	if isTerminalWriter(&bytes.Buffer{}) {
		t.Fatal("bytes.Buffer не терминал")
	}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open devnull: %v", err)
	}
	defer f.Close()
	if !isTerminalWriter(f) {
		t.Fatal("/dev/null — char device, ожидался true")
	}

	if got := recheckLine(-time.Second, 10*time.Second, 0); !strings.Contains(got, "0%") {
		t.Fatalf("recheckLine с отрицательным elapsed = %q", got)
	}
	if got := progressBar(1000, 10, 10); !strings.Contains(got, "█") {
		t.Fatalf("progressBar с done>total = %q", got)
	}
}
