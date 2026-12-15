package stand

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/store"
	"github.com/luthorwa/walrus/internal/version"
)

const healthyPSJSON = `[
  {"Name":"walrus-dcs1","Service":"dcs1","State":"running","Health":"healthy"},
  {"Name":"walrus-dcs2","Service":"dcs2","State":"running","Health":"healthy"},
  {"Name":"walrus-dcs3","Service":"dcs3","State":"running","Health":"healthy"},
  {"Name":"walrus-pg1","Service":"pg1","State":"running","Health":"healthy"},
  {"Name":"walrus-pg2","Service":"pg2","State":"running","Health":"healthy"},
  {"Name":"walrus-pg3","Service":"pg3","State":"running","Health":"healthy"},
  {"Name":"walrus-haproxy","Service":"haproxy","State":"running","Health":"healthy"},
  {"Name":"walrus-pgbouncer","Service":"pgbouncer","State":"running","Health":"healthy"},
  {"Name":"walrus-web","Service":"walrus-web","State":"running","Health":"healthy"}
]`

type fakeRunner struct {
	mu        sync.Mutex
	calls     []string
	runFn     func(ctx context.Context, dir string, stdout, stderr io.Writer, name string, args ...string) error
	captureFn func(ctx context.Context, dir, name string, args ...string) (string, string, error)
}

func (f *fakeRunner) record(name string, args ...string) string {
	line := name + " " + strings.Join(args, " ")
	f.mu.Lock()
	f.calls = append(f.calls, line)
	f.mu.Unlock()
	return line
}

func (f *fakeRunner) Run(ctx context.Context, dir string, stdout, stderr io.Writer, name string, args ...string) error {
	f.record(name, args...)
	if f.runFn != nil {
		return f.runFn(ctx, dir, stdout, stderr, name, args...)
	}
	return nil
}

func (f *fakeRunner) Capture(ctx context.Context, dir, name string, args ...string) (string, string, error) {
	f.record(name, args...)
	if f.captureFn != nil {
		return f.captureFn(ctx, dir, name, args...)
	}
	if name == "docker" && len(args) > 0 {
		switch {
		case args[0] == "info":
			return "27.0.0", "", nil
		case args[0] == "compose" && len(args) > 1 && args[1] == "version":
			return "Docker Compose version v2.29.0", "", nil
		case args[0] == "image":
			return "[]", "", nil
		case args[0] == "compose":
			joined := strings.Join(args, " ")
			switch {
			case strings.Contains(joined, " ps "):
				return healthyPSJSON, "", nil
			case strings.Contains(joined, " config --images"):
				return "walrus/lab:16\nwalrus/web:latest\n", "", nil
			}
		}
	}
	return "", "", nil
}

func (f *fakeRunner) hasCall(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func (f *fakeRunner) callsText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func healthyRunnerHealth() runner.Health {
	return runner.Health{
		Healthy: true,
		Nodes: []runner.HealthNode{
			{Name: "pg1", Role: "Leader", State: "running"},
			{Name: "pg2", Role: "Replica", State: "streaming"},
			{Name: "pg3", Role: "Replica", State: "streaming"},
		},
		Etcd: runner.EtcdHealth{Healthy: 3, Total: 3, Leader: "http://dcs1:2379"},
	}
}

func newWebServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/run/status" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"active":false}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newStandManager(t *testing.T, fr *fakeRunner) (*Manager, *strings.Builder) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("name: walrus\n"), 0o600); err != nil {
		t.Fatalf("запись compose: %v", err)
	}
	web := newWebServer(t, http.StatusOK)
	var out strings.Builder
	m := &Manager{
		ProjectDir:   dir,
		Out:          &out,
		WebURL:       web.URL,
		WaitTimeout:  time.Second,
		PollInterval: 10 * time.Millisecond,
		Runner:       fr,
		LookupPath:   func(string) (string, error) { return "/usr/bin/docker", nil },
		HealthFunc: func(context.Context) (runner.Health, error) {
			return healthyRunnerHealth(), nil
		},
		HTTPClient: &http.Client{Timeout: time.Second},
		HomeDir:    func() (string, error) { return t.TempDir(), nil },
	}
	return m, &out
}

