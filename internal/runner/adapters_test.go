package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/scenario"
)

func TestAsBool(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{true, true},
		{false, false},
		{"true", true},
		{"TRUE", true},
		{"t", true},
		{"1", true},
		{"false", false},
		{"f", false},
		{"0", false},
		{"yes", false},
		{1, false},
		{0, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := asBool(c.in); got != c.want {
			t.Fatalf("asBool(%v) = %v, ожидалось %v", c.in, got, c.want)
		}
	}
}

type fakeDockerClient struct {
	execFn  func(ctx context.Context, container string, cmd []string) (string, string, int, error)
	queryFn func(ctx context.Context, dsn, query string, args ...any) (any, error)
}

func (f *fakeDockerClient) Exec(ctx context.Context, container string, cmd []string) (string, string, int, error) {
	if f.execFn != nil {
		return f.execFn(ctx, container, cmd)
	}
	return "", "", 0, nil
}

func (f *fakeDockerClient) QueryValue(ctx context.Context, dsn, query string, args ...any) (any, error) {
	if f.queryFn != nil {
		return f.queryFn(ctx, dsn, query, args...)
	}
	return nil, nil
}

type captureLogger struct {
	lines []string
}

func (l *captureLogger) Debugf(format string, args ...any) {
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func newAdapterForTest(client dockerClient, log *captureLogger) *dockerAdapter {
	nodes := map[string]int{"walrus-pg1": 5432, "walrus-pg2": 5433, "walrus-pg3": 5434}
	var logger interface {
		Debugf(format string, args ...any)
	}
	if log != nil {
		logger = log
	}
	return newDockerAdapterWithClient(client, nodes, "127.0.0.1", logger)
}

func TestDockerAdapter_RunStepShell(t *testing.T) {
	var gotContainer string
	var gotCmd []string
	client := &fakeDockerClient{execFn: func(_ context.Context, container string, cmd []string) (string, string, int, error) {
		gotContainer = container
		gotCmd = cmd
		return "out", "err", 0, nil
	}}
	a := newAdapterForTest(client, nil)

	if err := a.RunStep(context.Background(), scenario.Step{
		Type: "shell", Target: "walrus-pg1", Cmd: "echo hi",
	}); err != nil {
		t.Fatalf("RunStep shell: %v", err)
	}
	if gotContainer != "walrus-pg1" || strings.Join(gotCmd, " ") != "sh -c echo hi" {
		t.Fatalf("shell вызван с container=%q cmd=%v", gotContainer, gotCmd)
	}
}

func TestDockerAdapter_RunStepShellErrors(t *testing.T) {
	t.Run("ненулевой код выхода", func(t *testing.T) {
		client := &fakeDockerClient{execFn: func(context.Context, string, []string) (string, string, int, error) {
			return "", "  boom\n", 2, nil
		}}
		err := newAdapterForTest(client, nil).RunStep(context.Background(), scenario.Step{
			Type: "shell", Target: "walrus-pg1", Cmd: "false",
		})
		if err == nil || !strings.Contains(err.Error(), "кодом 2") || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v, ожидалась ошибка с кодом 2 и stderr", err)
		}
	})

	t.Run("транспортная ошибка", func(t *testing.T) {
		client := &fakeDockerClient{execFn: func(context.Context, string, []string) (string, string, int, error) {
			return "", "", -1, errors.New("daemon down")
		}}
		err := newAdapterForTest(client, nil).RunStep(context.Background(), scenario.Step{
			Type: "shell", Target: "walrus-pg1", Cmd: "true",
		})
		if err == nil || !strings.Contains(err.Error(), "daemon down") {
			t.Fatalf("err = %v, ожидалась обёрнутая ошибка Exec", err)
		}
	})
}

