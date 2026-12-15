package stand

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/store"
	"github.com/luthorwa/walrus/internal/termtext"
)

const (
	defaultWaitTimeout  = 5 * time.Minute
	defaultPollInterval = 2 * time.Second
	defaultWebURL       = "http://127.0.0.1:8080"
)

// Переменная, а не константа: тесты могут отключить поиск Docker Desktop
// в стандартном месте на macOS.
var macDockerDesktopPath = "/Applications/Docker.app/Contents/Resources/bin/docker"

type StartOptions struct {
	Build bool
	Pull  bool
}

// Manager выполняет операции со стендом. Экспортированные поля-функции
// позволяют подменять Docker, health и Web в юнит-тестах.
type Manager struct {
	ProjectDir   string
	StateDB      string
	Out          io.Writer
	WebURL       string
	WaitTimeout  time.Duration
	PollInterval time.Duration

	Runner     CommandRunner
	LookupPath func(string) (string, error)
	HealthFunc func(context.Context) (runner.Health, error)
	HTTPClient *http.Client
	HomeDir    func() (string, error)
}

func (m *Manager) runner() CommandRunner {
	if m.Runner != nil {
		return m.Runner
	}
	return OSCommandRunner{}
}
func (m *Manager) lookupPath(name string) (string, error) {
	if m.LookupPath != nil {
		return m.LookupPath(name)
	}
	return exec.LookPath(name)
}

// dockerCommand ищет docker в PATH, а на macOS — ещё и в стандартном месте
// Docker Desktop: приложение ставит CLI туда, но не всегда добавляет в PATH.
func (m *Manager) dockerCommand() (string, error) {
	if _, err := m.lookupPath("docker"); err == nil {
		return "docker", nil
	}
	if runtime.GOOS == "darwin" && macDockerDesktopPath != "" {
		if st, err := os.Stat(macDockerDesktopPath); err == nil && !st.IsDir() {
			ensurePathDir(filepath.Dir(macDockerDesktopPath))
			return macDockerDesktopPath, nil
		}
	}
	return "", fmt.Errorf("%w: установите Docker Desktop или Docker Engine", ErrDockerCLI)
}

func ensurePathDir(dir string) {
	cur := os.Getenv("PATH")
	for _, p := range filepath.SplitList(cur) {
		if p == dir {
			return
		}
	}
	_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+cur)
}
func (m *Manager) out() io.Writer {
	if m.Out != nil {
		return m.Out
	}
	return io.Discard
}
func (m *Manager) webURL() string {
	if v := strings.TrimSpace(m.WebURL); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultWebURL
}
func (m *Manager) waitTimeout() time.Duration {
	if m.WaitTimeout > 0 {
		return m.WaitTimeout
	}
	return defaultWaitTimeout
}
func (m *Manager) pollInterval() time.Duration {
	if m.PollInterval > 0 {
		return m.PollInterval
	}
	return defaultPollInterval
}
func (m *Manager) httpClient() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return &http.Client{Timeout: 2 * time.Second}
}
func (m *Manager) homeDir() (string, error) {
	if m.HomeDir != nil {
		return m.HomeDir()
	}
	return os.UserHomeDir()
}
func (m *Manager) health(ctx context.Context) (runner.Health, error) {
	if m.HealthFunc != nil {
		return m.HealthFunc(ctx)
	}
	client, err := docker.NewClient()
	if err != nil {
		return runner.Health{}, err
	}
	defer client.Close()
	if err := client.Ping(ctx); err != nil {
		return runner.Health{}, err
	}
	return runner.ClusterHealth(ctx, client)
}

