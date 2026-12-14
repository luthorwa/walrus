package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/luthorwa/walrus/internal/store"
)

func TestRunCancelEndpoint(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close() })
	cancelled := false
	srv.runs.mu.Lock()
	srv.runs.active = &activeRun{writer: pw, cancel: func() { cancelled = true }}
	srv.runs.mu.Unlock()

	// Межсайтовый POST отклоняется до отмены.
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/run/cancel", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST cancel (cross-site): %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("межсайтовая отмена: status=%d, ожидался 403", resp.StatusCode)
	}
	if cancelled {
		t.Fatal("межсайтовый запрос не должен вызывать cancel")
	}

	// Свой POST отменяет активный прогон.
	req, err = http.NewRequest(http.MethodPost, ts.URL+"/api/run/cancel", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST cancel (same-origin): %v", err)
	}
	var body struct {
		Cancelled bool `json:"cancelled"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("разбор ответа cancel: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !body.Cancelled {
		t.Fatalf("cancel response: status=%d body=%+v", resp.StatusCode, body)
	}
	if !cancelled {
		t.Fatal("cancel активного прогона не вызвал cancel-callback")
	}

	// Без активного прогона ручка отвечает cancelled=false, а не ошибкой.
	srv.runs.mu.Lock()
	srv.runs.active = nil
	srv.runs.mu.Unlock()
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/run/cancel", nil)
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST cancel без прогона: %v", err)
	}
	body.Cancelled = true
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("разбор ответа cancel без прогона: %v", err)
	}
	_ = resp.Body.Close()
	if body.Cancelled {
		t.Fatal("без активного прогона cancelled должен быть false")
	}
}

func TestRunStatusAPIWithActiveRunAndHints(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	sessionID, err := srv.store.StartSession("replication-lag")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := srv.store.UpdateHintsUsed(sessionID, 2); err != nil {
		t.Fatalf("UpdateHintsUsed: %v", err)
	}
	srv.runs.mu.Lock()
	srv.runs.active = &activeRun{scenarioID: 1, scenarioTitle: "replication-lag"}
	srv.runs.mu.Unlock()

	var resp struct {
		Active    bool        `json:"active"`
		Scenario  scenarioRef `json:"scenario"`
		HintsUsed int         `json:"hints_used"`
	}
	if status := getJSON(t, ts.URL+"/api/run/status", &resp); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if !resp.Active || resp.Scenario.ID != 1 || resp.Scenario.Title != "replication-lag" {
		t.Fatalf("status ответ = %+v", resp)
	}
	if resp.HintsUsed != 2 {
		t.Fatalf("hints_used = %d, ожидалось 2", resp.HintsUsed)
	}
}

func TestScenarioAPIStoreAndCatalogErrors(t *testing.T) {
	t.Run("ошибка store -> 500", func(t *testing.T) {
		srv := newTestServer(t)
		ts := httptest.NewServer(srv)
		defer ts.Close()
		if err := srv.store.Close(); err != nil {
			t.Fatalf("закрытие store: %v", err)
		}
		if status := getJSON(t, ts.URL+"/api/scenarios", nil); status != http.StatusInternalServerError {
			t.Fatalf("GET /api/scenarios при закрытом store: status=%d, ожидался 500", status)
		}
		if status := getJSON(t, ts.URL+"/api/scenarios/1", nil); status != http.StatusInternalServerError {
			t.Fatalf("GET /api/scenarios/1 при закрытом store: status=%d, ожидался 500", status)
		}
	})

	t.Run("битый сценарий в каталоге -> 500", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte("id: [\n"), 0o600); err != nil {
			t.Fatalf("запись сценария: %v", err)
		}
		st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		srv := newServer(config{ScenariosDir: dir, StaticDir: dir}, st, nil)
		ts := httptest.NewServer(srv)
		defer ts.Close()

		if status := getJSON(t, ts.URL+"/api/scenarios", nil); status != http.StatusInternalServerError {
			t.Fatalf("GET /api/scenarios с битым YAML: status=%d, ожидался 500", status)
		}
		if status := getJSON(t, ts.URL+"/api/scenarios/1", nil); status != http.StatusInternalServerError {
			t.Fatalf("GET /api/scenarios/1 с битым YAML: status=%d, ожидался 500", status)
		}
	})
}

func TestWSRunWhileActive(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close() })
	srv.runs.mu.Lock()
	srv.runs.active = &activeRun{writer: pw, scenarioID: 1, scenarioTitle: "replication-lag"}
	srv.runs.mu.Unlock()

	conn := openWS(t, ts)
	if err := conn.WriteMessage(websocket.TextMessage, []byte("run 1")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	if got := readWS(t, conn); !strings.Contains(got, "Уже идёт активный запуск") {
		t.Fatalf("ответ на run при активном прогоне: %q", got)
	}
}

func TestTermWSReconnectProbeAndMissingID(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer srv.terms.CloseAll()

	wsURL := func(query string) string {
		u, err := url.Parse(ts.URL)
		if err != nil {
			t.Fatalf("url.Parse: %v", err)
		}
		u.Scheme = "ws"
		u.Path = "/api/term/ws"
		u.RawQuery = query
		return u.String()
	}

	// Несуществующий id: сервер обязан вернуть JSON error и закрыть соединение.
	conn, _, err := websocket.DefaultDialer.Dial(wsURL("id=missing"), nil)
	if err != nil {
		t.Fatalf("dial missing id: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var errMsg termMessage
	if err := conn.ReadJSON(&errMsg); err != nil {
		t.Fatalf("чтение error-сообщения: %v", err)
	}
	if errMsg.Type != "error" || !strings.Contains(errMsg.Error, "закрыта") {
		t.Fatalf("сообщение = %+v, ожидалась error про закрытую вкладку", errMsg)
	}
	_ = conn.Close()

	// Подключение по ?id= к уже созданной сессии: ready, вывод истории, probe.
	sess, err := srv.terms.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(sess.Close)

	conn2, _, err := websocket.DefaultDialer.Dial(wsURL("id="+url.QueryEscape(sess.id)), nil)
	if err != nil {
		t.Fatalf("dial existing id: %v", err)
	}
	defer conn2.Close()
	_ = conn2.SetReadDeadline(time.Now().Add(4 * time.Second))

	readUntil := func(wantType string) termMessage {
		t.Helper()
		for i := 0; i < 20; i++ {
			var msg termMessage
			if err := conn2.ReadJSON(&msg); err != nil {
				t.Fatalf("чтение %s: %v", wantType, err)
			}
			if msg.Type == wantType {
				return msg
			}
		}
		t.Fatalf("сообщение типа %q не пришло", wantType)
		return termMessage{}
	}
	ready := readUntil("ready")
	if ready.ID != sess.id {
		t.Fatalf("ready.ID = %q, ожидался %q", ready.ID, sess.id)
	}
	// Некорректный JSON игнорируется, соединение продолжает работать.
	if err := conn2.WriteMessage(websocket.TextMessage, []byte("not-json")); err != nil {
		t.Fatalf("WriteMessage invalid json: %v", err)
	}
	if err := conn2.WriteJSON(termMessage{Type: "probe"}); err != nil {
		t.Fatalf("probe: %v", err)
	}
	state := readUntil("state")
	if state.Busy {
		t.Fatalf("свежая сессия не должна быть busy: %+v", state)
	}
	if err := conn2.WriteJSON(termMessage{Type: "close"}); err != nil {
		t.Fatalf("close: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := srv.terms.Get(sess.id); !ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("сессия %s осталась в менеджере после close", sess.id)
}
