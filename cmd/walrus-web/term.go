package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// Диагностическая вкладка — настоящая PTY-сессия. Она живёт в том же
// контейнере, что и walrus-web, поэтому psql и docker CLI видят стенд так же,
// как CLI на хосте: PostgreSQL опубликован на host.docker.internal, а
// docker.sock смонтирован в /var/run/docker.sock.
//
// Жизненный цикл: одна вкладка — одно WebSocket-соединение — одна PTY.
// Свёрнутая вкладка соединение не теряет, поэтому процесс продолжает работать.
// После обрыва соединения сессия живёт ещё termReapAfter, чтобы пережить
// перезагрузку страницы; затем процесс убивается вместе с группой.
const (
	termMaxSessions = 24
	termMaxHistory  = 256 * 1024
	termReapAfter   = 2 * time.Minute
	termBannerDelay = 80 * time.Millisecond
)

type termManager struct {
	cfg config

	mu       sync.Mutex
	sessions map[string]*termSession
}

type termSession struct {
	id  string
	mgr *termManager

	cmd  *exec.Cmd
	ptmx *os.File

	mu      sync.Mutex
	clients map[*wsClient]struct{}
	history []byte
	closed  bool
	code    int
	reap    *time.Timer
}

// termMessage — JSON-протокол диагностической вкладки.
//
//	клиент -> сервер: input (data — обычный текст), resize, probe, close
//	сервер -> клиент: ready, output (data — base64), state, exit, error
type termMessage struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Data   string `json:"data,omitempty"`
	Cols   uint16 `json:"cols,omitempty"`
	Rows   uint16 `json:"rows,omitempty"`
	Code   int    `json:"code,omitempty"`
	Busy   bool   `json:"busy,omitempty"`
	Error  string `json:"error,omitempty"`
	Shell  string `json:"shell,omitempty"`
	PGHost string `json:"pg_host,omitempty"`
}

func newTermManager(cfg config) *termManager {
	return &termManager{cfg: cfg, sessions: make(map[string]*termSession)}
}

func (m *termManager) Create() (*termSession, error) {
	shell := m.shellPath()

	m.mu.Lock()
	if len(m.sessions) >= termMaxSessions {
		m.mu.Unlock()
		return nil, fmt.Errorf("открыто максимум %d диагностических вкладок", termMaxSessions)
	}
	m.mu.Unlock()

	cmd := exec.Command(shell, "-i")
	cmd.Dir = m.workDir()
	cmd.Env = m.env(shell)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 28})
	if err != nil {
		return nil, fmt.Errorf("pty %s: %w", shell, err)
	}

	s := &termSession{
		id:      newTermID(),
		mgr:     m,
		cmd:     cmd,
		ptmx:    ptmx,
		clients: make(map[*wsClient]struct{}),
	}

	m.mu.Lock()
	m.sessions[s.id] = s
	m.mu.Unlock()

	go s.readLoop()
	go s.waitLoop()

	host := m.dbHost()
	time.AfterFunc(termBannerDelay, func() {
		s.broadcast([]byte(fmt.Sprintf(
			"\r\n\x1b[38;5;110mWalrus diagnostics\x1b[0m \x1b[38;5;245m· psql %s:5432 · docker exec -it walrus-pg1 …\x1b[0m\r\n",
			host,
		)))
	})
	return s, nil
}

func (m *termManager) Get(id string) (*termSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

func (m *termManager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *termManager) CloseAll() {
	m.mu.Lock()
	sessions := make([]*termSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.Close()
	}
}

func (m *termManager) remove(id string) {
	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()
}

func (m *termManager) shellPath() string {
	if v := strings.TrimSpace(m.cfg.Shell); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("WALRUS_SHELL")); v != "" {
		return v
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "/bin/sh"
}

func (m *termManager) workDir() string {
	if dir := strings.TrimSpace(m.cfg.ScenariosDir); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			if st, err := os.Stat(abs); err == nil && st.IsDir() {
				return abs
			}
		}
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "/"
}

func (m *termManager) dbHost() string {
	if v := strings.TrimSpace(m.cfg.DBHost); v != "" {
		return v
	}
	return "localhost"
}