func TestPreflight(t *testing.T) {
	m, _ := newStandManager(t, &fakeRunner{})
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight: %v", err)
	}

	oldDesktopPath := macDockerDesktopPath
	macDockerDesktopPath = filepath.Join(t.TempDir(), "no-docker")
	t.Cleanup(func() { macDockerDesktopPath = oldDesktopPath })
	m.LookupPath = func(string) (string, error) { return "", errors.New("not found") }
	if err := m.Preflight(context.Background()); !errors.Is(err, ErrDockerCLI) {
		t.Fatalf("без docker CLI: %v, ожидался ErrDockerCLI", err)
	}
	macDockerDesktopPath = oldDesktopPath

	m, _ = newStandManager(t, &fakeRunner{captureFn: func(_ context.Context, _, _ string, args ...string) (string, string, error) {
		if len(args) > 0 && args[0] == "info" {
			return "", "Cannot connect to the Docker daemon", errors.New("exit status 1")
		}
		return "", "", nil
	}})
	if err := m.Preflight(context.Background()); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("Docker выключен: %v, ожидался ErrDockerUnavailable", err)
	}

	m, _ = newStandManager(t, &fakeRunner{captureFn: func(_ context.Context, _, _ string, args ...string) (string, string, error) {
		if len(args) > 0 && args[0] == "info" {
			return "", "permission denied", errors.New("exit status 1")
		}
		return "", "", nil
	}})
	if err := m.Preflight(context.Background()); !errors.Is(err, ErrDockerUnavailable) || !strings.Contains(err.Error(), "группу docker") {
		t.Fatalf("permission denied: %v", err)
	}

	m, _ = newStandManager(t, &fakeRunner{captureFn: func(_ context.Context, _, _ string, args ...string) (string, string, error) {
		if len(args) > 0 && args[0] == "info" {
			return "27.0.0", "", nil
		}
		return "", "unknown command", errors.New("exit status 1")
	}})
	if err := m.Preflight(context.Background()); !errors.Is(err, ErrComposeUnavailable) {
		t.Fatalf("без compose: %v, ожидался ErrComposeUnavailable", err)
	}
}

func TestEnsureProjectExplicitAndEmbedded(t *testing.T) {
	t.Run("явный каталог без compose", func(t *testing.T) {
		m := &Manager{ProjectDir: t.TempDir()}
		if _, err := m.EnsureProject(); err == nil {
			t.Fatal("каталог без docker-compose.yml должен давать ошибку")
		}
	})

	t.Run("встроенные ассеты разворачиваются и переиспользуются", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("WALRUS_PROJECT_DIR", "")
		t.Chdir(t.TempDir())
		m := &Manager{HomeDir: func() (string, error) { return home, nil }}
		dir, err := m.EnsureProject()
		if err != nil {
			t.Fatalf("EnsureProject: %v", err)
		}
		if !strings.HasPrefix(dir, filepath.Join(home, ".walrus", "stand")) {
			t.Fatalf("каталог разворачивания = %q", dir)
		}
		for _, rel := range []string{
			"docker-compose.yml",
			"provisioning/Dockerfile",
			"provisioning/docker/entrypoint.sh",
			"cmd/walrus-web/Dockerfile",
			"scenarios",
			"go.mod",
			"go.sum",
		} {
			if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
				t.Errorf("после разворачивания нет %s: %v", rel, err)
			}
		}
		dir2, err := m.EnsureProject()
		if err != nil {
			t.Fatalf("повторный EnsureProject: %v", err)
		}
		if dir2 != dir {
			t.Fatalf("повторный вызов вернул другой каталог: %q != %q", dir2, dir)
		}
	})

	t.Run("WALRUS_PROJECT_DIR", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("name: walrus\n"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		t.Setenv("WALRUS_PROJECT_DIR", dir)
		got, err := (&Manager{}).EnsureProject()
		if err != nil || got != dir {
			t.Fatalf("EnsureProject через env = (%q, %v), ожидался %q", got, err, dir)
		}
	})
}

