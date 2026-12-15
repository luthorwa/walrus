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
	"os/user"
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
// как CLI на хосте: контейнер пробрасывает те же номера портов на свой
// localhost (WALRUS_WEB_FORWARD), а docker.sock смонтирован в
// /var/run/docker.sock.
//
// Жизненный цикл: одна вкладка — одно WebSocket-соединение — одна PTY.
// Свёрнутая вкладка соединение не теряет, поэтому процесс продолжает работать.
// После обрыва соединения сессия живёт ещё termReapAfter, чтобы пережить
// перезагрузку страницы; затем процесс убивается вместе с группой.
const (
	termMaxSessions = 10
	termMaxHistory  = 256 * 1024
	termReapAfter   = 2 * time.Minute
)

// termWorkDir - стартовый каталог диагностической оболочки. Корень выбран
// сознательно: вкладка изображает машину стенда, а не каталог со сценариями.
// Сценарии всё равно доступны по WALRUS_SCENARIOS_DIR и по абсолютному пути.
const termWorkDir = "/"

// termUser - пользователь, под которым работает диагностическая оболочка в
// контейнере. Локально (macOS, не root) пользователь не подменяется.
const termUser = "walrus"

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

	if err := m.reserveSlot(); err != nil {
		return nil, err
	}

	id, err := newTermID()
	if err != nil {
		return nil, err
	}
	cred, home, err := m.identity()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(shell, "-i")
	cmd.Dir = termWorkDir
	cmd.Env = m.env(shell, home)

	size := &pty.Winsize{Cols: 100, Rows: 28}
	var ptmx *os.File
	if cred != nil {
		// Credential меняет реальный uid/gid до exec: PS1 с \u покажет walrus,
		// а группы дают доступ к docker.sock, не делая пользователя root.
		// Setsid/Setctty StartWithAttrs сам не выставляет (в отличие от
		// StartWithSize), без них не будет управляющего терминала и job control.
		ptmx, err = pty.StartWithAttrs(cmd, size, &syscall.SysProcAttr{
			Credential: cred,
			Setsid:     true,
			Setctty:    true,
		})
	} else {
		ptmx, err = pty.StartWithSize(cmd, size)
	}
	if err != nil {
		return nil, fmt.Errorf("pty %s: %w", shell, err)
	}

	// Баннер кладём в историю до запуска readLoop: тогда он окажется над
	// prompt, а не вставится поверх него через таймер.
	s := &termSession{
		id:      id,
		mgr:     m,
		cmd:     cmd,
		ptmx:    ptmx,
		clients: make(map[*wsClient]struct{}),
		history: m.banner(),
	}

	m.mu.Lock()
	m.sessions[s.id] = s
	m.mu.Unlock()

	go s.readLoop()
	go s.waitLoop()
	return s, nil
}

// banner печатается один раз в начале сессии и остаётся в истории при
// переподключении вкладки.
func (m *termManager) banner() []byte {
	return []byte(fmt.Sprintf(
		"\r\n\x1b[38;5;110mWalrus diagnostics\x1b[0m \x1b[38;5;245m· psql %s:5432\x1b[0m\r\n"+
			"\x1b[38;5;245m· walrus connect pg1 · walrus list\x1b[0m\r\n",
		m.dbHost(),
	))
}

func (m *termManager) Get(id string) (*termSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// reserveSlot проверяет лимит сессий и при необходимости вытесняет брошенные.
// Без этого лимит считал бы вкладки, закрытые минуту назад: после закрытия
// окна или перезагрузки страницы PTY живёт termReapAfter (чтобы вкладка
// успела переподключиться), и новые вкладки упирались бы в «открыто
// максимум N» при почти пустом интерфейсе.
func (m *termManager) reserveSlot() error {
	for {
		m.mu.Lock()
		if len(m.sessions) < termMaxSessions {
			m.mu.Unlock()
			return nil
		}
		var victim *termSession
		for _, s := range m.sessions {
			if s.abandoned() {
				victim = s
				break
			}
		}
		m.mu.Unlock()
		if victim == nil {
			return fmt.Errorf("открыто максимум %d диагностических вкладок", termMaxSessions)
		}
		// Close снимает сессию с учёта в менеджере; цикл перепроверит лимит.
		victim.Close()
	}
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

// scenariosDir - абсолютный путь к сценариям для WALRUS_SCENARIOS_DIR. Он
// нужен CLI внутри вкладки, но не определяет стартовый каталог оболочки.
func (m *termManager) scenariosDir() string {
	if dir := strings.TrimSpace(m.cfg.ScenariosDir); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			if st, err := os.Stat(abs); err == nil && st.IsDir() {
				return abs
			}
		}
	}
	return ""
}

