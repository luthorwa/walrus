package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

const healthTimeout = 8 * time.Second

type server struct {
	cfg    config
	store  *store.Store
	docker *docker.Client
	hub    *hub
	runs   *runManager
	terms  *termManager
	mux    *http.ServeMux
}

func newServer(cfg config, st *store.Store, dc *docker.Client) *server {
	h := newHub()
	opts := runner.Options{
		ScenariosDir: cfg.ScenariosDir,
		Nodes:        cfg.Nodes,
		DBHost:       cfg.DBHost,
		TTY:          true,
		Store:        st,
		Client:       dc,
	}
	s := &server{
		cfg:    cfg,
		store:  st,
		docker: dc,
		hub:    h,
		runs:   newRunManager(context.Background(), opts, h),
		terms:  newTermManager(cfg),
		mux:    http.NewServeMux(),
	}
	s.routes()
	return s
}

// setBaseContext связывает менеджер прогонов с жизненным циклом сервера.
func (s *server) setBaseContext(ctx context.Context) {
	s.runs.ctx = ctx
}

func (s *server) routes() {
	s.mux.HandleFunc("GET /api/scenarios", s.handleScenarios)
	s.mux.HandleFunc("GET /api/scenarios/{id}", s.handleScenario)
	s.mux.HandleFunc("GET /api/cluster/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/run/status", s.handleRunStatus)
	s.mux.HandleFunc("GET /api/run/ws", s.handleWS)
	s.mux.HandleFunc("POST /api/run/cancel", s.handleRunCancel)
	s.mux.HandleFunc("GET /api/term/ws", s.handleTermWS)
	s.mux.HandleFunc("GET /catalog", s.handleCatalog)
	s.mux.HandleFunc("GET /scenario/{id}", s.handleScenarioPage)

	static := http.FileServer(http.Dir(s.cfg.StaticDir))
	s.mux.Handle("/", noCache(static))
}

// noCache заставляет браузер ревалидировать статику. Образ пересобирается с
// новыми CSS/JS, а Chrome иначе показывает старые файлы из кеша — из-за этого
// новые элементы выглядят «сломанными» (например, ссылки без стилей). Для
// локальной консоли лишний 304-запрос дешевле такого рассинхрона.
func noCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Базовая гигиена: консоль не должна встраиваться во фреймы и не должна
	// давать браузеру угадывать типы. CSP не ставим: статика собирается без
	// сборщика, а ломать inline-стили ради заголовка здесь не нужно.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.mux.ServeHTTP(w, r)
}

// --- REST -----------------------------------------------------------------

type bestTimeDTO struct {
	Seconds   int `json:"seconds"`
	HintsUsed int `json:"hints_used"`
}