func TestStartAlreadyReady(t *testing.T) {
	fr := &fakeRunner{}
	m, out := newStandManager(t, fr)
	if err := markApplied(m.ProjectDir); err != nil {
		t.Fatalf("markApplied: %v", err)
	}
	if err := m.Start(context.Background(), StartOptions{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !strings.Contains(out.String(), "уже запущен") || !strings.Contains(out.String(), "Веб-интерфейс") {
		t.Fatalf("вывод Start уже готового стенда:\n%s", out.String())
	}
	if fr.hasCall(" up -d") || fr.hasCall(" pull") {
		t.Fatalf("для готового стенда не нужны compose pull/up:\n%s", fr.callsText())
	}
}

func TestStartAfterUpgradePullsAndUps(t *testing.T) {
	fr := &fakeRunner{}
	m, out := newStandManager(t, fr)
	// Стенд поднят прошлой версией: контейнеры healthy, образы есть,
	// в маркере — старый отпечаток.
	if err := os.WriteFile(filepath.Join(m.ProjectDir, appliedMarker), []byte("old\n"), 0o600); err != nil {
		t.Fatalf("запись маркера: %v", err)
	}
	if err := m.Start(context.Background(), StartOptions{}); err != nil {
		t.Fatalf("Start после обновления: %v", err)
	}
	if !fr.hasCall(" pull") || !fr.hasCall(" up -d --wait") {
		t.Fatalf("после обновления нужны pull и up:\n%s", fr.callsText())
	}
	if !strings.Contains(out.String(), "Обновляю образы") {
		t.Fatalf("нет сообщения об обновлении образов:\n%s", out.String())
	}
	if got, want := readAppliedFingerprint(m.ProjectDir), projectFingerprint(m.ProjectDir); got != want {
		t.Fatalf("маркер = %q, ожидался %q", got, want)
	}

	// Повторный start той же версией — снова короткий путь, без pull и up.
	fr.mu.Lock()
	fr.calls = nil
	fr.mu.Unlock()
	out.Reset()
	if err := m.Start(context.Background(), StartOptions{}); err != nil {
		t.Fatalf("повторный Start: %v", err)
	}
	if fr.hasCall(" pull") || fr.hasCall(" up -d") {
		t.Fatalf("повторный start должен быть no-op:\n%s", fr.callsText())
	}
	if !strings.Contains(out.String(), "уже запущен") {
		t.Fatalf("вывод повторного start:\n%s", out.String())
	}
}

func TestStartNewVersionPullsEvenWithSameCompose(t *testing.T) {
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	version.Version = "v1.0.1"

	fr := &fakeRunner{}
	m, _ := newStandManager(t, fr)
	if err := markApplied(m.ProjectDir); err != nil {
		t.Fatalf("markApplied: %v", err)
	}
	// Та же машина, тот же compose, но бинарник обновился: тег :latest тот
	// же, а образ в registry мог измениться.
	version.Version = "v1.0.2"
	if err := m.Start(context.Background(), StartOptions{}); err != nil {
		t.Fatalf("Start после смены версии: %v", err)
	}
	if !fr.hasCall(" pull") || !fr.hasCall(" up -d") {
		t.Fatalf("смена версии должна запускать pull и up:\n%s", fr.callsText())
	}
}

func TestStartUpgradeOfflineUsesLocalImages(t *testing.T) {
	fr := &fakeRunner{}
	fr.runFn = func(_ context.Context, _ string, _, _ io.Writer, _ string, args ...string) error {
		if strings.Contains(strings.Join(args, " "), " pull") {
			return errors.New("registry unavailable")
		}
		return nil
	}
	m, out := newStandManager(t, fr)
	if err := os.WriteFile(filepath.Join(m.ProjectDir, appliedMarker), []byte("old\n"), 0o600); err != nil {
		t.Fatalf("запись маркера: %v", err)
	}
	if err := m.Start(context.Background(), StartOptions{}); err != nil {
		t.Fatalf("Start офлайн после обновления: %v", err)
	}
	if fr.hasCall(" build") {
		t.Fatalf("при наличии локальных образов не нужно пересобирать:\n%s", fr.callsText())
	}
	if !fr.hasCall(" up -d --wait") {
		t.Fatalf("нужен compose up на локальных образах:\n%s", fr.callsText())
	}
	if !strings.Contains(out.String(), "использую локальные") {
		t.Fatalf("нет предупреждения про локальные образы:\n%s", out.String())
	}
	if readAppliedFingerprint(m.ProjectDir) == projectFingerprint(m.ProjectDir) {
		t.Fatal("при неудачном pull маркер не должен обновляться — следующий start повторит попытку")
	}
}

func TestStartBuildMarksApplied(t *testing.T) {
	fr := &fakeRunner{}
	m, _ := newStandManager(t, fr)
	if err := m.Start(context.Background(), StartOptions{Build: true}); err != nil {
		t.Fatalf("Start --build: %v", err)
	}
	if got, want := readAppliedFingerprint(m.ProjectDir), projectFingerprint(m.ProjectDir); got == "" || got != want {
		t.Fatalf("после --build маркер = %q, ожидался %q (иначе следующий start перетрёт локальные образы через pull)", got, want)
	}
}

func TestStartFreshBuildPullAndWait(t *testing.T) {
	t.Run("чистый старт без сборки", func(t *testing.T) {
		fr := &fakeRunner{}
		// ps пуст -> стенд не готов, идём в up.
		fr.captureFn = func(_ context.Context, _, name string, args ...string) (string, string, error) {
			if name == "docker" && len(args) > 0 {
				switch {
				case args[0] == "info":
					return "27.0.0", "", nil
				case args[0] == "compose" && len(args) > 1 && args[1] == "version":
					return "ok", "", nil
				case args[0] == "image":
					return "[]", "", nil
				case args[0] == "compose":
					joined := strings.Join(args, " ")
					if strings.Contains(joined, " ps ") {
						return "[]", "", nil
					}
					if strings.Contains(joined, " config --images") {
						return "img1\n", "", nil
					}
				}
			}
			return "", "", nil
		}
		m, out := newStandManager(t, fr)
		if err := m.Start(context.Background(), StartOptions{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !fr.hasCall(" up -d --wait --wait-timeout 1") {
			t.Fatalf("не было compose up --wait:\n%s", fr.callsText())
		}
		if !strings.Contains(out.String(), "Стенд готов") {
			t.Fatalf("вывод Start:\n%s", out.String())
		}
	})

	t.Run("build", func(t *testing.T) {
		fr := &fakeRunner{}
		m, out := newStandManager(t, fr)
		if err := m.Start(context.Background(), StartOptions{Build: true}); err != nil {
			t.Fatalf("Start --build: %v", err)
		}
		if !fr.hasCall(" build") || !strings.Contains(out.String(), "Сборка образов") {
			t.Fatalf("build не вызван:\n%s\n%s", fr.callsText(), out.String())
		}
	})

	t.Run("pull падает — собираем локально", func(t *testing.T) {
		fr := &fakeRunner{}
		fr.runFn = func(_ context.Context, _ string, _, _ io.Writer, _ string, args ...string) error {
			if strings.Contains(strings.Join(args, " "), " pull") {
				return errors.New("registry unavailable")
			}
			return nil
		}
		fr.captureFn = func(_ context.Context, _, name string, args ...string) (string, string, error) {
			if name == "docker" && len(args) > 0 {
				switch {
				case args[0] == "info":
					return "27.0.0", "", nil
				case args[0] == "compose" && len(args) > 1 && args[1] == "version":
					return "ok", "", nil
				case args[0] == "image":
					return "", "", errors.New("no such image")
				case args[0] == "compose":
					joined := strings.Join(args, " ")
					if strings.Contains(joined, " ps ") {
						return "[]", "", nil
					}
					if strings.Contains(joined, " config --images") {
						return "img1\n", "", nil
					}
				}
			}
			return "", "", nil
		}
		m, out := newStandManager(t, fr)
		if err := m.Start(context.Background(), StartOptions{}); err != nil {
			t.Fatalf("Start с fallback build: %v", err)
		}
		if !fr.hasCall(" pull") || !fr.hasCall(" build") {
			t.Fatalf("ожидались pull и build:\n%s", fr.callsText())
		}
		if !strings.Contains(out.String(), "собираю локально") {
			t.Fatalf("нет сообщения про локальную сборку:\n%s", out.String())
		}
	})

	t.Run("ошибка готовности по таймауту", func(t *testing.T) {
		fr := &fakeRunner{}
		fr.captureFn = func(_ context.Context, _, name string, args ...string) (string, string, error) {
			if name == "docker" && len(args) > 0 {
				switch {
				case args[0] == "info":
					return "27.0.0", "", nil
				case args[0] == "compose" && len(args) > 1 && args[1] == "version":
					return "ok", "", nil
				case args[0] == "compose" && strings.Contains(strings.Join(args, " "), " ps "):
					return "[]", "", nil
				case args[0] == "compose" && strings.Contains(strings.Join(args, " "), " config --images"):
					return "img\n", "", nil
				case args[0] == "image":
					return "[]", "", nil
				}
			}
			return "", "", nil
		}
		m, _ := newStandManager(t, fr)
		m.WaitTimeout = 40 * time.Millisecond
		m.PollInterval = 10 * time.Millisecond
		m.HealthFunc = func(context.Context) (runner.Health, error) {
			return runner.Health{}, errors.New("not ready")
		}
		err := m.Start(context.Background(), StartOptions{})
		if err == nil || !strings.Contains(err.Error(), "не стал готов") {
			t.Fatalf("Start при недоступном кластере = %v", err)
		}
	})
}

func TestStartWithActiveSessionSkipsStrictClusterWait(t *testing.T) {
	fr := &fakeRunner{}
	fr.captureFn = func(_ context.Context, _, name string, args ...string) (string, string, error) {
		if name == "docker" && len(args) > 0 {
			switch {
			case args[0] == "info":
				return "27.0.0", "", nil
			case args[0] == "compose" && len(args) > 1 && args[1] == "version":
				return "ok", "", nil
			case args[0] == "compose" && strings.Contains(strings.Join(args, " "), " ps "):
				return "[]", "", nil
			case args[0] == "compose" && strings.Contains(strings.Join(args, " "), " config --images"):
				return "img\n", "", nil
			case args[0] == "image":
				return "[]", "", nil
			}
		}
		return "", "", nil
	}
	m, _ := newStandManager(t, fr)
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if _, err := st.StartSession("demo"); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	_ = st.Close()
	m.StateDB = dbPath
	m.HealthFunc = func(context.Context) (runner.Health, error) {
		return runner.Health{Healthy: false}, nil // сценарий намеренно сломал кластер
	}
	if err := m.Start(context.Background(), StartOptions{}); err != nil {
		t.Fatalf("Start с активной сессией: %v", err)
	}
}

func TestStopRestartReset(t *testing.T) {
	fr := &fakeRunner{}
	m, out := newStandManager(t, fr)
	if err := m.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !fr.hasCall(" stop -t 45") || !strings.Contains(out.String(), "сохранены") {
		t.Fatalf("Stop: calls=%s out=%s", fr.callsText(), out.String())
	}

	fr = &fakeRunner{}
	m, out = newStandManager(t, fr)
	// Чтобы Restart пошёл в up, а не завершился на alreadyReady.
	m.Out = out
	fr.captureFn = func(_ context.Context, _, name string, args ...string) (string, string, error) {
		if name == "docker" && len(args) > 0 {
			switch {
			case args[0] == "info":
				return "27.0.0", "", nil
			case args[0] == "compose" && len(args) > 1 && args[1] == "version":
				return "ok", "", nil
			case args[0] == "compose" && strings.Contains(strings.Join(args, " "), " ps "):
				return "[]", "", nil
			case args[0] == "compose" && strings.Contains(strings.Join(args, " "), " config --images"):
				return "img\n", "", nil
			case args[0] == "image":
				return "[]", "", nil
			}
		}
		return "", "", nil
	}
	if err := m.Restart(context.Background()); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if !fr.hasCall(" stop -t 45") || !fr.hasCall(" up -d --wait") {
		t.Fatalf("Restart должен сделать stop и start:\n%s", fr.callsText())
	}

	fr = &fakeRunner{}
	m, out = newStandManager(t, fr)
	if err := m.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !fr.hasCall(" down -v") || !fr.hasCall(" up -d --wait") {
		t.Fatalf("Reset должен сделать down -v и up:\n%s", fr.callsText())
	}
	if !strings.Contains(out.String(), "Стенд пересоздан") {
		t.Fatalf("вывод Reset:\n%s", out.String())
	}
}

func TestStatusHealthyAndSession(t *testing.T) {
	fr := &fakeRunner{}
	m, _ := newStandManager(t, fr)
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	id, err := st.StartSession("replication-lag")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := st.UpdateHintsUsed(id, 2); err != nil {
		t.Fatalf("UpdateHintsUsed: %v", err)
	}
	_ = st.Close()
	m.StateDB = dbPath

	status, err := m.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !status.Healthy || status.ExitCode() != 0 {
		t.Fatalf("status = %+v, ожидался healthy/0", status)
	}
	if !status.DockerAvailable || status.DockerVersion != "27.0.0" {
		t.Fatalf("docker = %+v", status)
	}
	if len(status.Containers) != 9 || !status.WebAvailable || status.Health == nil {
		t.Fatalf("неполный status: %+v", status)
	}
	if status.ActiveSession == nil || status.ActiveSession.ScenarioID != "replication-lag" || status.ActiveSession.HintsUsed != 2 {
		t.Fatalf("active session = %+v", status.ActiveSession)
	}
	text := FormatStatus(status)
	for _, want := range []string{
		"Docker: запущен (27.0.0)",
		"Стенд: 9/9 контейнеров запущено, 9 healthy",
		"Patroni: 3 узлов (1 leader, 2 replica), healthy",
		"etcd: 3/3, лидер http://dcs1:2379",
		"Веб-интерфейс: доступен",
		"Активная сессия: replication-lag",
		"Итог: стенд здоров",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("в FormatStatus нет %q:\n%s", want, text)
		}
	}
}

func TestStatusDegradedAndErrors(t *testing.T) {
	t.Run("Docker недоступен", func(t *testing.T) {
		fr := &fakeRunner{captureFn: func(_ context.Context, _, _ string, args ...string) (string, string, error) {
			if len(args) > 0 && args[0] == "info" {
				return "", "Cannot connect to the Docker daemon", errors.New("exit status 1")
			}
			return "", "", nil
		}}
		m, _ := newStandManager(t, fr)
		web := newWebServer(t, http.StatusOK)
		m.WebURL = web.URL
		m.StateDB = filepath.Join(t.TempDir(), "state.db")
		status, err := m.Status(context.Background())
		if err != nil {
			t.Fatalf("Status не должен возвращать ошибку: %v", err)
		}
		if status.DockerAvailable || status.Healthy || status.ExitCode() != 2 {
			t.Fatalf("status = %+v, ожидался Docker unavailable/2", status)
		}
		if status.DockerError == "" || status.ActiveSession != nil {
			t.Fatalf("status = %+v", status)
		}
		text := FormatStatus(status)
		for _, want := range []string{"Docker: недоступен", "Итог: Docker недоступен", "Активная сессия: нет"} {
			if !strings.Contains(text, want) {
				t.Errorf("нет %q в выводе:\n%s", want, text)
			}
		}
	})

	t.Run("нет compose", func(t *testing.T) {
		fr := &fakeRunner{captureFn: func(_ context.Context, _, _ string, args ...string) (string, string, error) {
			if len(args) > 0 && args[0] == "info" {
				return "27.0.0", "", nil
			}
			return "", "no compose", errors.New("exit status 1")
		}}
		m, _ := newStandManager(t, fr)
		m.StateDB = filepath.Join(t.TempDir(), "state.db")
		status, _ := m.Status(context.Background())
		if !status.DockerAvailable || status.ComposeAvailable || status.Healthy || status.ExitCode() != 1 {
			t.Fatalf("status = %+v", status)
		}
		if !strings.Contains(FormatStatus(status), "docker compose недоступен") {
			t.Fatalf("вывод: %s", FormatStatus(status))
		}
	})

	t.Run("ошибка compose ps", func(t *testing.T) {
		fr := &fakeRunner{captureFn: func(_ context.Context, _, name string, args ...string) (string, string, error) {
			if name == "docker" && len(args) > 0 {
				switch args[0] {
				case "info":
					return "27.0.0", "", nil
				case "compose":
					if len(args) > 1 && args[1] == "version" {
						return "ok", "", nil
					}
					return "", "ps failed", errors.New("exit status 1")
				}
			}
			return "", "", nil
		}}
		m, _ := newStandManager(t, fr)
		m.StateDB = filepath.Join(t.TempDir(), "state.db")
		status, _ := m.Status(context.Background())
		if status.ContainersError == "" || status.Healthy || status.ExitCode() != 1 {
			t.Fatalf("status = %+v", status)
		}
		if !strings.Contains(FormatStatus(status), "docker compose ps") {
			t.Fatalf("вывод: %s", FormatStatus(status))
		}
	})

	t.Run("health и web упали", func(t *testing.T) {
		fr := &fakeRunner{}
		m, _ := newStandManager(t, fr)
		m.StateDB = filepath.Join(t.TempDir(), "state.db")
		m.HealthFunc = func(context.Context) (runner.Health, error) {
			return runner.Health{}, errors.New("cluster down")
		}
		web := newWebServer(t, http.StatusServiceUnavailable)
		m.WebURL = web.URL
		status, _ := m.Status(context.Background())
		if status.Healthy || status.HealthError == "" || status.WebError == "" || status.ExitCode() != 1 {
			t.Fatalf("status = %+v", status)
		}
		text := FormatStatus(status)
		if !strings.Contains(text, "Кластер: cluster down") || !strings.Contains(text, "Веб-интерфейс: недоступен") {
			t.Fatalf("вывод: %s", text)
		}
	})

	t.Run("ошибка state db", func(t *testing.T) {
		fr := &fakeRunner{}
		m, _ := newStandManager(t, fr)
		m.StateDB = t.TempDir() // каталог вместо файла
		status, _ := m.Status(context.Background())
		if status.SessionError == "" {
			t.Fatalf("ожидалась SessionError: %+v", status)
		}
		if !strings.Contains(FormatStatus(status), "ошибка чтения") {
			t.Fatalf("вывод: %s", FormatStatus(status))
		}
	})

	t.Run("web недоступен по сети", func(t *testing.T) {
		fr := &fakeRunner{}
		m, _ := newStandManager(t, fr)
		m.StateDB = filepath.Join(t.TempDir(), "state.db")
		m.WebURL = "http://127.0.0.1:1"
		m.HTTPClient = &http.Client{Timeout: 100 * time.Millisecond}
		status, _ := m.Status(context.Background())
		if status.WebAvailable || status.WebError == "" {
			t.Fatalf("status = %+v", status)
		}
	})
}

func TestParseComposePS_NDJSONAndEmpty(t *testing.T) {
	ndjson := `{"Name":"walrus-pg1","Service":"pg1","State":"running","Health":"healthy"}
{"Name":"walrus-web","Service":"walrus-web","State":"running","Health":"starting"}`
	list, err := parseComposePS(ndjson)
	if err != nil {
		t.Fatalf("parseComposePS NDJSON: %v", err)
	}
	if len(list) != 2 || list[0].Name != "walrus-pg1" || list[1].Health != "starting" {
		t.Fatalf("list = %+v", list)
	}
	empty, err := parseComposePS("  ")
	if err != nil || len(empty) != 0 {
		t.Fatalf("пустой вывод: %v, %v", empty, err)
	}
	if _, err := parseComposePS("not json"); err == nil {
		t.Fatal("битый JSON должен давать ошибку")
	}
	if containersHealthy([]ContainerStatus{{State: "running", Health: "starting"}}) {
		t.Fatal("неполный/нездоровый список не должен считаться healthy")
	}
}