// identity возвращает учётные данные пользователя walrus, если walrus-web
// запущен как root (то есть в контейнере) и такой пользователь есть в образе.
// В группы добавляется gid docker.sock: иначе docker CLI внутри вкладки
// получит permission denied на сокете.
//
// Отсутствие пользователя — ошибка, а не повод молча работать от root:
// незаметный откат превращал бы подмену прав в декорацию.
func (m *termManager) identity() (*syscall.Credential, string, error) {
	if os.Geteuid() != 0 {
		return nil, "", nil
	}
	u, err := user.Lookup(termUser)
	if err != nil {
		return nil, "", fmt.Errorf("пользователь %q не найден в образе: %w", termUser, err)
	}
	uid, errUID := strconv.ParseUint(u.Uid, 10, 32)
	gid, errGID := strconv.ParseUint(u.Gid, 10, 32)
	if errUID != nil || errGID != nil {
		return nil, "", fmt.Errorf("некорректные uid/gid пользователя %q: %s:%s", termUser, u.Uid, u.Gid)
	}
	groups := []uint32{uint32(gid)}
	if socketGID, ok := dockerSocketGID(); ok && socketGID != groups[0] {
		groups = append(groups, socketGID)
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}, u.HomeDir, nil
}

func dockerSocketGID() (uint32, bool) {
	info, err := os.Stat("/var/run/docker.sock")
	if err != nil {
		return 0, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Gid, true
}

func (m *termManager) dbHost() string {
	if v := strings.TrimSpace(m.cfg.DBHost); v != "" {
		return v
	}
	return "localhost"
}

func (m *termManager) env(shell, home string) []string {
	host := m.dbHost()
	values := map[string]string{
		"TERM":              "xterm-256color",
		"COLORTERM":         "truecolor",
		"SHELL":             shell,
		"PS1":               "\\[\\e[38;5;110m\\]\\u\\[\\e[0m\\]:\\[\\e[38;5;245m\\]\\w\\[\\e[0m\\]\\$ ",
		"HISTFILE":          "/tmp/.walrus-web-history",
		"HISTSIZE":          "2000",
		"HISTCONTROL":       "ignoredups",
		"PWD":               termWorkDir,
		"PGHOST":            host,
		"PGPORT":            "5432",
		"PGUSER":            "postgres",
		"PGPASSWORD":        "walrus",
		"PGDATABASE":        "postgres",
		"PGCONNECT_TIMEOUT": "3",
		"WALRUS_DB_HOST":    host,
		// Вкладка диагностическая: сценарии запускаются из интерфейса или
		// CLI на хосте, иначе появилась бы вторая БД и вторая активная
		// сессия на том же стенде. См. internal/cli/readonly.go.
		"WALRUS_READONLY": "1",
	}
	if dir := m.scenariosDir(); dir != "" {
		values["WALRUS_SCENARIOS_DIR"] = dir
	}
	if home != "" {
		// Оболочка под walrus: её HOME, история и PS1 с \u не должны
		// указывать на /root, иначе bash пытается писать в чужой каталог.
		values["HOME"] = home
		values["USER"] = termUser
		values["LOGNAME"] = termUser
		values["HISTFILE"] = filepath.Join(home, ".walrus_web_history")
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

// newTermID отдаёт 128-битный случайный идентификатор сессии. Он работает как
// bearer-токен: по ?id= клиент подключается к уже существующему PTY, поэтому
// предсказуемых значений (время, счётчик, pid) быть не должно. При отказе
// crypto/rand сессия не создаётся — молчаливый откат к времени отдавал бы
// угадываемую оболочку.
func newTermID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("случайный id терминальной сессии: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// abandoned сообщает, что у сессии нет ни одного подключённого клиента:
// вкладку закрыли или страницу перезагрузили и ещё не переподключились.
func (s *termSession) abandoned() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients) == 0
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
