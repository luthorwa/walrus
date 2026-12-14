package cli

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/stand"
	"github.com/luthorwa/walrus/internal/store"
)

const fakeDockerScript = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
mode="${FAKE_DOCKER_MODE:-ok}"
case "$1" in
info)
  if [ "$mode" = "daemon-fail" ]; then echo "Cannot connect to the Docker daemon" >&2; exit 1; fi
  echo "${FAKE_DOCKER_VERSION:-27.0.0}"; exit 0;;
compose)
  if [ "$2" = "version" ]; then echo "Docker Compose version v2.29.0"; exit 0; fi
  if [ "$mode" = "compose-fail" ]; then echo "compose boom" >&2; exit 1; fi
  exit 0;;
inspect)
  if [ "$mode" = "inspect-fail" ]; then exit 1; fi
  if [ "$mode" = "inspect-stopped" ]; then echo false; exit 0; fi
  echo true; exit 0;;
exec)
  if [ "$mode" = "exec-fail" ]; then exit 1; fi
  if [ "$mode" = "etcd-fallback" ]; then
    if [ "$2" = "walrus-dcs1" ]; then echo "not json"; else echo "$FAKE_ETCD_JSON"; fi
    exit 0
  fi
  if [ "$mode" = "etcd" ]; then echo "$FAKE_ETCD_JSON"; exit 0; fi
  if [ "$mode" = "patroni-fallback" ]; then
    if [ "$2" = "walrus-pg1" ]; then echo "not json"; else echo "$FAKE_PATRONI_JSON"; fi
    exit 0
  fi
  if [ "$mode" = "patroni" ]; then echo "$FAKE_PATRONI_JSON"; exit 0; fi
  if [ "$mode" = "patroni-empty" ]; then exit 0; fi
  echo "exec-ok"; exit 0;;
