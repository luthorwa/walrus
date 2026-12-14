package docker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdkclient "github.com/docker/docker/client"
	"github.com/jackc/pgx/v5/pgxpool"
)

// testUnitClient поднимает фейковый Docker Engine HTTP-сервер и возвращает
// Client, направленный на него. Так юнит-тесты проверяют реальный путь через
// Docker SDK без запущенного демона и без тега integration.
func testUnitClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = stripAPIVersion(r.URL.Path)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	cli, err := sdkclient.NewClientWithOpts(
		sdkclient.WithHost("tcp://"+srv.Listener.Addr().String()),
		sdkclient.WithVersion("1.45"),
	)
	if err != nil {
		t.Fatalf("NewClientWithOpts: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return &Client{cli: cli, pools: make(map[string]*pgxpool.Pool)}
}

func stripAPIVersion(path string) string {
	trimmed := strings.TrimPrefix(path, "/")
	if !strings.HasPrefix(trimmed, "v") {
		return path
	}
	if _, rest, ok := strings.Cut(trimmed, "/"); ok {
		return "/" + rest
	}
	return path
}

func stdcopyFrame(stream byte, payload string) []byte {
	frame := make([]byte, 8+len(payload))
	frame[0] = stream
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(payload)))
	copy(frame[8:], payload)
	return frame
}

// hijackAndWrite отвечает 101 Switching Protocols и отдаёт docker-поток кадров
// в сырой сокет — именно этого ждёт ContainerExecAttach.
func hijackAndWrite(w http.ResponseWriter, r *http.Request, frames []byte, hold time.Duration) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		panic("ResponseWriter не поддерживает Hijack")
	}
	// Дочитываем тело POST /exec/{id}/start: иначе Close с непрочитанным
	// запросом может отправить RST и оборвать уже записанные кадры.
	_, _ = io.Copy(io.Discard, r.Body)
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: tcp\r\n" +
		"Content-Type: application/vnd.docker.multiplexed-stream\r\n\r\n")
	_, _ = rw.Write(frames)
	_ = rw.Flush()
	if hold > 0 {
		time.Sleep(hold)
	}
}

func writeStdJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStdErr(w http.ResponseWriter, status int, msg string) {
	writeStdJSON(w, status, map[string]string{"message": msg})
}

func TestNewClientAndPing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := stripAPIVersion(r.URL.Path)
		if path == "/_ping" {
			w.Header().Set("API-Version", "1.45")
			_, _ = w.Write([]byte("OK"))
			return
		}
		writeStdErr(w, http.StatusNotFound, "not found")
	}))
	defer srv.Close()

	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")

	c, err := NewClient()
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = c.Close() }()

	if err := c.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	srv.Close()
	err = c.Ping(context.Background())
	if !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("Ping после закрытия сервера = %v, ожидался ErrDockerUnavailable", err)
	}
}

