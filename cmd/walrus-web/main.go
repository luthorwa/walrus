// Command walrus-web - HTTP/WebSocket-интерфейс поверх того же движка, что и
// CLI walrus. Порт по умолчанию слушает только loopback: у сервера нет
// аутентификации, и любой, кто дотянется до порта, может ломать стенд.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/store"
)

type config struct {
	Addr         string
	ScenariosDir string
	StateDB      string
	DBHost       string
	StaticDir    string
	// Shell — оболочка диагностических вкладок. Пусто = bash, затем /bin/sh.
	Shell string
	Nodes map[string]int
	// Forward — TCP-пробросы "listen=target" из WALRUS_WEB_FORWARD.
	// Нужны контейнеру: порты стенда опубликованы только на loopback хоста.
	Forward []forwardSpec
}

func main() {
	cfg, err := parseConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "walrus-web: %v\n", err)
		os.Exit(1)
	}
	if err := run(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "walrus-web: %v\n", err)
		os.Exit(1)
	}
}

func parseConfig() (config, error) {
	var cfg config
	var nodeSpecs []string

	flag.StringVar(&cfg.Addr, "addr", envOrDefault("WALRUS_WEB_ADDR", "127.0.0.1:8080"),
		"адрес HTTP-сервера")
	flag.StringVar(&cfg.ScenariosDir, "scenarios-dir", envOrDefault("WALRUS_SCENARIOS_DIR", "scenarios"),
		"каталог со сценариями")
	flag.StringVar(&cfg.StateDB, "state-db", envOrDefault("WALRUS_STATE_DB", ""),
		"путь к SQLite с состоянием (по умолчанию ~/.walrus/state.db)")
	flag.StringVar(&cfg.DBHost, "db-host", envOrDefault("WALRUS_DB_HOST", ""),
		"хост портов PostgreSQL (localhost; в контейнере — через WALRUS_WEB_FORWARD)")
	flag.StringVar(&cfg.StaticDir, "static-dir", envOrDefault("WALRUS_WEB_STATIC_DIR", "cmd/walrus-web/web"),
		"каталог со статикой (index.html и vendor/xterm)")
	flag.StringVar(&cfg.Shell, "shell", envOrDefault("WALRUS_SHELL", ""),
		"оболочка диагностических вкладок (по умолчанию bash, затем /bin/sh)")
	flag.Func("node", "переопределение узла name=port (можно несколько раз)", func(s string) error {
		nodeSpecs = append(nodeSpecs, s)
		return nil
	})
	forwardSpecs := flag.String("forward", envOrDefault("WALRUS_WEB_FORWARD", ""),
		"TCP-пробросы listen=target через запятую (в контейнере: 127.0.0.1:5432=pg1:5432,...)")
	flag.Parse()

	nodes, err := runner.ParseNodeOverrides(nodeSpecs)
	if err != nil {
		return config{}, err
	}
	cfg.Nodes = nodes

	forwards, err := parseForwards(*forwardSpecs)
	if err != nil {
		return config{}, err
	}
	cfg.Forward = forwards
	return cfg, nil
}

func run(cfg config) error {
	st, err := store.Open(cfg.StateDB)
	if err != nil {
		return err
	}
	defer st.Close()

	client, err := docker.NewClient()
	if err != nil {
		return err
	}
	defer client.Close()

	// Пробросы поднимаем до сервера: без них в контейнере не работают SQL-шаги.
	fwd := newForwarder(cfg.Forward)
	if err := fwd.Start(); err != nil {
		return err
	}
	defer fwd.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := newServer(cfg, st, client)
	srv.setBaseContext(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("walrus-web: слушаю http://%s (сценарии: %s)", cfg.Addr, cfg.ScenariosDir)

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)

	// Закрываем stdin активного прогона: Prompter получит EOF и выполнит
	// штатное восстановление стенда вместо того, чтобы висеть до SIGKILL.
	srv.runs.StopUsedAtShutdown()
	srv.terms.CloseAll()
	waitForRuns(srv.runs, 35*time.Second)
	return nil
}

func waitForRuns(runs *runManager, timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		runs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		log.Printf("walrus-web: прогон не завершился за %s", timeout)
	}
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
