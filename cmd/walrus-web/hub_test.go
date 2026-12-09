package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// testClient собирает wsClient без реального WebSocket: hub пишет только в
// канал send, а writePump в этих тестах не нужен.
func testClient() *wsClient {
	return &wsClient{
		send: make(chan []byte, 64),
		done: make(chan struct{}),
	}
}

func receive(t *testing.T, c *wsClient) []byte {
	t.Helper()
	select {
	case msg := <-c.send:
		return msg
	case <-time.After(time.Second):
		t.Fatal("сообщение не пришло")
		return nil
	}
}

func TestHubStartRunHistoryAndBroadcast(t *testing.T) {
	h := newHub()
	w := h.startRun()
	if !h.isActive() {
		t.Fatal("после startRun hub должен быть активен")
	}

	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	c1 := testClient()
	h.add(c1)
	// Новая вкладка получает очистку экрана и всю накопленную историю одним
	// сообщением, чтобы не пропустить вывод на стыке.
	if got, want := string(receive(t, c1)), "\x1b[2J\x1b[Hhello"; got != want {
		t.Fatalf("история = %q, ожидалось %q", got, want)
	}

	c2 := testClient()
	h.add(c2)
	receive(t, c2) // история

	if _, err := w.Write([]byte("world")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	for name, c := range map[string]*wsClient{"c1": c1, "c2": c2} {
		if got := string(receive(t, c)); got != "world" {
			t.Fatalf("%s получил %q, ожидалось world", name, got)
		}
	}

	h.endRun()
	if h.isActive() {
		t.Fatal("после endRun hub не должен быть активен")
	}
	for name, c := range map[string]*wsClient{"c1": c1, "c2": c2} {
		if got := string(receive(t, c)); !strings.Contains(got, "run завершён") {
			t.Fatalf("%s не получил финальную строку: %q", name, got)
		}
	}

	// История остаётся после завершения: переподключившаяся вкладка увидит,
	// чем закончился прогон.
	c3 := testClient()
	h.add(c3)
	history := string(receive(t, c3))
	if !strings.Contains(history, "world") || !strings.Contains(history, "run завершён") {
		t.Fatalf("история после endRun потеряла вывод: %q", history)
	}
}

func TestHubTrimsHistory(t *testing.T) {
	h := newHub()
	w := h.startRun()

	payload := bytes.Repeat([]byte("x"), maxHistory+1024)
	if _, err := w.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}

	c := testClient()
	h.add(c)
	got := receive(t, c)
	if len(got) != maxHistory {
		t.Fatalf("история = %d байт, ожидалось %d", len(got), maxHistory)
	}
	if !bytes.HasSuffix(got, bytes.Repeat([]byte("x"), 1024)) {
		t.Fatal("обрезана не голова истории: потерян свежий хвост")
	}
}

func TestHubRemoveStopsDelivery(t *testing.T) {
	h := newHub()
	w := h.startRun()

	c := testClient()
	h.add(c)
	receive(t, c) // очистка экрана

	h.remove(c)
	if _, err := w.Write([]byte("after-remove")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	select {
	case msg := <-c.send:
		t.Fatalf("отписанный клиент получил %q", msg)
	case <-time.After(50 * time.Millisecond):
	}
}
