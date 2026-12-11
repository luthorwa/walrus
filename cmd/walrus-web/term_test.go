package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/luthorwa/walrus/internal/runner"
)

func termOutput(t *testing.T, data string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatalf("base64 вывода: %v", err)
	}
	return string(raw)
}

func readTermMessage(t *testing.T, c *wsClient) termMessage {
	t.Helper()
	select {
	case raw := <-c.send:
		var msg termMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("JSON сообщения: %v", err)
		}
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("сообщение терминала не пришло")
		return termMessage{}
	}
}

// waitTermOutput читает сообщения, пока в выводе не встретится want. Баннер,
// prompt и эхо команды приходят разными кусками — тест не должен зависеть от
// порядка и количества пакетов.
func waitTermOutput(t *testing.T, c *wsClient, want string) string {
	t.Helper()
	var seen strings.Builder
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		msg := readTermMessage(t, c)
		if msg.Type == "output" {
			seen.WriteString(termOutput(t, msg.Data))
			if strings.Contains(seen.String(), want) {
				return seen.String()
			}
		}
	}
	t.Fatalf("в выводе нет %q:\n%s", want, seen.String())
	return ""
}

func TestTermManagerLifecycle(t *testing.T) {
	m := newTermManager(config{Shell: "/bin/sh", ScenariosDir: t.TempDir()})
	s, err := m.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(s.Close)

	c := testClient()
	s.attach(c)
	if ready := readTermMessage(t, c); ready.Type != "ready" || ready.ID != s.id {
		t.Fatalf("первое сообщение = %+v, ожидался ready", ready)
	}

	s.Resize(120, 40)
	s.Write("echo __term_ok__\n")
	waitTermOutput(t, c, "__term_ok__")

	// Диагностическая вкладка стартует в корне: это часть контракта UI,
	// а не случайность рабочей директории процесса.
	s.Write("echo \"cwd=$(pwd)\"\n")
	waitTermOutput(t, c, "cwd=/")

	if m.Count() != 1 {
		t.Fatalf("Count = %d, ожидалась одна сессия", m.Count())
	}
	s.Close()
	if m.Count() != 0 {
		t.Fatalf("после Close Count = %d", m.Count())
	}
}

func TestTermWS(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer srv.terms.CloseAll()

	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("разбор URL: %v", err)
	}
	u.Scheme = "ws"
	u.Path = "/api/term/ws"

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var ready termMessage
	if err := conn.ReadJSON(&ready); err != nil {
		t.Fatalf("ready: %v", err)
	}
	if ready.Type != "ready" || ready.ID == "" {
		t.Fatalf("ready = %+v", ready)
	}

	if err := conn.WriteJSON(termMessage{Type: "resize", Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := conn.WriteJSON(termMessage{Type: "input", Data: "echo __ws_ok__\n"}); err != nil {
		t.Fatalf("input: %v", err)
	}

	var seen strings.Builder
	for !strings.Contains(seen.String(), "__ws_ok__") {
		var msg termMessage
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("чтение вывода: %v (уже получено %q)", err, seen.String())
		}
		if msg.Type == "output" {
			seen.WriteString(termOutput(t, msg.Data))
		}
	}

	if err := conn.WriteJSON(termMessage{Type: "close"}); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestRunManagerCancelWithoutRun(t *testing.T) {
	m := newRunManager(context.Background(), runner.Options{}, newHub())
	if m.Cancel() {
		t.Fatal("Cancel без прогона должен вернуть false")
	}
}

// Идентификатор сессии — это единственный пропуск к уже созданному PTY,
// поэтому он обязан быть длинным и непредсказуемым.
func TestNewTermIDIsRandomHex(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		id, err := newTermID()
		if err != nil {
			t.Fatalf("newTermID: %v", err)
		}
		if len(id) != 32 {
			t.Fatalf("длина id = %d (%q), ожидалось 32 hex-символа", len(id), id)
		}
		if _, err := hex.DecodeString(id); err != nil {
			t.Fatalf("id %q не hex: %v", id, err)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("id %q повторился", id)
		}
		seen[id] = struct{}{}
	}
}

// После закрытия вкладки PTY живёт termReapAfter; если бы такие сессии
// считались занятыми, новая вкладка получала бы «открыто максимум N» при
// почти пустом интерфейсе. Брошенные сессии должны вытесняться.
func TestTermManagerEvictsAbandonedSessions(t *testing.T) {
	m := newTermManager(config{Shell: "/bin/sh", ScenariosDir: t.TempDir()})
	for i := 0; i < termMaxSessions; i++ {
		s, err := m.Create()
		if err != nil {
			t.Fatalf("Create #%d: %v", i+1, err)
		}
		t.Cleanup(s.Close)
	}
	if got := m.Count(); got != termMaxSessions {
		t.Fatalf("Count = %d, ожидалось %d", got, termMaxSessions)
	}

	s, err := m.Create()
	if err != nil {
		t.Fatalf("новая вкладка должна вытеснить брошенную сессию: %v", err)
	}
	s.Close()
	if got := m.Count(); got > termMaxSessions {
		t.Fatalf("после вытеснения Count = %d", got)
	}
}

// Занятые (подключённые) сессии вытеснять нельзя: иначе открытие вкладки
// убивало бы чужую работающую оболочку.
func TestTermManagerKeepsLimitForAttachedSessions(t *testing.T) {
	m := newTermManager(config{Shell: "/bin/sh", ScenariosDir: t.TempDir()})
	for i := 0; i < termMaxSessions; i++ {
		s, err := m.Create()
		if err != nil {
			t.Fatalf("Create #%d: %v", i+1, err)
		}
		t.Cleanup(s.Close)
		s.attach(testClient())
	}
	if _, err := m.Create(); err == nil {
		t.Fatal("при всех занятых сессиях новая открываться не должна")
	}
}