esac
echo "unexpected $*" >&2
exit 1
`

// withFakeDocker кладёт скрипт docker в начало PATH и возвращает путь к логу.
func withFakeDocker(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "docker")
	if err := os.WriteFile(path, []byte(fakeDockerScript), 0o755); err != nil {
		t.Fatalf("запись fake docker: %v", err)
	}
	logPath := filepath.Join(dir, "docker.log")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", logPath)
	t.Setenv("FAKE_DOCKER_MODE", mode)
	return logPath
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("чтение %s: %v", path, err)
	}
	return string(data)
}

func resetTestManager(t *testing.T, dbPath string, out io.Writer) *stand.Manager {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("name: walrus\n"), 0o600); err != nil {
		t.Fatalf("запись compose: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/run/status" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"active":false}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return &stand.Manager{
		ProjectDir:   dir,
		StateDB:      dbPath,
		Out:          out,
		WebURL:       srv.URL,
		WaitTimeout:  time.Second,
		PollInterval: 10 * time.Millisecond,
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
	}
}

const cliScenario = `id: 7
title: replication-lag
description: "Репликация отстаёт"
solution: "Разбор сценария."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`

func writeCLIScenario(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "s.yaml"), []byte(cliScenario), 0o600); err != nil {
		t.Fatalf("запись сценария: %v", err)
	}
	return dir
}

func TestRunCLI_ListWithBestTimeAndLintErrors(t *testing.T) {
	dir := writeCLIScenario(t)
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if _, err := st.RecordBestTime("replication-lag", 75, 2); err != nil {
		t.Fatalf("RecordBestTime: %v", err)
	}
	_ = st.Close()

	var out, errOut bytes.Buffer
	if err := runCLI([]string{"--scenarios-dir", dir, "--state-db", dbPath, "list"},
		strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("runCLI list: %v", err)
	}
	if !strings.Contains(out.String(), "1m15s (2 подсказок)") {
		t.Fatalf("list не показал рекорд:\n%s", out.String())
	}

	out.Reset()
	if err := runCLI([]string{"--scenarios-dir", dir, "lint", "999"},
		strings.NewReader(""), &out, &errOut); err == nil {
		t.Fatal("lint по неизвестному id должен возвращать ошибку")
	}

	out.Reset()
	if err := runCLI([]string{"--node", "broken", "--scenarios-dir", dir, "list"},
		strings.NewReader(""), &out, &errOut); err == nil {
		t.Fatal("некорректный --node должен давать ошибку")
	}

	out.Reset()
	if err := runCLI([]string{"--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("runCLI --help: %v", err)
	}
	if !strings.Contains(out.String(), "list") || !strings.Contains(out.String(), "connect") {
		t.Fatalf("в help нет списка команд:\n%s", out.String())
	}
}

func TestListAndLintErrors(t *testing.T) {
	t.Run("list: нет каталога сценариев", func(t *testing.T) {
		cmd := newListCommand(&rootOptions{
			scenariosDir: filepath.Join(t.TempDir(), "missing"),
			stateDB:      filepath.Join(t.TempDir(), "state.db"),
		})
		cmd.SetOut(io.Discard)
		if err := cmd.Execute(); err == nil {
			t.Fatal("list с несуществующим каталогом должен падать")
		}
	})

	t.Run("list: ошибка чтения рекорда", func(t *testing.T) {
		dir := writeCLIScenario(t)
		dbPath := filepath.Join(t.TempDir(), "state.db")
		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		_ = st.Close()

		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		if _, err := db.Exec(`DROP TABLE best_times`); err != nil {
			_ = db.Close()
			t.Fatalf("DROP TABLE: %v", err)
		}
		// Несовместимая таблица переживёт CREATE TABLE IF NOT EXISTS в Open,
		// но SELECT колонок рекорда в list упадёт.
		if _, err := db.Exec(`CREATE TABLE best_times (wrong TEXT)`); err != nil {
			_ = db.Close()
			t.Fatalf("CREATE TABLE best_times: %v", err)
		}
		_ = db.Close()

		cmd := newListCommand(&rootOptions{scenariosDir: dir, stateDB: dbPath})
		cmd.SetOut(io.Discard)
		if err := cmd.Execute(); err == nil {
			t.Fatal("list при отсутствии best_times должен падать")
		}
	})

	t.Run("list: ошибка открытия state-db", func(t *testing.T) {
		dir := writeCLIScenario(t)
		cmd := newListCommand(&rootOptions{scenariosDir: dir, stateDB: t.TempDir()})
		cmd.SetOut(io.Discard)
		if err := cmd.Execute(); err == nil {
			t.Fatal("list с каталогом вместо state-db должен падать")
		}
	})

	t.Run("lint: ошибки загрузки и поиска", func(t *testing.T) {
		var out bytes.Buffer
		if err := lintScenarios(&out, filepath.Join(t.TempDir(), "missing"), nil); err == nil {
			t.Fatal("lint с несуществующим каталогом должен падать")
		}
		dir := writeCLIScenario(t)
		if err := lintScenarios(&out, dir, []string{"999"}); err == nil {
			t.Fatal("lint с неизвестным id должен падать")
		}
	})
}

func TestRunCommand_Validation(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"взаимоисключающие флаги", []string{"random", "--resolved", "--unresolved"}, "взаимоисключающие"},
		{"флаг только для random", []string{"1", "--resolved"}, "только с random"},
		{"флаг только для random (unresolved)", []string{"1", "--unresolved"}, "только с random"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newRunCommand(&rootOptions{in: strings.NewReader(""), out: io.Discard, errOut: io.Discard})
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, ожидалось %q", err, tc.want)
			}
		})
	}

	t.Run("пустой каталог сценариев доходит до runner.Run", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(t.TempDir(), "state.db")
		var out bytes.Buffer
		err := runCLI([]string{"--scenarios-dir", dir, "--state-db", dbPath, "run", "random"},
			strings.NewReader(""), &out, &out)
		if err == nil || !strings.Contains(err.Error(), "сценариев") {
			t.Fatalf("run random в пустом каталоге = %v", err)
		}
	})
}

func TestResetCommand_WithFakeDocker(t *testing.T) {
	t.Run("закрывает активную сессию", func(t *testing.T) {
		logPath := withFakeDocker(t, "ok")
		dbPath := filepath.Join(t.TempDir(), "state.db")
		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		id, err := st.StartSession("demo")
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		if err := st.UpdateHintsUsed(id, 1); err != nil {
			t.Fatalf("UpdateHintsUsed: %v", err)
		}
		_ = st.Close()

		var out bytes.Buffer
		opts := &rootOptions{stateDB: dbPath, in: strings.NewReader(""), out: &out, errOut: &out}
		opts.stand = resetTestManager(t, dbPath, &out)
		cmd := newResetCommand(opts)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("reset: %v", err)
		}
		if !strings.Contains(out.String(), `Сессия "demo" закрыта как reset.`) {
			t.Fatalf("вывод reset:\n%s", out.String())
		}
		log := readFileString(t, logPath)
		if !strings.Contains(log, " down -v") || !strings.Contains(log, " up -d --wait") {
			t.Fatalf("reset не вызвал docker compose down/up:\n%s", log)
		}

		st, err = store.Open(dbPath)
		if err != nil {
			t.Fatalf("повторный store.Open: %v", err)
		}
		defer func() { _ = st.Close() }()
		active, err := st.GetActiveSession()
		if err != nil || active != nil {
			t.Fatalf("после reset активная сессия осталась: %+v, %v", active, err)
		}
	})

	t.Run("активной сессии нет", func(t *testing.T) {
		withFakeDocker(t, "ok")
		dbPath := filepath.Join(t.TempDir(), "state.db")
		var out bytes.Buffer
		opts := &rootOptions{stateDB: dbPath, in: strings.NewReader(""), out: &out, errOut: &out}
		opts.stand = resetTestManager(t, dbPath, &out)
		cmd := newResetCommand(opts)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("reset: %v", err)
		}
		if !strings.Contains(out.String(), "Активной сессии нет.") {
			t.Fatalf("вывод reset без сессии:\n%s", out.String())
		}
	})

	t.Run("ошибка docker compose", func(t *testing.T) {
		withFakeDocker(t, "compose-fail")
		var out bytes.Buffer
		opts := &rootOptions{stateDB: filepath.Join(t.TempDir(), "state.db"), in: strings.NewReader(""), out: &out, errOut: &out}
		opts.stand = resetTestManager(t, opts.stateDB, &out)
		cmd := newResetCommand(opts)
		cmd.SetOut(&out)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "docker compose down -v") {
			t.Fatalf("reset при падении compose = %v", err)
		}
	})

	t.Run("ошибка открытия state-db после compose", func(t *testing.T) {
		withFakeDocker(t, "ok")
		var out bytes.Buffer
		opts := &rootOptions{stateDB: t.TempDir(), in: strings.NewReader(""), out: &out, errOut: &out}
		opts.stand = resetTestManager(t, opts.stateDB, &out)
		cmd := newResetCommand(opts)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err == nil {
			t.Fatal("reset с каталогом вместо state-db должен падать")
		}
	})
}

func TestExecute_InvalidNode(t *testing.T) {
	oldArgs := os.Args
	oldOut, oldErr := os.Stdout, os.Stderr
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open devnull: %v", err)
	}
	os.Args = []string{"walrus", "--node", "broken", "list"}
	os.Stdout = devNull
	os.Stderr = devNull
	t.Cleanup(func() {
		os.Args = oldArgs
		os.Stdout = oldOut
		os.Stderr = oldErr
		_ = devNull.Close()
	})
	if err := Execute(); err == nil {
		t.Fatal("Execute с некорректным --node должен возвращать ошибку")
	}
}

func TestConnectCommand_RunWithFakeDocker(t *testing.T) {
	t.Run("обычный узел", func(t *testing.T) {
		logPath := withFakeDocker(t, "ok")
		var out, errOut bytes.Buffer
		cmd := newConnectCommand(&rootOptions{in: strings.NewReader(""), out: &out, errOut: &errOut})
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs([]string{"pg1", "--", "echo", "hi"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("connect pg1: %v", err)
		}
		if !strings.Contains(out.String(), "$ docker exec ") ||
			!strings.Contains(out.String(), "walrus-pg1 echo hi") ||
			!strings.Contains(out.String(), "exec-ok") {
			t.Fatalf("вывод connect:\n%s", out.String())
		}
		log := readFileString(t, logPath)
		if !strings.Contains(log, "inspect --format {{.State.Running}} walrus-pg1") ||
			!strings.Contains(log, "walrus-pg1 echo hi") {
			t.Fatalf("вызовы docker:\n%s", log)
		}
	})

	t.Run("etcd выбирает лидера", func(t *testing.T) {
		logPath := withFakeDocker(t, "etcd")
		t.Setenv("FAKE_ETCD_JSON", `[{"Endpoint":"http://dcs3:2379","Status":{"header":{"member_id":3},"leader":3}}]`)
		var out, errOut bytes.Buffer
		cmd := newConnectCommand(&rootOptions{in: strings.NewReader(""), out: &out, errOut: &errOut})
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"etcd"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("connect etcd: %v", err)
		}
		if !strings.Contains(out.String(), "docker exec -it -w /var/lib/dcs walrus-dcs3 bash") {
			t.Fatalf("connect etcd должен открыть dcs3:\n%s", out.String())
		}
		log := readFileString(t, logPath)
		if !strings.Contains(log, "exec walrus-dcs1 etcdctl") {
			t.Fatalf("etcdLeaderContainer не вызывался:\n%s", log)
		}
	})

	t.Run("patroni выбирает лидера", func(t *testing.T) {
		logPath := withFakeDocker(t, "patroni")
		t.Setenv("FAKE_PATRONI_JSON", `[{"Member":"pg2","Role":"Leader"}]`)
		var out, errOut bytes.Buffer
		cmd := newConnectCommand(&rootOptions{in: strings.NewReader(""), out: &out, errOut: &errOut})
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"patroni"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("connect patroni: %v", err)
		}
		if !strings.Contains(out.String(), "docker exec -it walrus-pg2 bash") {
			t.Fatalf("connect patroni должен открыть pg2:\n%s", out.String())
		}
		log := readFileString(t, logPath)
		if !strings.Contains(log, "inspect --format {{.State.Running}} walrus-pg2") {
			t.Fatalf("patroniConnectContainer не выбрал pg2:\n%s", log)
		}
	})

	t.Run("ошибки контейнера и exec", func(t *testing.T) {
		for _, tc := range []struct {
			mode string
			want string
		}{
			{"inspect-fail", "недоступен"},
			{"inspect-stopped", "остановлен"},
			{"exec-fail", "docker exec walrus-pg1"},
		} {
			t.Run(tc.mode, func(t *testing.T) {
				withFakeDocker(t, tc.mode)
				var out, errOut bytes.Buffer
				cmd := newConnectCommand(&rootOptions{in: strings.NewReader(""), out: &out, errOut: &errOut})
				cmd.SetOut(&out)
				cmd.SetArgs([]string{"pg1", "--", "true"})
				err := cmd.Execute()
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("connect (%s) = %v, ожидалось %q", tc.mode, err, tc.want)
				}
			})
		}
	})

	t.Run("docker не найден в PATH", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		oldPath := macDockerDesktopPath
		macDockerDesktopPath = filepath.Join(t.TempDir(), "no-docker")
		t.Cleanup(func() { macDockerDesktopPath = oldPath })
		err := runConnect(context.Background(), "walrus-pg1", nil, []string{"bash"},
			strings.NewReader(""), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "docker не найден") {
			t.Fatalf("runConnect без docker = %v", err)
		}
	})
}

func TestEtcdAndPatroniDiscovery(t *testing.T) {
	dockerPathForTest := func(t *testing.T, mode string, etcdJSON, patroniJSON string) string {
		t.Helper()
		withFakeDocker(t, mode)
		t.Setenv("FAKE_ETCD_JSON", etcdJSON)
		t.Setenv("FAKE_PATRONI_JSON", patroniJSON)
		path, err := exec.LookPath("docker")
		if err != nil {
			t.Fatalf("LookPath docker: %v", err)
		}
		return path
	}

	etcdOK := `[{"Endpoint":"http://dcs3:2379","Status":{"header":{"member_id":3},"leader":3}}]`
	patroniOK := `[{"Member":"pg2","Role":"Leader"}]`
	patroniNoLeader := `[{"Member":"pg1","Role":"Replica"}]`

	t.Run("etcd: первый контейнер с битым JSON, второй находит лидера", func(t *testing.T) {
		path := dockerPathForTest(t, "etcd-fallback", etcdOK, "")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		leader, ok := etcdLeaderContainer(ctx, path)
		if !ok || leader != "walrus-dcs3" {
			t.Fatalf("etcdLeaderContainer = (%q, %v)", leader, ok)
		}
	})

	t.Run("etcd: лидер не определён", func(t *testing.T) {
		path := dockerPathForTest(t, "etcd", `[]`, "")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if leader, ok := etcdLeaderContainer(ctx, path); ok || leader != "" {
			t.Fatalf("etcdLeaderContainer без лидера = (%q, %v)", leader, ok)
		}
	})

	t.Run("patroni: первый контейнер битый, второй даёт лидера", func(t *testing.T) {
		path := dockerPathForTest(t, "patroni-fallback", "", patroniOK)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		leader, ok := patroniConnectContainer(ctx, path)
		if !ok || leader != "walrus-pg2" {
			t.Fatalf("patroniConnectContainer = (%q, %v)", leader, ok)
		}
	})

	t.Run("patroni: лидера нет, возвращается первый ответивший", func(t *testing.T) {
		path := dockerPathForTest(t, "patroni", "", patroniNoLeader)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		target, ok := patroniConnectContainer(ctx, path)
		if ok || target != "walrus-pg1" {
			t.Fatalf("patroniConnectContainer без лидера = (%q, %v)", target, ok)
		}
	})

	t.Run("patroni: никто не ответил", func(t *testing.T) {
		path := dockerPathForTest(t, "patroni-empty", "", "")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if target, ok := patroniConnectContainer(ctx, path); ok || target != "" {
			t.Fatalf("patroniConnectContainer при пустом выводе = (%q, %v)", target, ok)
		}
	})

	t.Run("etcdLeaderFromJSON: битый endpoint", func(t *testing.T) {
		raw := []byte(`[{"Endpoint":"://bad","Status":{"header":{"member_id":1},"leader":1}}]`)
		if leader, ok := etcdLeaderFromJSON(raw); ok || leader != "" {
			t.Fatalf("etcdLeaderFromJSON = (%q, %v)", leader, ok)
		}
	})
}

func TestShellQuoteBranches(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"abc_123-./:", "abc_123-./:"},
		{"hello world", "'hello world'"},
		{`say '$x'`, `"say '\$x'"`},
		{`a'b"c`, `'a'\''b"c'`},
		{"$(echo hi)", "'$(echo hi)'"},
	}
	for _, tc := range cases {
		if got := shellQuote(tc.in); got != tc.want {
			t.Fatalf("shellQuote(%q) = %q, ожидалось %q", tc.in, got, tc.want)
		}
	}
}