func TestDockerAdapter_RunStepSQL(t *testing.T) {
	var gotDSN, gotQuery string
	client := &fakeDockerClient{queryFn: func(_ context.Context, dsn, query string, _ ...any) (any, error) {
		gotDSN = dsn
		gotQuery = query
		return nil, docker.ErrNoRows
	}}
	err := newAdapterForTest(client, nil).RunStep(context.Background(), scenario.Step{
		Type: "sql", Target: "walrus-pg1", Query: "SELECT pg_drop_replication_slot('x')",
	})
	if err != nil {
		t.Fatalf("ErrNoRows для SQL-шага не ошибка, получено: %v", err)
	}
	if !strings.Contains(gotDSN, "127.0.0.1:5432") || gotQuery == "" {
		t.Fatalf("SQL выполнен не с теми параметрами: dsn=%q query=%q", gotDSN, gotQuery)
	}

	t.Run("ошибка запроса", func(t *testing.T) {
		client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
			return nil, errors.New("query failed")
		}}
		err := newAdapterForTest(client, nil).RunStep(context.Background(), scenario.Step{
			Type: "sql", Target: "walrus-pg1", Query: "ALTER SYSTEM SET x = 1",
		})
		if err == nil || !strings.Contains(err.Error(), "query failed") {
			t.Fatalf("err = %v, ожидалась ошибка SQL", err)
		}
	})

	t.Run("неизвестный target", func(t *testing.T) {
		err := newAdapterForTest(&fakeDockerClient{}, nil).RunStep(context.Background(), scenario.Step{
			Type: "sql", Target: "no-such-node", Query: "SELECT 1",
		})
		if !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("err = %v, ожидался ErrNodeNotFound", err)
		}
	})
}

func TestDockerAdapter_RunStepUnknownType(t *testing.T) {
	err := newAdapterForTest(&fakeDockerClient{}, nil).RunStep(context.Background(), scenario.Step{
		Type: "magic", Target: "walrus-pg1",
	})
	if !errors.Is(err, ErrInvalidScenario) {
		t.Fatalf("err = %v, ожидался ErrInvalidScenario", err)
	}
}

func TestDockerAdapter_CheckSQLAndShell(t *testing.T) {
	t.Run("sql значение приводится к строке", func(t *testing.T) {
		client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
			return true, nil
		}}
		got, err := newAdapterForTest(client, nil).Check(context.Background(), scenario.Detect{
			Type: "sql", Target: "walrus-pg2", Query: "SELECT pg_is_in_recovery()",
		})
		if err != nil || got != "true" {
			t.Fatalf("Check = (%q, %v), ожидалось (true, nil)", got, err)
		}
	})

	t.Run("sql ошибка включая ErrNoRows", func(t *testing.T) {
		client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
			return nil, docker.ErrNoRows
		}}
		_, err := newAdapterForTest(client, nil).Check(context.Background(), scenario.Detect{
			Type: "sql", Target: "walrus-pg1", Query: "SELECT 1 WHERE false",
		})
		if err == nil || !errors.Is(err, docker.ErrNoRows) {
			t.Fatalf("err = %v, ожидался ErrNoRows", err)
		}
	})

	t.Run("sql неизвестный target", func(t *testing.T) {
		_, err := newAdapterForTest(&fakeDockerClient{}, nil).Check(context.Background(), scenario.Detect{
			Type: "sql", Target: "missing", Query: "SELECT 1",
		})
		if !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("err = %v, ожидался ErrNodeNotFound", err)
		}
	})

	t.Run("shell обрезает пробелы", func(t *testing.T) {
		client := &fakeDockerClient{execFn: func(context.Context, string, []string) (string, string, int, error) {
			return "  true \n", "", 0, nil
		}}
		got, err := newAdapterForTest(client, nil).Check(context.Background(), scenario.Detect{
			Type: "shell", Target: "walrus-pg1", Cmd: "echo true",
		})
		if err != nil || got != "true" {
			t.Fatalf("Check = (%q, %v), ожидалось (true, nil)", got, err)
		}
	})

	t.Run("shell ненулевой код", func(t *testing.T) {
		client := &fakeDockerClient{execFn: func(context.Context, string, []string) (string, string, int, error) {
			return "", "pgrep: no match", 1, nil
		}}
		_, err := newAdapterForTest(client, nil).Check(context.Background(), scenario.Detect{
			Type: "shell", Target: "walrus-pg1", Cmd: "pgrep walreceiver",
		})
		if err == nil || !strings.Contains(err.Error(), "кодом 1") || !strings.Contains(err.Error(), "no match") {
			t.Fatalf("err = %v, ожидалась ошибка детектора shell", err)
		}
	})

	t.Run("shell транспортная ошибка", func(t *testing.T) {
		client := &fakeDockerClient{execFn: func(context.Context, string, []string) (string, string, int, error) {
			return "", "", -1, errors.New("exec broken")
		}}
		_, err := newAdapterForTest(client, nil).Check(context.Background(), scenario.Detect{
			Type: "shell", Target: "walrus-pg1", Cmd: "true",
		})
		if err == nil || !strings.Contains(err.Error(), "exec broken") {
			t.Fatalf("err = %v, ожидалась ошибка Exec", err)
		}
	})

	t.Run("неизвестный тип детектора", func(t *testing.T) {
		_, err := newAdapterForTest(&fakeDockerClient{}, nil).Check(context.Background(), scenario.Detect{
			Type: "magic", Target: "walrus-pg1",
		})
		if !errors.Is(err, ErrInvalidScenario) {
			t.Fatalf("err = %v, ожидался ErrInvalidScenario", err)
		}
	})
}

