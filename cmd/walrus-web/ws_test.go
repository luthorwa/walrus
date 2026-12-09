package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestRunStatusAPIInactive(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var resp map[string]any
	if status := getJSON(t, ts.URL+"/api/run/status", &resp); status != 200 {
		t.Fatalf("status = %d", status)
	}
	if active, _ := resp["active"].(bool); active {
		t.Fatalf("без прогона active должен быть false: %+v", resp)
	}
	if _, ok := resp["scenario"]; ok {
		t.Fatalf("без прогона scenario не должен попадать в ответ: %+v", resp)
	}
}

// openWS подключается к /api/run/ws тестового сервера.
func openWS(t *testing.T, ts *httptest.Server) *websocket.Conn {
	t.Helper()
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("разбор URL: %v", err)
	}
	u.Scheme = "ws"
	u.Path = "/api/run/ws"

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readWS(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	return string(data)
}

func TestWSRepliesWithoutActiveRun(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	conn := openWS(t, ts)

	if err := conn.WriteMessage(websocket.TextMessage, []byte("run")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	if got := readWS(t, conn); !strings.Contains(got, "Использование: run <id|title>") {
		t.Fatalf("на пустой run получено %q", got)
	}

	if err := conn.WriteMessage(websocket.TextMessage, []byte("hint")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	if got := readWS(t, conn); !strings.Contains(got, "Нет активного запуска") {
		t.Fatalf("на hint без прогона получено %q", got)
	}

	// Несуществующий сценарий отсекается до runner.Run, поэтому Docker не нужен.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("run 999")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	if got := readWS(t, conn); !strings.Contains(got, "Не удалось запустить") {
		t.Fatalf("на run 999 получено %q", got)
	}
}
