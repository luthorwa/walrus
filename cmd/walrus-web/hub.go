package main

import (
	"sync"
	"sync/atomic"

	"github.com/gorilla/websocket"
)

// maxHistory ограничивает scrollback, который получает новая вкладка.
// Прогресс-бар перерисовывается часто, поэтому без лимита история одного
// длинного прогона росла бы неограниченно.
const maxHistory = 256 * 1024

// hub хранит всех подключённых клиентов и общий вывод активного прогона.
// Все вкладки видят один и тот же терминал: вторая вкладка получает историю
// и дальнейшие сообщения, а не отдельную сессию.
type hub struct {
	mu      sync.Mutex
	clients map[*wsClient]struct{}
	history []byte
	active  bool
}

func newHub() *hub {
	return &hub{clients: make(map[*wsClient]struct{})}
}

// add подписывает клиента и сразу отдаёт накопленную историю. Выполняется под
// тем же мьютексом, что и broadcast, поэтому клиент не пропустит и не
// продублирует кусок вывода на стыке.
func (h *hub) add(c *wsClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[c] = struct{}{}
	if len(h.history) > 0 {
		c.enqueue(h.history)
	}
}

func (h *hub) remove(c *wsClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
}

// startRun очищает историю и сообщает клиентам, что терминал начинается с
// чистого экрана. Возвращает writer, который Runner использует как Out/ErrOut.
func (h *hub) startRun() *hubWriter {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.history = h.history[:0]
	h.active = true
	h.sendLocked([]byte("\x1b[2J\x1b[H"))
	return &hubWriter{hub: h}
}

// endRun публикует финальную строку, сохраняет её в истории и снимает флаг
// активного прогона. История остаётся: переподключившаяся вкладка увидит, чем
// закончилось дело.
func (h *hub) endRun() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sendLocked([]byte("\r\n[run завершён]\r\n"))
	h.active = false
}

func (h *hub) isActive() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active
}

func (h *hub) sendLocked(p []byte) {
	h.history = append(h.history, p...)
	if len(h.history) > maxHistory {
		trimmed := make([]byte, maxHistory)
		copy(trimmed, h.history[len(h.history)-maxHistory:])
		h.history = trimmed
	}
	for c := range h.clients {
		c.enqueue(p)
	}
}

type hubWriter struct{ hub *hub }

func (w *hubWriter) Write(p []byte) (int, error) {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	w.hub.sendLocked(p)
	return len(p), nil
}

// wsClient - одно WebSocket-соединение. Запись идёт из отдельной горутины,
// чтобы медленная вкладка не блокировала Runner и остальные вкладки.
type wsClient struct {
	conn    *websocket.Conn
	send    chan []byte
	done    chan struct{}
	closed  atomic.Bool
	closeMu sync.Once
}

func newWSClient(conn *websocket.Conn) *wsClient {
	c := &wsClient{
		conn: conn,
		send: make(chan []byte, 256),
		done: make(chan struct{}),
	}
	go c.writePump()
	return c
}

// enqueue не блокируется: переполненная очередь означает, что вкладка не
// успевает читать, и её проще отключить, чем копить память.
func (c *wsClient) enqueue(p []byte) {
	if c.closed.Load() {
		return
	}
	msg := make([]byte, len(p))
	copy(msg, p)
	select {
	case c.send <- msg:
	default:
		c.close()
	}
}

func (c *wsClient) writePump() {
	for {
		select {
		case msg := <-c.send:
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				c.close()
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *wsClient) close() {
	c.closeMu.Do(func() {
		c.closed.Store(true)
		close(c.done)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}