func (m *termManager) env(shell string) []string {
	host := m.dbHost()
	scenarios := m.workDir()
	values := map[string]string{
		"TERM":                 "xterm-256color",
		"COLORTERM":            "truecolor",
		"SHELL":                shell,
		"PS1":                  "\\[\\e[38;5;110m\\]walrus\\[\\e[0m\\]:\\[\\e[38;5;245m\\]\\w\\[\\e[0m\\]\\$ ",
		"HISTFILE":             "/tmp/.walrus-web-history",
		"HISTSIZE":             "2000",
		"HISTCONTROL":          "ignoredups",
		"PGHOST":               host,
		"PGPORT":               "5432",
		"PGUSER":               "postgres",
		"PGPASSWORD":           "postgres",
		"PGDATABASE":           "postgres",
		"PGCONNECT_TIMEOUT":    "3",
		"WALRUS_DB_HOST":       host,
		"WALRUS_SCENARIOS_DIR": scenarios,
	}
	return mergeEnv(os.Environ(), values)
}

// mergeEnv заменяет значения существующих переменных, а не добавляет вторые:
// os/exec берёт последнее значение, но дубли в окружении затрудняют отладку.
func mergeEnv(base []string, values map[string]string) []string {
	out := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		if _, replace := values[key]; replace {
			continue
		}
		out = append(out, item)
	}
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}

func newTermID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

func (s *termSession) attach(c *wsClient) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// У вкладки одно соединение. Если после перезагрузки подключился новый
	// клиент, старое соединение закрываем, чтобы не писать в мёртвый сокет.
	for old := range s.clients {
		if old != c {
			old.close()
			delete(s.clients, old)
		}
	}
	s.clients[c] = struct{}{}
	if s.reap != nil {
		s.reap.Stop()
		s.reap = nil
	}

	enqueueJSON(c, termMessage{
		Type:   "ready",
		ID:     s.id,
		Shell:  s.mgr.shellPath(),
		PGHost: s.mgr.dbHost(),
	})
	if len(s.history) > 0 {
		enqueueJSON(c, outputMessage(s.history))
	}
	if s.closed {
		enqueueJSON(c, termMessage{Type: "exit", Code: s.code})
	}
}

func (s *termSession) detach(c *wsClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, c)
	if len(s.clients) > 0 || s.closed {
		return
	}
	s.reap = time.AfterFunc(termReapAfter, func() {
		s.mu.Lock()
		abandoned := len(s.clients) == 0 && !s.closed
		s.mu.Unlock()
		if abandoned {
			s.Close()
		}
	})
}

func (s *termSession) broadcast(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.history = append(s.history, p...)
	if len(s.history) > termMaxHistory {
		trimmed := make([]byte, termMaxHistory)
		copy(trimmed, s.history[len(s.history)-termMaxHistory:])
		s.history = trimmed
	}
	msg := outputMessage(p)
	for c := range s.clients {
		enqueueJSON(c, msg)
	}
}

func outputMessage(p []byte) termMessage {
	return termMessage{Type: "output", Data: base64.StdEncoding.EncodeToString(p)}
}

func enqueueJSON(c *wsClient, msg termMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	c.enqueue(data)
}

func (s *termSession) Write(data string) {
	if data == "" {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	_, _ = s.ptmx.WriteString(data)
}

func (s *termSession) Resize(cols, rows uint16) {
	if cols == 0 || rows == 0 || cols > 1000 || rows > 500 {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	_ = pty.Setsize(s.ptmx, &pty.Winsize{Cols: cols, Rows: rows})
}

// Busy сообщает, есть ли у оболочки дочерний процесс. Нужен только при
// закрытии вкладки: если в ней крутится psql, pg_dump или docker exec, красная
// кнопка обязана спросить подтверждение.
func (s *termSession) Busy() bool {
	s.mu.Lock()
	pid, closed := 0, s.closed
	if s.cmd.Process != nil {
		pid = s.cmd.Process.Pid
	}
	s.mu.Unlock()
	if closed || pid == 0 {
		return false
	}
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid)); err == nil {
		return len(bytes.TrimSpace(data)) > 0
	}
	out, err := exec.Command("pgrep", "-P", strconv.Itoa(pid)).Output()
	return err == nil && len(bytes.TrimSpace(out)) > 0
}

func (s *termSession) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			s.broadcast(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (s *termSession) waitLoop() {
	err := s.cmd.Wait()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	s.shutdown(code)
}

// shutdown завершает сессию ровно один раз: снимает её с учёта, отправляет
// exit и убивает группу процессов. Вызывается и по exit оболочки, и по красной
// кнопке, поэтому повторный вызов безопасен.
func (s *termSession) shutdown(code int) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.code = code
	if s.reap != nil {
		s.reap.Stop()
		s.reap = nil
	}
	for c := range s.clients {
		enqueueJSON(c, termMessage{Type: "exit", Code: code})
	}
	s.mu.Unlock()

	if s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	}
	_ = s.ptmx.Close()
	s.mgr.remove(s.id)
}

func (s *termSession) Close() {
	s.shutdown(0)
}