type scenarioDTO struct {
	ID          int          `json:"id"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Category    string       `json:"category"`
	Grade       string       `json:"grade,omitempty"`
	BestTime    *bestTimeDTO `json:"best_time"`
}

type catalogDTO struct {
	Items          []scenarioDTO  `json:"items"`
	Categories     []string       `json:"categories"`
	CategoryCounts map[string]int `json:"category_counts"`
	GradeCounts    map[string]int `json:"grade_counts"`
	Total          int            `json:"total"`
}

type cardDTO struct {
	scenarioDTO
	Hints    []string `json:"hints"`
	Solution string   `json:"solution"`
}

// handleCatalog отдаёт каталог сценариев по короткому адресу. Страница лежит
// рядом с остальной статикой и открывается из навигации в шапке.
func (s *server) handleCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(s.cfg.StaticDir, "catalog.html"))
}

// handleScenarioPage отдаёт карточку сценария. Сам сценарий и подсказки
// подгружает клиент через /api/scenarios/{id}; страница общая для всех id.
func (s *server) handleScenarioPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(s.cfg.StaticDir, "scenario.html"))
}

func (s *server) handleScenarios(w http.ResponseWriter, r *http.Request) {
	scs, err := runner.LoadScenarios(s.cfg.ScenariosDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	categories := collectCategories(scs)
	catCounts := make(map[string]int, len(categories))
	gradeCounts := make(map[string]int, 3)
	for _, sc := range scs {
		if sc.Category != "" {
			catCounts[sc.Category]++
		}
		if sc.Grade != "" {
			gradeCounts[sc.Grade]++
		}
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	grade := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("grade")))

	items := make([]scenarioDTO, 0, len(scs))
	for _, sc := range scs {
		if category != "" && sc.Category != category {
			continue
		}
		if grade != "" && sc.Grade != grade {
			continue
		}
		if q != "" && !matchesQuery(sc, q) {
			continue
		}
		dto, err := s.scenarioDTO(sc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		items = append(items, dto)
	}

	writeJSON(w, http.StatusOK, catalogDTO{
		Items:          items,
		Categories:     categories,
		CategoryCounts: catCounts,
		GradeCounts:    gradeCounts,
		Total:          len(items),
	})
}

func (s *server) handleScenario(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("id")
	sc, err := runner.LoadScenario(s.cfg.ScenariosDir, ref)
	if err != nil {
		if errors.Is(err, runner.ErrScenarioNotFound) {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	dto, err := s.scenarioDTO(sc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	hints := sc.Hints
	if hints == nil {
		hints = []string{}
	}
	writeJSON(w, http.StatusOK, cardDTO{scenarioDTO: dto, Hints: hints, Solution: sc.Solution})
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
	defer cancel()

	if s.docker != nil {
		if err := s.docker.Ping(ctx); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, runner.Health{
				Healthy: false,
				Nodes:   []runner.HealthNode{},
				Error:   "Docker недоступен: " + docker.DockerStartHint() + ", затем выполните `walrus start`: " + err.Error(),
			})
			return
		}
	}

	health, err := runner.ClusterHealth(ctx, s.docker)
	if err != nil {
		health.Healthy = false
		if health.Nodes == nil {
			health.Nodes = []runner.HealthNode{}
		}
		health.Error = err.Error()
		writeJSON(w, http.StatusServiceUnavailable, health)
		return
	}
	if health.Nodes == nil {
		health.Nodes = []runner.HealthNode{}
	}
	writeJSON(w, http.StatusOK, health)
}

func (s *server) handleRunStatus(w http.ResponseWriter, r *http.Request) {
	ref, active := s.runs.Current()
	resp := map[string]any{"active": active}
	if active {
		resp["scenario"] = ref
		resp["hints_used"] = s.runs.HintsUsed()
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleRunCancel закрывает вкладку сценария по красной кнопке. Ввод
// закрывается первым: Prompter получает EOF и подтверждает восстановление
// стенда по умолчанию, не дожидаясь ответа из уже закрытой вкладки.
func (s *server) handleRunCancel(w http.ResponseWriter, r *http.Request) {
	if !sameOriginRequest(r) {
		writeError(w, http.StatusForbidden, errors.New("межсайтовый запрос отклонён"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": s.runs.Cancel()})
}

func (s *server) scenarioDTO(sc *scenario.Scenario) (scenarioDTO, error) {
	dto := scenarioDTO{
		ID:          sc.ID,
		Title:       sc.Title,
		Description: sc.Description,
		Category:    sc.Category,
		Grade:       sc.Grade,
	}
	bt, err := s.store.GetBestTime(sc.StorageKey())
	if err != nil {
		return scenarioDTO{}, err
	}
	if bt != nil {
		dto.BestTime = &bestTimeDTO{Seconds: bt.BestSeconds, HintsUsed: bt.HintsUsed}
	}
	return dto, nil
}

func collectCategories(scs []*scenario.Scenario) []string {
	seen := make(map[string]struct{})
	for _, sc := range scs {
		if sc.Category != "" {
			seen[sc.Category] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func matchesQuery(sc *scenario.Scenario, q string) bool {
	haystack := strings.ToLower(fmt.Sprintf("%d %s %s", sc.ID, sc.Title, sc.Description))
	return strings.Contains(haystack, q)
}

// --- WebSocket ------------------------------------------------------------

// sameOrigin разрешает WebSocket только со страницы этой же консоли.
// Без проверки любая открытая в браузере страница могла бы подключиться к
// ws://127.0.0.1:8080/api/term/ws и получить root-эквивалентную оболочку.
// Пустой Origin — не браузер (CLI, тесты): аутентификации у консоли нет,
// и локальные клиенты всё равно имеют доступ.
//
// loopbackHost закрывает DNS rebinding: атакующий домен, перепривязанный к
// 127.0.0.1, пришлёт Origin, совпадающий с Host, и без проверки Host прошёл бы
// как «свой».
func sameOrigin(r *http.Request) bool {
	if !loopbackHost(r.Host) {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// loopbackHost принимает Host только для localhost/loopback-адресов.
func loopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// sameOriginRequest дополнительно отсекает межсайтовые POST (CSRF):
// Sec-Fetch-Site браузеры выставляют сами, подделать его со страницы нельзя.
func sameOriginRequest(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	return sameOrigin(r)
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     sameOrigin,
}

func (s *server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := newWSClient(conn)
	s.hub.add(client)
	defer func() {
		s.hub.remove(client)
		client.close()
	}()

	conn.SetReadLimit(64 * 1024)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		s.handleWSMessage(client, string(data))
	}
}

// handleTermWS открывает диагностическую PTY-сессию или подключается к уже
// созданной по ?id=. Протокол — JSON, чтобы input, resize и probe не
// смешивались с сырым выводом оболочки.
func (s *server) handleTermWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	id := strings.TrimSpace(r.URL.Query().Get("id"))
	var sess *termSession
	if id != "" {
		sess, _ = s.terms.Get(id)
	} else {
		sess, err = s.terms.Create()
	}
	if sess == nil {
		message := "не удалось открыть диагностическую вкладку"
		if id != "" {
			message = "диагностическая вкладка уже закрыта"
		} else if err != nil {
			message = err.Error()
		}
		_ = conn.WriteJSON(termMessage{Type: "error", Error: message})
		_ = conn.Close()
		return
	}

	client := newWSClient(conn)
	sess.attach(client)
	defer func() {
		sess.detach(client)
		client.close()
	}()

	conn.SetReadLimit(64 * 1024)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var msg termMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "input":
			sess.Write(msg.Data)
		case "resize":
			sess.Resize(msg.Cols, msg.Rows)
		case "probe":
			enqueueJSON(client, termMessage{Type: "state", Busy: sess.Busy()})
		case "close":
			sess.Close()
			return
		}
	}
}

func (s *server) handleWSMessage(c *wsClient, raw string) {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return
	}

	head, rest, _ := strings.Cut(msg, " ")
	if strings.EqualFold(head, "run") {
		ref, filters, resolved, err := parseRunInvocation(rest)
		if err != nil {
			c.enqueue([]byte("\r\n" + err.Error() + "\r\n"))
			return
		}
		err = s.runs.Start(ref, filters, resolved)
		switch {
		case errors.Is(err, errRunActive):
			c.enqueue([]byte("\r\nУже идёт активный запуск — показан текущий диалог.\r\n"))
		case err != nil:
			c.enqueue([]byte(fmt.Sprintf("\r\nНе удалось запустить: %v\r\n", err)))
		}
		return
	}

	if err := s.runs.SendLine(msg); err != nil {
		if errors.Is(err, errNoRun) {
			c.enqueue([]byte("\r\nНет активного запуска. Сначала: run <id|title|random>\r\n"))
		}
	}
}

// parseRunInvocation разбирает строку после run: id/title/random, фильтры
// грейда и категории в любом порядке и флаги -r/--resolved, -u/--unresolved.
func parseRunInvocation(rest string) (string, []string, *bool, error) {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, nil, errors.New("Использование: run <id|title|random> [грейд] [категория] [-r|-u]")
	}

	var ref string
	var filters []string
	var resolved *bool

	for _, field := range fields {
		switch field {
		case "-r", "--resolved":
			if resolved != nil && !*resolved {
				return "", nil, nil, errors.New("--resolved и --unresolved взаимоисключающие")
			}
			v := true
			resolved = &v
			continue
		case "-u", "--unresolved":
			if resolved != nil && *resolved {
				return "", nil, nil, errors.New("--resolved и --unresolved взаимоисключающие")
			}
			v := false
			resolved = &v
			continue
		}
		if strings.HasPrefix(field, "-") {
			return "", nil, nil, fmt.Errorf("неизвестный флаг %q; допустимо: -r/--resolved, -u/--unresolved", field)
		}
		if ref == "" {
			ref = field
			continue
		}
		filters = append(filters, field)
	}

	if ref == "" {
		return "", nil, nil, errors.New("Использование: run <id|title|random> [грейд] [категория] [-r|-u]")
	}
	if resolved != nil && !strings.EqualFold(ref, "random") {
		return "", nil, nil, errors.New("флаги --resolved/--unresolved допустимы только с random")
	}
	return ref, filters, resolved, nil
}

// --- helpers --------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
