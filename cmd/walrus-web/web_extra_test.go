package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/store"
)

func TestStaticNoCacheAndSetBaseContext(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/catalog.html")
	if err != nil {
		t.Fatalf("GET static: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control для статики = %q, ожидался no-cache", cc)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv.setBaseContext(ctx)
	if srv.runs.ctx != ctx {
		t.Fatal("setBaseContext не сохранил контекст в runManager")
	}
}

func TestWaitForRuns(t *testing.T) {
	m := newRunManager(context.Background(), runner.Options{}, newHub())
	start := time.Now()
	waitForRuns(m, time.Second)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("waitForRuns без прогонов ждал слишком долго: %v", elapsed)
	}

	m.wg.Add(1)
	start = time.Now()
	waitForRuns(m, 20*time.Millisecond)
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Fatalf("waitForRuns должен ждать таймаут для незавершённого прогона: %v", elapsed)
	}
	m.wg.Done()
}

func TestRunEarlyErrors(t *testing.T) {
	t.Run("state db является каталогом", func(t *testing.T) {
		cfg := config{StateDB: t.TempDir()}
		if err := run(cfg); err == nil {
			t.Fatal("run с каталогом вместо БД должен падать")
		}
	})

	t.Run("некорректный адрес сервера", func(t *testing.T) {
		cfg := config{
			Addr:         "127.0.0.1:-1",
			ScenariosDir: t.TempDir(),
			StateDB:      t.TempDir() + "/state.db",
			StaticDir:    t.TempDir(),
		}
		if err := run(cfg); err == nil {
			t.Fatal("run с некорректным адресом должен возвращать ошибку ListenAndServe")
		}
	})
}

func TestTermSessionBroadcastAndDetachBranches(t *testing.T) {
	m := newTermManager(config{Shell: "/bin/sh", ScenariosDir: t.TempDir()})
	sess, err := m.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Пустой broadcast — no-op.
	sess.broadcast(nil)

	// История ограничивается termMaxHistory.
	sess.mu.Lock()
	sess.history = make([]byte, termMaxHistory+100)
	sess.mu.Unlock()
	sess.broadcast([]byte("tail"))
	sess.mu.Lock()
	histLen := len(sess.history)
	tail := string(sess.history[len(sess.history)-4:])
	sess.mu.Unlock()
	if histLen != termMaxHistory || tail != "tail" {
		t.Fatalf("история после broadcast: len=%d tail=%q", histLen, tail)
	}

	// detach без клиентов планирует reap-таймер; Close его останавливает.
	sess.detach(testClient())
	sess.Close()
	sess.broadcast([]byte("after-close"))
	if !sess.closed {
		t.Fatal("сессия должна быть закрыта")
	}
}

func TestHealthAPIDockerUnavailable(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	client, err := docker.NewClient()
	if err != nil {
		t.Fatalf("docker.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	st, err := store.Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := newServer(config{ScenariosDir: t.TempDir(), StaticDir: t.TempDir()}, st, client)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var health runner.Health
	status := getJSON(t, ts.URL+"/api/cluster/health", &health)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, ожидался 503", status)
	}
	if health.Healthy || health.Nodes == nil || !strings.Contains(health.Error, "Docker недоступен") {
		t.Fatalf("health = %+v", health)
	}
}

const webHealthEtcdJSON = `[
  {"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":2}},
  {"Endpoint":"http://dcs2:2379","Status":{"header":{"member_id":2},"leader":2}},
  {"Endpoint":"http://dcs3:2379","Status":{"header":{"member_id":3},"leader":2}}
]`

const webHealthMembersJSON = `[
  {"Member":"pg1","Host":"pg1","Role":"Leader","State":"running"},
  {"Member":"pg2","Host":"pg2","Role":"Replica","State":"streaming"},
  {"Member":"pg3","Host":"pg3","Role":"Replica","State":"streaming"}
]`

func TestHealthAPIWithFakeDocker(t *testing.T) {
	var (
		mu   sync.Mutex
		outs = map[string]string{}
		seq  int
	)
	stripVersion := func(path string) string {
		trimmed := strings.TrimPrefix(path, "/")
		if strings.HasPrefix(trimmed, "v") {
			if _, rest, ok := strings.Cut(trimmed, "/"); ok {
				return "/" + rest
			}
		}
		return path
	}
	frames := func(payload string) []byte {
		buf := make([]byte, 8+len(payload))
		buf[0] = 1
		binary.BigEndian.PutUint32(buf[4:8], uint32(len(payload)))
		copy(buf[8:], payload)
		return buf
	}
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}

	dockerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := stripVersion(r.URL.Path)
		switch {
		case path == "/_ping":
			w.Header().Set("API-Version", "1.45")
			_, _ = w.Write([]byte("OK"))
		case strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/json"):
			container := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/json")
			writeJSON(w, http.StatusOK, map[string]string{"Id": "id-" + container})
		case strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/exec"):
			container := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/exec")
			_, _ = io.Copy(io.Discard, r.Body)
			mu.Lock()
			seq++
			id := "exec-" + container
			if strings.Contains(container, "dcs") {
				outs[id] = webHealthEtcdJSON
			} else {
				outs[id] = webHealthMembersJSON
			}
			mu.Unlock()
			writeJSON(w, http.StatusCreated, map[string]string{"Id": id})
		case strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/start"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/start")
			_, _ = io.Copy(io.Discard, r.Body)
			mu.Lock()
			payload := outs[id]
			mu.Unlock()
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("ResponseWriter не поддерживает Hijack")
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
				"Connection: Upgrade\r\n" +
				"Upgrade: tcp\r\n" +
				"Content-Type: application/vnd.docker.multiplexed-stream\r\n\r\n")
			_, _ = rw.Write(frames(payload))
			_ = rw.Flush()
			_ = conn.Close()
		case strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/json"):
			writeJSON(w, http.StatusOK, map[string]any{"ExitCode": 0})
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found: " + r.Method + " " + path})
		}
	}))
	defer dockerSrv.Close()

	t.Setenv("DOCKER_HOST", "tcp://"+dockerSrv.Listener.Addr().String())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	client, err := docker.NewClient()
	if err != nil {
		t.Fatalf("docker.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	st, err := store.Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := newServer(config{ScenariosDir: t.TempDir(), StaticDir: t.TempDir()}, st, client)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var health runner.Health
	status := getJSON(t, ts.URL+"/api/cluster/health", &health)
	if status != http.StatusOK {
		t.Fatalf("status = %d, ожидался 200", status)
	}
	if !health.Healthy || len(health.Nodes) != 3 {
		t.Fatalf("health = %+v", health)
	}
	if health.Etcd.Healthy != 3 || health.Etcd.Leader != "http://dcs2:2379" {
		t.Fatalf("etcd = %+v", health.Etcd)
	}
}