func TestExec_SuccessAndSeparateStreams(t *testing.T) {
	var (
		mu       sync.Mutex
		gotCmd   []string
		gotStart bool
	)
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid-demo"})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/demo/exec":
			var body struct {
				Cmd []string `json:"Cmd"`
				Tty bool     `json:"Tty"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("разбор ExecCreate: %v", err)
			}
			if body.Tty {
				t.Error("ExecCreate должен требовать Tty=false для демультиплексирования")
			}
			gotCmd = body.Cmd
			writeStdJSON(w, http.StatusCreated, map[string]string{"Id": "exec1"})
		case r.Method == http.MethodPost && r.URL.Path == "/exec/exec1/start":
			gotStart = true
			frames := append(stdcopyFrame(1, "hello out\n"), stdcopyFrame(2, "hello err\n")...)
			hijackAndWrite(w, r, frames, 0)
		case r.Method == http.MethodGet && r.URL.Path == "/exec/exec1/json":
			writeStdJSON(w, http.StatusOK, map[string]any{"ID": "exec1", "ExitCode": 7})
		default:
			writeStdErr(w, http.StatusNotFound, "unexpected: "+r.Method+" "+r.URL.Path)
		}
	})

	stdout, stderr, code, err := c.Exec(context.Background(), "demo", []string{"sh", "-c", "echo hi"})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 7 || stdout != "hello out\n" || stderr != "hello err\n" {
		t.Fatalf("Exec = (%q, %q, %d), ожидалось (out, err, 7)", stdout, stderr, code)
	}
	if !gotStart || strings.Join(gotCmd, " ") != "sh -c echo hi" {
		t.Fatalf("параметры exec не дошли: cmd=%v start=%v", gotCmd, gotStart)
	}
}

func TestExec_InvalidArguments(t *testing.T) {
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("сервер не должен вызываться: %s %s", r.Method, r.URL.Path)
		writeStdErr(w, http.StatusInternalServerError, "unexpected")
	})
	ctx := context.Background()

	for _, tc := range []struct {
		name      string
		container string
		cmd       []string
	}{
		{"пустое имя", "", []string{"true"}},
		{"имя из пробелов", "   ", []string{"true"}},
		{"пустая команда", "demo", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, code, err := c.Exec(ctx, tc.container, tc.cmd)
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err = %v, ожидался ErrInvalidArgument", err)
			}
			if code != exitCodeUnknown {
				t.Fatalf("exitCode = %d, ожидался %d", code, exitCodeUnknown)
			}
		})
	}
}

func TestExec_ContainerAndExecErrors(t *testing.T) {
	tests := []struct {
		name     string
		handler  func(w http.ResponseWriter, r *http.Request)
		wantErr  error
		wantText string
	}{
		{
			name: "контейнер не найден",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/json") {
					writeStdErr(w, http.StatusNotFound, "no such container")
					return
				}
				writeStdErr(w, http.StatusInternalServerError, "unexpected")
			},
			wantErr: ErrContainerNotFound,
		},
		{
			name: "ошибка inspect контейнера",
			handler: func(w http.ResponseWriter, r *http.Request) {
				writeStdErr(w, http.StatusInternalServerError, "daemon broke")
			},
			wantErr:  ErrExecFailed,
			wantText: "инспекция контейнера",
		},
		{
			name: "exec create conflict: контейнер не запущен",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/json") {
					writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
					return
				}
				writeStdErr(w, http.StatusConflict, "container stopped")
			},
			wantErr:  ErrExecFailed,
			wantText: "не запущен",
		},
		{
			name: "exec create error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/json") {
					writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
					return
				}
				writeStdErr(w, http.StatusInternalServerError, "boom")
			},
			wantErr:  ErrExecFailed,
			wantText: "создание exec",
		},
		{
			name: "exec attach error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/json"):
					writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
				case strings.HasSuffix(r.URL.Path, "/exec"):
					writeStdJSON(w, http.StatusCreated, map[string]string{"Id": "exec1"})
				default:
					writeStdErr(w, http.StatusInternalServerError, "attach failed")
				}
			},
			wantErr:  ErrExecFailed,
			wantText: "подключение к exec",
		},
		{
			name: "exec inspect error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/containers/demo/json":
					writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
				case r.URL.Path == "/containers/demo/exec":
					writeStdJSON(w, http.StatusCreated, map[string]string{"Id": "exec1"})
				case r.URL.Path == "/exec/exec1/start":
					hijackAndWrite(w, r, stdcopyFrame(1, "ok\n"), 0)
				default:
					writeStdErr(w, http.StatusInternalServerError, "inspect failed")
				}
			},
			wantErr:  ErrExecFailed,
			wantText: "получение кода выхода",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := testUnitClient(t, tc.handler)
			_, _, code, err := c.Exec(context.Background(), "demo", []string{"true"})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, ожидался %v", err, tc.wantErr)
			}
			if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("в ошибке нет %q: %v", tc.wantText, err)
			}
			if code != exitCodeUnknown {
				t.Fatalf("exitCode = %d, ожидался %d", code, exitCodeUnknown)
			}
		})
	}
}

func TestExec_ContextCanceledDuringAttach(t *testing.T) {
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
		case "/containers/demo/exec":
			writeStdJSON(w, http.StatusCreated, map[string]string{"Id": "exec1"})
		default:
			// Держим соединение открытым: без отмены контекста чтение зависло бы.
			hijackAndWrite(w, r, nil, 500*time.Millisecond)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, _, code, err := c.Exec(ctx, "demo", []string{"sleep", "10"})
	if !errors.Is(err, ErrExecFailed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, ожидался ErrExecFailed с context.DeadlineExceeded", err)
	}
	if code != exitCodeUnknown {
		t.Fatalf("exitCode = %d, ожидался %d", code, exitCodeUnknown)
	}
}

func TestExec_StreamReadError(t *testing.T) {
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
		case "/containers/demo/exec":
			writeStdJSON(w, http.StatusCreated, map[string]string{"Id": "exec1"})
		default:
			// Заголовок обещает 100 байт, а соединение закрывается сразу:
			// stdcopy получает неожиданный EOF и возвращает ошибку.
			bad := make([]byte, 8)
			bad[0] = 1
			binary.BigEndian.PutUint32(bad[4:8], 100)
			hijackAndWrite(w, r, bad, 0)
		}
	})
	_, _, _, err := c.Exec(context.Background(), "demo", []string{"true"})
	if !errors.Is(err, ErrExecFailed) {
		t.Fatalf("err = %v, ожидался ErrExecFailed", err)
	}
}

func TestNetworkDisconnectAndConnect(t *testing.T) {
	var (
		mu        sync.Mutex
		connected = true
		calls     []string
	)
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/networks/net1":
			containers := map[string]any{}
			if connected {
				containers["cid"] = map[string]any{}
			}
			writeStdJSON(w, http.StatusOK, map[string]any{
				"Id":         "net1",
				"Containers": containers,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
		case r.Method == http.MethodPost && r.URL.Path == "/networks/net1/disconnect":
			calls = append(calls, "disconnect")
			connected = false
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/networks/net1/connect":
			calls = append(calls, "connect")
			connected = true
			w.WriteHeader(http.StatusNoContent)
		default:
			writeStdErr(w, http.StatusNotFound, "unexpected: "+r.Method+" "+r.URL.Path)
		}
	})
	ctx := context.Background()

	if err := c.NetworkDisconnect(ctx, "net1", "demo", false); err != nil {
		t.Fatalf("NetworkDisconnect: %v", err)
	}
	// Повторный вызов при уже отключённом контейнере: идемпотентный no-op.
	if err := c.NetworkDisconnect(ctx, "net1", "demo", false); err != nil {
		t.Fatalf("повторный NetworkDisconnect: %v", err)
	}
	mu.Lock()
	if len(calls) != 1 || calls[0] != "disconnect" {
		t.Fatalf("disconnect должен вызываться один раз, calls=%v", calls)
	}
	mu.Unlock()

	// NetworkConnect на отключённом контейнере реально подключает.
	if err := c.NetworkConnect(ctx, "net1", "demo"); err != nil {
		t.Fatalf("NetworkConnect: %v", err)
	}
	// Повторный connect при уже подключённом — no-op.
	if err := c.NetworkConnect(ctx, "net1", "demo"); err != nil {
		t.Fatalf("повторный NetworkConnect: %v", err)
	}
	mu.Lock()
	if len(calls) != 2 || calls[1] != "connect" {
		t.Fatalf("connect должен вызываться один раз, calls=%v", calls)
	}
	mu.Unlock()

	// force=true на уже отключённом контейнере: ошибка API проглатывается.
	mu.Lock()
	connected = false
	mu.Unlock()
	if err := c.NetworkDisconnect(ctx, "net1", "demo", true); err != nil {
		t.Fatalf("force-отключение отключённого контейнера должно быть no-op: %v", err)
	}
}

func TestNetworkOperationErrors(t *testing.T) {
	t.Run("неверные аргументы", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/networks/net1" {
				writeStdJSON(w, http.StatusOK, map[string]any{"Id": "net1", "Containers": map[string]any{}})
				return
			}
			t.Errorf("неожиданный запрос: %s %s", r.Method, r.URL.Path)
			writeStdErr(w, http.StatusInternalServerError, "unexpected")
		})
		if err := c.NetworkDisconnect(context.Background(), "", "demo", false); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("пустая сеть: %v", err)
		}
		if err := c.NetworkConnect(context.Background(), "net1", ""); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("пустой контейнер: %v", err)
		}
	})

	t.Run("сеть не найдена", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeStdErr(w, http.StatusNotFound, "no such network")
		})
		err := c.NetworkDisconnect(context.Background(), "missing", "demo", false)
		if !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("err = %v, ожидался ErrNetworkNotFound", err)
		}
	})

	t.Run("ошибка inspect сети", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeStdErr(w, http.StatusInternalServerError, "boom")
		})
		err := c.NetworkConnect(context.Background(), "net1", "demo")
		if !errors.Is(err, ErrNetworkOperation) {
			t.Fatalf("err = %v, ожидался ErrNetworkOperation", err)
		}
	})

	t.Run("контейнер не найден при network disconnect", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/networks/") {
				writeStdJSON(w, http.StatusOK, map[string]any{"Id": "net1", "Containers": map[string]any{}})
				return
			}
			writeStdErr(w, http.StatusNotFound, "no such container")
		})
		err := c.NetworkDisconnect(context.Background(), "net1", "missing", false)
		if !errors.Is(err, ErrContainerNotFound) {
			t.Fatalf("err = %v, ожидался ErrContainerNotFound", err)
		}
	})

	t.Run("isConnected: сеть пропала между inspect", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/containers/demo/json" {
				writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
				return
			}
			writeStdErr(w, http.StatusNotFound, "gone")
		})
		err := c.NetworkConnect(context.Background(), "net1", "demo")
		if !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("err = %v, ожидался ErrNetworkNotFound", err)
		}
	})

	t.Run("ошибка NetworkDisconnect API", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/containers/demo/json":
				writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
			case r.Method == http.MethodGet:
				writeStdJSON(w, http.StatusOK, map[string]any{
					"Id":         "net1",
					"Containers": map[string]any{"cid": map[string]any{}},
				})
			default:
				writeStdErr(w, http.StatusInternalServerError, "disconnect boom")
			}
		})
		err := c.NetworkDisconnect(context.Background(), "net1", "demo", false)
		if !errors.Is(err, ErrNetworkOperation) {
			t.Fatalf("err = %v, ожидался ErrNetworkOperation", err)
		}
	})

	t.Run("ошибка NetworkConnect API", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/containers/demo/json":
				writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
			case r.Method == http.MethodGet:
				writeStdJSON(w, http.StatusOK, map[string]any{
					"Id":         "net1",
					"Containers": map[string]any{},
				})
			default:
				writeStdErr(w, http.StatusInternalServerError, "connect boom")
			}
		})
		err := c.NetworkConnect(context.Background(), "net1", "demo")
		if !errors.Is(err, ErrNetworkOperation) {
			t.Fatalf("err = %v, ожидался ErrNetworkOperation", err)
		}
	})

	t.Run("isConnected: ошибка inspect сети", func(t *testing.T) {
		c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/containers/demo/json":
				writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/networks/"):
				writeStdErr(w, http.StatusInternalServerError, "inspect boom")
			default:
				writeStdJSON(w, http.StatusBadRequest, map[string]string{})
			}
		})
		err := c.NetworkDisconnect(context.Background(), "net1", "demo", false)
		if !errors.Is(err, ErrNetworkOperation) {
			t.Fatalf("err = %v, ожидался ErrNetworkOperation", err)
		}
	})
}

func TestPool_CachesAndRejectsClosed(t *testing.T) {
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("сервер не должен вызываться: %s %s", r.Method, r.URL.Path)
	})
	dsn := "postgres://user:supersecret@127.0.0.1:5432/postgres?sslmode=disable"
	ctx := context.Background()

	if _, err := c.pool(ctx, "   "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("пустой DSN: %v", err)
	}

	p1, err := c.pool(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	p2, err := c.pool(ctx, dsn)
	if err != nil {
		t.Fatalf("повторный pool: %v", err)
	}
	if p1 != p2 {
		t.Fatal("пул должен кешироваться по DSN")
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := c.pool(ctx, dsn); !errors.Is(err, ErrClosed) {
		t.Fatalf("pool после Close: %v, ожидался ErrClosed", err)
	}

	// Повторный Close безопасен хотя пулы уже закрыты.
	if err := c.Close(); err != nil {
		t.Fatalf("повторный Close: %v", err)
	}
}

func TestQueryValueAndRow_ValidationAndErrors(t *testing.T) {
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("сервер не должен вызываться: %s %s", r.Method, r.URL.Path)
	})
	ctx := context.Background()

	if _, err := c.QueryValue(ctx, "", "SELECT 1"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("QueryValue пустой DSN: %v", err)
	}
	if _, err := c.QueryRow(ctx, "  ", "SELECT 1"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("QueryRow пустой DSN: %v", err)
	}

	// Невалидный DSN должен возвращать ErrQueryFailed и не светить пароль.
	badDSN := "postgres://user:verysecret@127.0.0.1:notaport/postgres"
	if _, err := c.QueryValue(ctx, badDSN, "SELECT 1"); !errors.Is(err, ErrQueryFailed) {
		t.Fatalf("QueryValue невалидный DSN: %v, ожидался ErrQueryFailed", err)
	} else if strings.Contains(err.Error(), "verysecret") {
		t.Fatalf("пароль попал в ошибку: %v", err)
	}
	if _, err := c.QueryRow(ctx, badDSN, "SELECT 1"); !errors.Is(err, ErrQueryFailed) {
		t.Fatalf("QueryRow невалидный DSN: %v, ожидался ErrQueryFailed", err)
	} else if strings.Contains(err.Error(), "verysecret") {
		t.Fatalf("пароль попал в ошибку: %v", err)
	}

	// Закрытый клиент отказывает раньше попытки подключения.
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	dsn := "postgres://user:verysecret@127.0.0.1:5432/postgres"
	if _, err := c.QueryValue(ctx, dsn, "SELECT 1"); !errors.Is(err, ErrClosed) {
		t.Fatalf("QueryValue после Close: %v", err)
	} else if strings.Contains(err.Error(), "verysecret") {
		t.Fatalf("пароль попал в ошибку: %v", err)
	}
	if _, err := c.QueryRow(ctx, dsn, "SELECT 1"); !errors.Is(err, ErrClosed) {
		t.Fatalf("QueryRow после Close: %v", err)
	}

	// Ошибка соединения (порт заведомо закрыт) оборачивается в ErrQueryFailed.
	c2 := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {})
	deadDSN := "postgres://user:verysecret@127.0.0.1:1/postgres?sslmode=disable&connect_timeout=1"
	qctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c2.QueryValue(qctx, deadDSN, "SELECT 1"); !errors.Is(err, ErrQueryFailed) {
		t.Fatalf("QueryValue недоступный сервер: %v", err)
	} else if strings.Contains(err.Error(), "verysecret") {
		t.Fatalf("пароль попал в ошибку: %v", err)
	}
	if _, err := c2.QueryRow(qctx, deadDSN, "SELECT 1"); !errors.Is(err, ErrQueryFailed) {
		t.Fatalf("QueryRow недоступный сервер: %v", err)
	}
}
