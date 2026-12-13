package runner

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
)

// Экспортируемая обёртка нужна CLI и вебу: проверяем, что она не теряет
// sentinel-ошибку, по которой main отличает плохой --node от прочих сбоев.
func TestParseNodeOverridesWrapper(t *testing.T) {
	nodes, err := ParseNodeOverrides([]string{"walrus-pg1=15432"})
	if err != nil {
		t.Fatalf("ParseNodeOverrides: %v", err)
	}
	if nodes["walrus-pg1"] != 15432 {
		t.Fatalf("переопределение не применилось: %d", nodes["walrus-pg1"])
	}

	if _, err := ParseNodeOverrides([]string{"broken"}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("ошибка = %v, ожидался ErrNodeNotFound", err)
	}
}

func TestParseNodeOverrides_Default(t *testing.T) {
	nodes, err := parseNodeOverrides(nil)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	for name, port := range DefaultNodes {
		if nodes[name] != port {
			t.Fatalf("узел %s: получено %d, ожидалось %d", name, nodes[name], port)
		}
	}
}

func TestParseNodeOverrides_Override(t *testing.T) {
	nodes, err := parseNodeOverrides([]string{"walrus-pg2=6000", "custom-node=7000"})
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if nodes["walrus-pg2"] != 6000 {
		t.Fatalf("переопределение не применилось: %d", nodes["walrus-pg2"])
	}
	if nodes["custom-node"] != 7000 {
		t.Fatalf("новый узел не добавлен: %d", nodes["custom-node"])
	}
}

func TestParseNodeOverrides_Invalid(t *testing.T) {
	cases := []string{"", "walrus-pg1", "walrus-pg1=", "=5432", "walrus-pg1=abc", "walrus-pg1=0", "walrus-pg1=70000"}
	for _, spec := range cases {
		if _, err := parseNodeOverrides([]string{spec}); err == nil {
			t.Fatalf("спека %q должна была дать ошибку", spec)
		}
	}
}

func TestDSNFor_KnownNode(t *testing.T) {
	nodes, err := parseNodeOverrides(nil)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	dsn, err := dsnFor("", nodes, "walrus-pg2")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	for _, want := range []string{"postgres://", "localhost:5433", "sslmode=disable"} {
		if !strings.Contains(dsn, want) {
			t.Fatalf("в DSN %q нет %q", dsn, want)
		}
	}
}

func TestDSNFor_CustomHost(t *testing.T) {
	nodes, _ := parseNodeOverrides(nil)
	dsn, err := dsnFor("host.docker.internal", nodes, "walrus-pg1")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !strings.Contains(dsn, "host.docker.internal:5432") {
		t.Fatalf("кастомный хост не попал в DSN: %q", dsn)
	}
}

func TestDSNFor_UnknownNode(t *testing.T) {
	nodes, _ := parseNodeOverrides(nil)
	if _, err := dsnFor("", nodes, "walrus-pg9"); err == nil {
		t.Fatal("ожидалась ошибка для неизвестного узла")
	}
}

func TestNodeNames_Sorted(t *testing.T) {
	nodes, _ := parseNodeOverrides(nil)
	names := nodeNames(nodes)
	if len(names) != len(nodes) {
		t.Fatalf("получено %d имён, ожидалось %d", len(names), len(nodes))
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Fatalf("порядок не отсортирован: %v", names)
		}
	}
}

func TestRecheckTimeout_FromTimeout(t *testing.T) {
	sc := &scenario.Scenario{Detect: []scenario.Detect{
		{PollInterval: 2 * time.Second, Timeout: 45 * time.Second},
	}}
	if got := recheckTimeout(sc); got != 45*time.Second {
		t.Fatalf("получено %s, ожидалось 45s", got)
	}
}

func TestRecheckTimeout_FromPollInterval(t *testing.T) {
	// Timeout=0 значит "без предела" - брать его нельзя, работает PollInterval*5.
	sc := &scenario.Scenario{Detect: []scenario.Detect{
		{PollInterval: 2 * time.Second},
	}}
	if got := recheckTimeout(sc); got != 10*time.Second {
		t.Fatalf("получено %s, ожидалось 10s", got)
	}
}