// EnsureProject находит каталог с docker-compose.yml: явный/переменная
// окружения, текущий репозиторий, каталог рядом с бинарником, либо
// разворачивает встроенные ассеты в ~/.walrus/stand/<hash>.
func (m *Manager) EnsureProject() (string, error) {
	checkExplicit := func(p, source string) (string, error) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", fmt.Errorf("%s: %w", source, err)
		}
		if !hasComposeFile(abs) {
			return "", fmt.Errorf("%s не содержит docker-compose.yml: %s", source, abs)
		}
		return abs, nil
	}
	if p := strings.TrimSpace(m.ProjectDir); p != "" {
		return checkExplicit(p, "каталог проекта")
	}
	if p := strings.TrimSpace(os.Getenv("WALRUS_PROJECT_DIR")); p != "" {
		return checkExplicit(p, "WALRUS_PROJECT_DIR")
	}
	if cwd, err := os.Getwd(); err == nil && hasComposeFile(cwd) {
		return filepath.Abs(cwd)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		for _, cand := range []string{
			exeDir,
			filepath.Join(exeDir, "..", "share", "walrus", "stand"),
			filepath.Join(exeDir, "..", "share", "walrus"),
		} {
			if hasComposeFile(cand) {
				return filepath.Abs(cand)
			}
		}
	}
	return extractEmbedded(m.homeDir)
}

func (m *Manager) checkDocker(ctx context.Context) (string, error) {
	cmd, err := m.dockerCommand()
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stdout, stderr, err := m.runner().Capture(cctx, "", cmd, "info", "--format", "{{.ServerVersion}}")
	if err != nil {
		combined := strings.ToLower(stdout + " " + stderr + " " + err.Error())
		if strings.Contains(combined, "permission denied") {
			return "", fmt.Errorf("%w: нет доступа к Docker-сокету; на Linux добавьте пользователя в группу docker", ErrDockerUnavailable)
		}
		return "", fmt.Errorf("%w: %s и повторите: %v",
			ErrDockerUnavailable, docker.DockerStartHint(), err)
	}
	return strings.TrimSpace(stdout), nil
}

func (m *Manager) checkCompose(ctx context.Context) error {
	cmd, err := m.dockerCommand()
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, stderr, err := m.runner().Capture(cctx, "", cmd, "compose", "version")
	if err != nil {
		return fmt.Errorf("%w: установите плагин docker compose (%s): %v",
			ErrComposeUnavailable, strings.TrimSpace(stderr), err)
	}
	return nil
}

// Preflight проверяет наличие Docker CLI, доступность демона и compose plugin.
func (m *Manager) Preflight(ctx context.Context) error {
	if _, err := m.checkDocker(ctx); err != nil {
		return err
	}
	return m.checkCompose(ctx)
}

func (m *Manager) composeArgs(dir string, args ...string) []string {
	argv := []string{"compose", "-f", filepath.Join(dir, "docker-compose.yml"), "--project-directory", dir}
	return append(argv, args...)
}

