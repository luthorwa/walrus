package main

import (
	"flag"
	"io"
	"os"
	"testing"
)

// withFlags подменяет глобальный flag.CommandLine и os.Args на время подтеста,
// чтобы parseConfig не видел -test.* флаги go test и не менял окружение других
// тестов пакета.
func withFlags(t *testing.T, args ...string) {
	t.Helper()
	oldCmd := flag.CommandLine
	oldArgs := os.Args
	flag.CommandLine = flag.NewFlagSet("walrus-web-test", flag.ContinueOnError)
	flag.CommandLine.SetOutput(io.Discard)
	os.Args = append([]string{"walrus-web"}, args...)
	t.Cleanup(func() {
		flag.CommandLine = oldCmd
		os.Args = oldArgs
	})
}

func clearWebEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"WALRUS_WEB_ADDR",
		"WALRUS_SCENARIOS_DIR",
		"WALRUS_STATE_DB",
		"WALRUS_DB_HOST",
		"WALRUS_WEB_STATIC_DIR",
	} {
		t.Setenv(key, "")
	}
}

func TestParseConfigDefaults(t *testing.T) {
	clearWebEnv(t)
	withFlags(t)

	cfg, err := parseConfig()
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Addr != "127.0.0.1:8080" {
		t.Fatalf("Addr = %q, ожидался loopback-порт", cfg.Addr)
	}
	if cfg.ScenariosDir != "scenarios" || cfg.StaticDir != "cmd/walrus-web/web" {
		t.Fatalf("каталоги по умолчанию: %+v", cfg)
	}
	if cfg.StateDB != "" || cfg.DBHost != "" {
		t.Fatalf("пустые значения по умолчанию не сохранились: %+v", cfg)
	}
	if len(cfg.Nodes) != len(runnerDefaultNodesForTest) {
		t.Fatalf("узлы по умолчанию: %+v", cfg.Nodes)
	}
	if cfg.Nodes["walrus-pg2"] != 5433 {
		t.Fatalf("порт walrus-pg2 = %d, ожидался 5433", cfg.Nodes["walrus-pg2"])
	}
}

func TestParseConfigFlagsOverrideEnv(t *testing.T) {
	clearWebEnv(t)
	t.Setenv("WALRUS_WEB_ADDR", "127.0.0.1:9999")
	t.Setenv("WALRUS_SCENARIOS_DIR", "/env/scenarios")
	withFlags(t,
		"-addr", "127.0.0.1:7777",
		"-scenarios-dir", "/flags/scenarios",
		"-state-db", "/tmp/state.db",
		"-node", "walrus-pg1=15432",
		"-node", "extra=16000",
	)

	cfg, err := parseConfig()
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Addr != "127.0.0.1:7777" {
		t.Fatalf("флаг -addr не перебил env: %q", cfg.Addr)
	}
	if cfg.ScenariosDir != "/flags/scenarios" {
		t.Fatalf("флаг -scenarios-dir не перебил env: %q", cfg.ScenariosDir)
	}
	if cfg.StateDB != "/tmp/state.db" {
		t.Fatalf("StateDB = %q", cfg.StateDB)
	}
	if cfg.Nodes["walrus-pg1"] != 15432 || cfg.Nodes["extra"] != 16000 {
		t.Fatalf("переопределения узлов потерялись: %+v", cfg.Nodes)
	}
}

func TestParseConfigInvalidNode(t *testing.T) {
	clearWebEnv(t)
	withFlags(t, "-node", "broken")

	if _, err := parseConfig(); err == nil {
		t.Fatal("некорректный --node должен давать ошибку")
	}
}

func TestEnvOrDefault(t *testing.T) {
	t.Setenv("WALRUS_TEST_VALUE", "  custom  ")
	if got := envOrDefault("WALRUS_TEST_VALUE", "fallback"); got != "custom" {
		t.Fatalf("envOrDefault = %q, ожидалось custom", got)
	}

	t.Setenv("WALRUS_TEST_VALUE", "   ")
	if got := envOrDefault("WALRUS_TEST_VALUE", "fallback"); got != "fallback" {
		t.Fatalf("пустое значение дало %q, ожидался fallback", got)
	}
}

// runnerDefaultNodesForTest дублирует список из internal/runner только по
// количеству: сам пакет main не должен зависеть от неэкспортированных карт.
var runnerDefaultNodesForTest = map[string]int{
	"walrus-pg1": 5432,
	"walrus-pg2": 5433,
	"walrus-pg3": 5434,
}
