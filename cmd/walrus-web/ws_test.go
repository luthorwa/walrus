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

func TestParseRunInvocation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    string
		ref      string
		filters  []string
		resolved *bool
		wantErr  bool
	}{
		{name: "id", input: "5", ref: "5"},
		{name: "random filters", input: "random junior Ops", ref: "random", filters: []string{"junior", "Ops"}},
		{name: "flags anywhere", input: "-r random junior", ref: "random", filters: []string{"junior"}, resolved: boolPtr(true)},
		{name: "unresolved", input: "random -u SQL", ref: "random", filters: []string{"SQL"}, resolved: boolPtr(false)},
		{name: "empty", input: " ", wantErr: true},
		{name: "conflict", input: "random -r -u", wantErr: true},
		{name: "flag without random", input: "5 -r", wantErr: true},
		{name: "unknown flag", input: "random --fast", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref, filters, resolved, err := parseRunInvocation(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ожидалась ошибка, получено ref=%q filters=%v resolved=%v", ref, filters, resolved)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRunInvocation: %v", err)
			}
			if ref != tc.ref || strings.Join(filters, ",") != strings.Join(tc.filters, ",") {
				t.Fatalf("ref=%q filters=%v, ожидались %q %v", ref, filters, tc.ref, tc.filters)
			}
			if (resolved == nil) != (tc.resolved == nil) || (resolved != nil && *resolved != *tc.resolved) {
				t.Fatalf("resolved=%v, ожидался %v", resolved, tc.resolved)
			}
		})
	}
}

func boolPtr(v bool) *bool { return &v }

func TestWSRepliesWithoutActiveRun(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	conn := openWS(t, ts)

	if err := conn.WriteMessage(websocket.TextMessage, []byte("run")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	if got := readWS(t, conn); !strings.Contains(got, "Использование: run <id|title|random>") {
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