func (m *Manager) compose(ctx context.Context, dir string, stdout io.Writer, args ...string) error {
	if stdout == nil {
		stdout = io.Discard
	}
	cmd, err := m.dockerCommand()
	if err != nil {
		return err
	}
	if err := m.runner().Run(ctx, dir, stdout, stdout, cmd, m.composeArgs(dir, args...)...); err != nil {
		return fmt.Errorf("docker compose %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (m *Manager) composeCapture(ctx context.Context, dir string, args ...string) (string, string, error) {
	cmd, err := m.dockerCommand()
	if err != nil {
		return "", "", err
	}
	return m.runner().Capture(ctx, dir, cmd, m.composeArgs(dir, args...)...)
}

// WAIT timeout в секундах для compose --wait.
func (m *Manager) composeWaitTimeout() string {
	sec := int(m.waitTimeout().Seconds())
	if sec <= 0 {
		sec = 300
	}
	return strconv.Itoa(sec)
}

func (m *Manager) hasActiveSession() bool {
	st, err := store.Open(m.StateDB)
	if err != nil {
		return false
	}
	defer st.Close()
	active, err := st.GetActiveSession()
	return err == nil && active != nil
}

func (m *Manager) checkWeb(ctx context.Context) (bool, error) {
	url := m.webURL() + "/api/run/status"
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK, nil
}

func healthReady(h runner.Health) bool {
	return h.Healthy && h.Etcd.Total > 0 && h.Etcd.Healthy == h.Etcd.Total
}

// WaitReady ждёт готовности стенда. В строгом режиме (обычный старт/сброс)
// требуется здоровый Patroni-кластер и etcd; при активной сессии сценария
// стенд может быть намеренно сломан, поэтому достаточно ответившего web.
func (m *Manager) WaitReady(ctx context.Context, strict bool) error {
	timeout := m.waitTimeout()
	wctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	interval := m.pollInterval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var last string
	for {
		webOK, webErr := m.checkWeb(wctx)
		clusterOK := true
		if strict {
			h, herr := m.health(wctx)
			switch {
			case herr != nil:
				clusterOK = false
				last = "cluster: " + herr.Error()
			case !healthReady(h):
				clusterOK = false
				last = fmt.Sprintf("cluster: healthy=%v nodes=%d etcd=%d/%d",
					h.Healthy, len(h.Nodes), h.Etcd.Healthy, h.Etcd.Total)
			}
		}
		if !webOK {
			if webErr != nil {
				last = "web: " + webErr.Error()
			} else {
				last = "web ещё не отвечает"
			}
		}
		if webOK && clusterOK {
			return nil
		}
		select {
		case <-wctx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if last == "" {
				last = "неизвестно"
			}
			return fmt.Errorf("стенд не стал готов за %s: %s", timeout, last)
		case <-ticker.C:
		}
	}
}

// Start проверяет Docker, при необходимости собирает/загружает образы,
// поднимает compose-проект и ждёт готовности.
func (m *Manager) Start(ctx context.Context, opts StartOptions) error {
	out := m.out()
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	dir, err := m.EnsureProject()
	if err != nil {
		return err
	}

	// Отпечаток версии и compose: если он совпал с прошлым запуском, стенд
	// можно не трогать. Если нет — это обновление бинарника или правка
	// compose, поэтому образы и контейнеры нужно обновить, даже если старые
	// ещё healthy.
	fp := projectFingerprint(dir)
	sameRelease := fp != "" && readAppliedFingerprint(dir) == fp

	if !opts.Build && !opts.Pull && sameRelease && m.alreadyReady(ctx, dir) {
		fmt.Fprintf(out, "Стенд уже запущен и здоров.\nВеб-интерфейс: %s\n",
			termtext.Link(m.webURL(), termtext.ColorEnabled(out)))
		return nil
	}

	// Открываем state.db до `compose up`: на Linux веб-контейнер работает от
	// root, и если базу создаст он, файл (и -wal/-shm) останется root-owned, а
	// CLI на хосте не сможет писать. Пусть первый файл создаёт пользователь.
	strict := !m.hasActiveSession()

	if err := m.ensureImages(ctx, dir, opts, sameRelease); err != nil {
		return err
	}
	fmt.Fprintln(out, "Запуск стенда...")
	waitSec := m.composeWaitTimeout()
	if err := m.compose(ctx, dir, out,
		"up", "-d", "--wait", "--wait-timeout", waitSec); err != nil {
		return err
	}
	if err := m.WaitReady(ctx, strict); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nСтенд готов.\nВеб-интерфейс: %s\nСценарии: walrus list; запуск: walrus run <id|title|random>\n",
		termtext.Link(m.webURL(), termtext.ColorEnabled(out)))
	return nil
}

// ensureImages гарантирует, что локальные образы соответствуют текущей
// версии/compose. sameRelease=false означает, что бинарник обновили или
// compose изменился: локальные образы с тем же тегом (:latest) могут быть от
// прошлой версии, поэтому их нужно обновить через pull.
func (m *Manager) ensureImages(ctx context.Context, dir string, opts StartOptions, sameRelease bool) error {
	out := m.out()
	if opts.Build {
		fmt.Fprintln(out, "Сборка образов стенда...")
		if err := m.compose(ctx, dir, out, "build"); err != nil {
			return err
		}
		_ = markApplied(dir)
		return nil
	}
	if opts.Pull {
		fmt.Fprintln(out, "Загрузка образов стенда...")
		if err := m.compose(ctx, dir, out, "pull"); err != nil {
			return err
		}
		_ = markApplied(dir)
		return nil
	}
	raw, _, err := m.composeCapture(ctx, dir, "config", "--images")
	if err != nil {
		return nil // пусть up сам сообщит понятную ошибку конфигурации
	}
	cmd, err := m.dockerCommand()
	if err != nil {
		return err
	}
	missing := false
	for _, img := range strings.Fields(raw) {
		if _, _, ierr := m.runner().Capture(ctx, "", cmd, "image", "inspect", img); ierr != nil {
			missing = true
			break
		}
	}
	if !missing && sameRelease {
		return nil
	}
	if missing {
		fmt.Fprintln(out, "Образы стенда не найдены, загружаю готовые...")
	} else {
		fmt.Fprintln(out, "Обновляю образы стенда...")
	}
	if err := m.compose(ctx, dir, out, "pull"); err != nil {
		if !missing {
			// Локальные образы уже есть: после обновления бинарника офлайн
			// лучше поднять стенд на них, чем собирать всё заново. Маркер не
			// обновляем, чтобы следующий start повторил попытку pull.
			fmt.Fprintf(out, "Не удалось обновить образы (%v), использую локальные.\n", err)
			return nil
		}
		fmt.Fprintln(out, "Готовые образы недоступны, собираю локально...")
		if err := m.compose(ctx, dir, out, "build"); err != nil {
			return err
		}
	}
	_ = markApplied(dir)
	return nil
}

// alreadyReady проверяет, что все контейнеры запущены/healthy, кластер здоров
// и веб отвечает — тогда start не дёргает compose повторно.
func (m *Manager) alreadyReady(ctx context.Context, dir string) bool {
	st, err := m.Status(ctx)
	if err != nil || !st.DockerAvailable {
		return false
	}
	return st.Healthy
}

// Stop останавливает контейнеры, сохраняя volume'ы и данные пользователя.
func (m *Manager) Stop(ctx context.Context) error {
	out := m.out()
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	dir, err := m.EnsureProject()
	if err != nil {
		return err
	}
	if err := m.compose(ctx, dir, out, "stop", "-t", "45"); err != nil {
		return err
	}
	fmt.Fprintln(out, "\nСтенд остановлен. Данные стенда и история пользователя сохранены.")
	return nil
}

// Restart выполняет stop + start без пересборки образов.
func (m *Manager) Restart(ctx context.Context) error {
	if err := m.Stop(ctx); err != nil {
		return err
	}
	return m.Start(ctx, StartOptions{})
}

// Reset полностью пересоздаёт стенд с удалением volume'ов и ждёт готовности.
func (m *Manager) Reset(ctx context.Context) error {
	out := m.out()
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	dir, err := m.EnsureProject()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Полный сброс стенда (volume'ы будут удалены)...")
	if err := m.compose(ctx, dir, out, "down", "-v"); err != nil {
		return err
	}
	fp := projectFingerprint(dir)
	sameRelease := fp != "" && readAppliedFingerprint(dir) == fp
	if err := m.ensureImages(ctx, dir, StartOptions{}, sameRelease); err != nil {
		return err
	}
	waitSec := m.composeWaitTimeout()
	if err := m.compose(ctx, dir, out,
		"up", "-d", "--wait", "--wait-timeout", waitSec); err != nil {
		return err
	}
	_ = markApplied(dir)
	if err := m.WaitReady(ctx, true); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nСтенд пересоздан.\nВеб-интерфейс: %s\n",
		termtext.Link(m.webURL(), termtext.ColorEnabled(out)))
	return nil
}