func TestDockerAdapter_ResolveSpecialTargets(t *testing.T) {
	client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
		t.Error("QueryValue не должен вызываться для pgbouncer/явного контейнера")
		return nil, nil
	}}
	a := newAdapterForTest(client, nil)
	ctx := context.Background()

	if got, err := a.Resolve(ctx, "pgbouncer"); err != nil || got != pgbouncerContainerName {
		t.Fatalf("Resolve(pgbouncer) = (%q, %v)", got, err)
	}
	if got, err := a.Resolve(ctx, "walrus-pg1"); err != nil || got != "walrus-pg1" {
		t.Fatalf("Resolve(явный) = (%q, %v)", got, err)
	}
	if _, err := a.Resolve(ctx, "walrus-unknown"); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("Resolve(неизвестный) = %v, ожидался ErrNodeNotFound", err)
	}
	// Административный узел из auxNodes тоже допустим как явный target.
	if got, err := a.Resolve(ctx, "walrus-haproxy"); err != nil || got != "walrus-haproxy" {
		t.Fatalf("Resolve(walrus-haproxy) = (%q, %v)", got, err)
	}
}

func TestDockerAdapter_ResolveRoles(t *testing.T) {
	t.Run("primary и replica найдены, недоступный узел пропущен", func(t *testing.T) {
		log := &captureLogger{}
		client := &fakeDockerClient{queryFn: func(_ context.Context, dsn, _ string, _ ...any) (any, error) {
			switch {
			case strings.Contains(dsn, ":5432"):
				return false, nil // walrus-pg1 - лидер
			case strings.Contains(dsn, ":5433"):
				return nil, errors.New("connection refused")
			default:
				return true, nil // walrus-pg3 - реплика
			}
		}}
		a := newAdapterForTest(client, log)
		ctx := context.Background()

		primary, err := a.Resolve(ctx, "primary")
		if err != nil || primary != "walrus-pg1" {
			t.Fatalf("primary = (%q, %v)", primary, err)
		}
		replica, err := a.Resolve(ctx, "replica")
		if err != nil || replica != "walrus-pg3" {
			t.Fatalf("replica = (%q, %v)", replica, err)
		}
		if len(log.lines) == 0 || !strings.Contains(strings.Join(log.lines, "\n"), "недоступен") {
			t.Fatalf("недоступный узел не залогирован: %v", log.lines)
		}
	})

	t.Run("нет primary", func(t *testing.T) {
		client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
			return true, nil // все узлы в recovery
		}}
		_, err := newAdapterForTest(client, nil).Resolve(context.Background(), "primary")
		if !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("err = %v, ожидался ErrNodeNotFound", err)
		}
	})

	t.Run("нет replica", func(t *testing.T) {
		client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
			return false, nil // все узлы primary
		}}
		_, err := newAdapterForTest(client, nil).Resolve(context.Background(), "replica")
		if !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("err = %v, ожидался ErrNodeNotFound", err)
		}
	})

	t.Run("все узлы недоступны", func(t *testing.T) {
		client := &fakeDockerClient{queryFn: func(context.Context, string, string, ...any) (any, error) {
			return nil, errors.New("offline")
		}}
		for _, target := range []string{"primary", "replica"} {
			if _, err := newAdapterForTest(client, nil).Resolve(context.Background(), target); !errors.Is(err, ErrNodeNotFound) {
				t.Fatalf("Resolve(%s) = %v, ожидался ErrNodeNotFound", target, err)
			}
		}
	})
}