func TestRecheckTimeout_MaxAcrossDetects(t *testing.T) {
	sc := &scenario.Scenario{Detect: []scenario.Detect{
		{PollInterval: time.Second, Timeout: 3 * time.Second},
		{PollInterval: 2 * time.Second},
	}}
	if got := recheckTimeout(sc); got != 10*time.Second {
		t.Fatalf("получено %s, ожидалось 10s", got)
	}
}

func TestRecheckTimeout_Fallback(t *testing.T) {
	if got := recheckTimeout(nil); got != fallbackRecheckTimeout {
		t.Fatalf("nil: получено %s", got)
	}
	sc := &scenario.Scenario{Detect: []scenario.Detect{{}}}
	if got := recheckTimeout(sc); got != fallbackRecheckTimeout {
		t.Fatalf("detect без таймаутов: получено %s", got)
	}
}

func TestIsRoleTarget(t *testing.T) {
	for _, target := range []string{roleNamePrimary, roleNameReplica, roleNamePgbouncer} {
		if !isRoleTarget(target) {
			t.Fatalf("%q должна считаться ролью", target)
		}
	}
	if isRoleTarget("walrus-pg1") {
		t.Fatal("имя контейнера не должно считаться ролью")
	}
}

// PgBouncer - отдельный псевдо-узел: SQL через localhost:6432, shell в
// контейнер walrus-pgbouncer. Он не должен попадать в перебор primary/replica.
func TestPgbouncerTargetResolution(t *testing.T) {
	nodes, err := parseNodeOverrides(nil)
	if err != nil {
		t.Fatalf("parseNodeOverrides: %v", err)
	}
	if _, ok := nodes[pgbouncerContainerName]; ok {
		t.Fatal("pgbouncer не должен входить в карту PostgreSQL-узлов")
	}

	a := newDockerAdapter(nil, nodes, "", nil)
	name, err := a.Resolve(context.Background(), roleNamePgbouncer)
	if err != nil {
		t.Fatalf("Resolve(pgbouncer): %v", err)
	}
	if name != pgbouncerContainerName {
		t.Fatalf("Resolve(pgbouncer) = %q, ожидалось %q", name, pgbouncerContainerName)
	}

	dsn, err := dsnFor("", nodes, name)
	if err != nil {
		t.Fatalf("dsnFor(pgbouncer): %v", err)
	}
	if !strings.Contains(dsn, "localhost:6432") {
		t.Fatalf("DSN pgbouncer = %q, ожидался localhost:6432", dsn)
	}
}

// DCS-узлы не входят в Patroni-кластер, но shell-шаги должны принимать их
// явные имена контейнеров.
func TestDCSTargetResolution(t *testing.T) {
	nodes, err := parseNodeOverrides(nil)
	if err != nil {
		t.Fatalf("parseNodeOverrides: %v", err)
	}
	a := newDockerAdapter(nil, nodes, "", nil)
	for _, name := range []string{"walrus-dcs1", "walrus-dcs2", "walrus-dcs3", "walrus-haproxy"} {
		got, err := a.Resolve(context.Background(), name)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", name, err)
		}
		if got != name {
			t.Fatalf("Resolve(%s) = %q", name, got)
		}
	}
	if _, ok := nodes["walrus-dcs1"]; ok {
		t.Fatal("dcs не должен входить в карту PostgreSQL-узлов")
	}
	if _, ok := nodes["walrus-haproxy"]; ok {
		t.Fatal("haproxy не должен входить в карту PostgreSQL-узлов")
	}
}

func TestPrompter_DefaultsOnEmpty(t *testing.T) {
	p := NewPrompter(strings.NewReader("\n"), io.Discard)
	got, err := p.AskYesNo("продолжить?", true)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !got {
		t.Fatal("пустой ввод должен дать значение по умолчанию true")
	}
}

func TestPrompter_AskEOF(t *testing.T) {
	p := NewPrompter(strings.NewReader(""), io.Discard)
	if _, err := p.Ask("> "); err != io.EOF {
		t.Fatalf("получено %v, ожидался io.EOF", err)
	}
}

func TestFormatSeconds(t *testing.T) {
	cases := map[int]string{0: "0s", 5: "5s", 90: "1m30s"}
	for in, want := range cases {
		if got := formatSeconds(in); got != want {
			t.Fatalf("%d: получено %q, ожидалось %q", in, got, want)
		}
	}
}
