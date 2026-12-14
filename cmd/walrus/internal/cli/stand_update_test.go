package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/luthorwa/walrus/internal/stand"
	"github.com/luthorwa/walrus/internal/update"
	"github.com/luthorwa/walrus/internal/version"
)

const cliHealthyPS = `[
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

type cliFakeRunner struct {
	mu        sync.Mutex
	calls     []string
	ps        string
	infoError error
	runFn     func(args []string) error
}

func (f *cliFakeRunner) Run(_ context.Context, _ string, _, _ io.Writer, _ string, args ...string) error {
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(args, " "))
	f.mu.Unlock()
	if f.runFn != nil {
		return f.runFn(args)
	}
	return nil
}

func (f *cliFakeRunner) Capture(_ context.Context, _, _ string, args ...string) (string, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(args, " "))
	ps := f.ps
	f.mu.Unlock()
	if len(args) > 0 {
		switch {
		case args[0] == "info":
			if f.infoError != nil {
				return "", "Cannot connect to the Docker daemon", f.infoError
			}
			return "27.0.0", "", nil
		case args[0] == "compose" && len(args) > 1 && args[1] == "version":
			return "Docker Compose version v2.29.0", "", nil
		case args[0] == "image":
			return "[]", "", nil
		case args[0] == "compose":
			joined := strings.Join(args, " ")
			if strings.Contains(joined, " ps ") {
				if ps != "" {
					return ps, "", nil
				}
				return "[]", "", nil
			}
			if strings.Contains(joined, " config --images") {
				return "img\n", "", nil
			}
		}
	}
	return "", "", nil
}

func (f *cliFakeRunner) hasCall(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func cliTestManager(t *testing.T, fr *cliFakeRunner, out *bytes.Buffer) *stand.Manager {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("name: walrus\n"), 0o600); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/run/status" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"active":false}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(web.Close)
	return &stand.Manager{
		ProjectDir:   dir,
		StateDB:      filepath.Join(t.TempDir(), "state.db"),
		Out:          out,
		WebURL:       web.URL,
		WaitTimeout:  time.Second,
		PollInterval: 10 * time.Millisecond,
		Runner:       fr,
		LookupPath:   func(string) (string, error) { return "/usr/bin/docker", nil },
		HealthFunc: func(context.Context) (runner.Health, error) {
			return runner.Health{
				Healthy: true,
				Nodes: []runner.HealthNode{
					{Name: "pg1", Role: "Leader", State: "running"},
					{Name: "pg2", Role: "Replica", State: "streaming"},
					{Name: "pg3", Role: "Replica", State: "streaming"},
				},
				Etcd: runner.EtcdHealth{Healthy: 3, Total: 3},
			}, nil
		},
		HomeDir: func() (string, error) { return t.TempDir(), nil },
	}
}

func TestLifecycleCommandsWiring(t *testing.T) {
	t.Run("start --build", func(t *testing.T) {
		fr := &cliFakeRunner{}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		opts.stand = cliTestManager(t, fr, &out)
		cmd := newStartCommand(opts)
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--build"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("start --build: %v", err)
		}
		if !fr.hasCall(" build") || !fr.hasCall(" up -d --wait") {
			t.Fatalf("start --build не вызвал build/up: %v", fr.calls)
		}
		if !strings.Contains(out.String(), "Стенд готов") {
			t.Fatalf("вывод start:\n%s", out.String())
		}
	})

	t.Run("stop", func(t *testing.T) {
		fr := &cliFakeRunner{}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		opts.stand = cliTestManager(t, fr, &out)
		cmd := newStopCommand(opts)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if !fr.hasCall(" stop -t 45") || !strings.Contains(out.String(), "остановлен") {
			t.Fatalf("stop: calls=%v out=%s", fr.calls, out.String())
		}
	})

	t.Run("restart", func(t *testing.T) {
		fr := &cliFakeRunner{}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		opts.stand = cliTestManager(t, fr, &out)
		cmd := newRestartCommand(opts)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("restart: %v", err)
		}
		if !fr.hasCall(" stop -t 45") || !fr.hasCall(" up -d --wait") {
			t.Fatalf("restart: %v", fr.calls)
		}
	})
}

func TestStatusCommandAndExitCodes(t *testing.T) {
	t.Run("healthy text", func(t *testing.T) {
		fr := &cliFakeRunner{ps: cliHealthyPS}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		opts.stand = cliTestManager(t, fr, &out)
		cmd := newStatusCommand(opts)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("status: %v", err)
		}
		if !strings.Contains(out.String(), "Итог: стенд здоров") {
			t.Fatalf("вывод status:\n%s", out.String())
		}
	})

	t.Run("healthy json", func(t *testing.T) {
		fr := &cliFakeRunner{ps: cliHealthyPS}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		opts.stand = cliTestManager(t, fr, &out)
		cmd := newStatusCommand(opts)
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--json"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("status --json: %v", err)
		}
		var st stand.Status
		if err := json.Unmarshal(out.Bytes(), &st); err != nil {
			t.Fatalf("разбор JSON status: %v\n%s", err, out.String())
		}
		if !st.Healthy || !st.DockerAvailable {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("Docker недоступен -> код 2", func(t *testing.T) {
		fr := &cliFakeRunner{infoError: errors.New("exit status 1")}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		opts.stand = cliTestManager(t, fr, &out)
		cmd := newStatusCommand(opts)
		cmd.SetOut(&out)
		err := cmd.Execute()
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Code != 2 || !IsSilent(err) {
			t.Fatalf("status Docker off: err=%v", err)
		}
		if !strings.Contains(out.String(), "Docker: недоступен") {
			t.Fatalf("вывод status:\n%s", out.String())
		}
	})

	t.Run("деградирован -> код 1", func(t *testing.T) {
		fr := &cliFakeRunner{ps: cliHealthyPS}
		var out bytes.Buffer
		opts := &rootOptions{out: &out, errOut: &out}
		m := cliTestManager(t, fr, &out)
		m.HealthFunc = func(context.Context) (runner.Health, error) {
			return runner.Health{}, errors.New("cluster down")
		}
		opts.stand = m
		cmd := newStatusCommand(opts)
		cmd.SetOut(&out)
		err := cmd.Execute()
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Code != 1 || !IsSilent(err) {
			t.Fatalf("status degraded: err=%v", err)
		}
		if !strings.Contains(out.String(), "Итог: стенд остановлен или деградирован") {
			t.Fatalf("вывод status:\n%s", out.String())
		}
	})
}

func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := newVersionCommand(&rootOptions{})
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.Contains(out.String(), "walrus ") || !strings.Contains(out.String(), version.String()) {
		t.Fatalf("вывод version: %q", out.String())
	}
}

func TestReadonlyBlocksStandCommands(t *testing.T) {
	t.Setenv(readonlyEnv, "1")
	for _, name := range []string{"start", "stop", "restart", "update"} {
		t.Run(name, func(t *testing.T) {
			opts := &rootOptions{in: strings.NewReader(""), out: io.Discard, errOut: io.Discard}
			var cmd interface {
				SetArgs([]string)
				Execute() error
			}
			switch name {
			case "start":
				cmd = newStartCommand(opts)
			case "stop":
				cmd = newStopCommand(opts)
			case "restart":
				cmd = newRestartCommand(opts)
			case "update":
				cmd = newUpdateCommand(opts)
			}
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "диагностической вкладке") {
				t.Fatalf("%s в readonly = %v", name, err)
			}
		})
	}
}

func TestUpdateCommandCheckAndInstall(t *testing.T) {
	asset := []byte("new-binary")
	sum := sha256HexForTest(asset)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.2.0",
				"assets": []map[string]string{
					{"name": "walrus-testos-testarch", "browser_download_url": base + "/asset"},
					{"name": "checksums.txt", "browser_download_url": base + "/checksums.txt"},
				},
			})
		case "/asset":
			_, _ = w.Write(asset)
		case "/checksums.txt":
			_, _ = w.Write([]byte(sum + "  walrus-testos-testarch\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "walrus")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write target: %v", err)
	}
	newClient := func() *update.Client {
		return &update.Client{
			HTTPClient:     srv.Client(),
			LatestURL:      srv.URL + "/latest",
			GOOS:           "testos",
			GOARCH:         "testarch",
			CurrentVersion: "v0.1.0",
			Executable:     func() (string, error) { return target, nil },
		}
	}

	// --check ничего не меняет.
	var out bytes.Buffer
	opts := &rootOptions{out: &out, errOut: &out, updateClient: newClient()}
	cmd := newUpdateCommand(opts)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--check"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("update --check: %v", err)
	}
	if !strings.Contains(out.String(), "Доступно обновление: v0.1.0 -> v0.2.0") {
		t.Fatalf("вывод --check:\n%s", out.String())
	}
	if got, _ := os.ReadFile(target); string(got) != "old-binary" {
		t.Fatal("--check не должен менять бинарник")
	}

	// Реальное обновление.
	out.Reset()
	opts.updateClient = newClient()
	cmd = newUpdateCommand(opts)
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("update: %v", err)
	}
	if !strings.Contains(out.String(), "Walrus обновлён до 0.2.0") {
		t.Fatalf("вывод update:\n%s", out.String())
	}
	if got, _ := os.ReadFile(target); string(got) != string(asset) {
		t.Fatalf("бинарник не обновился: %q", got)
	}

	// Уже последняя версия.
	out.Reset()
	cUp := newClient()
	cUp.CurrentVersion = "v0.2.0"
	opts.updateClient = cUp
	cmd = newUpdateCommand(opts)
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("update up-to-date: %v", err)
	}
	if !strings.Contains(out.String(), "Установлена последняя версия") {
		t.Fatalf("вывод up-to-date:\n%s", out.String())
	}
}

func TestUpdateCommandError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	opts := &rootOptions{
		out: io.Discard,
		updateClient: &update.Client{
			HTTPClient: srv.Client(),
			LatestURL:  srv.URL,
			GOOS:       "testos",
			GOARCH:     "testarch",
		},
	}
	cmd := newUpdateCommand(opts)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "проверка обновлений") {
		t.Fatalf("update при ошибке сервера = %v", err)
	}
}

func TestConnectDaemonUnavailable(t *testing.T) {
	withFakeDocker(t, "daemon-fail")
	var out, errOut bytes.Buffer
	cmd := newConnectCommand(&rootOptions{in: strings.NewReader(""), out: &out, errOut: &errOut})
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"pg1", "--", "true"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "Docker недоступен") {
		t.Fatalf("connect при выключенном Docker = %v", err)
	}
	if strings.Contains(err.Error(), "контейнер walrus-pg1") {
		t.Fatalf("не должен путать выключенный Docker с контейнером: %v", err)
	}
}

func sha256HexForTest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
