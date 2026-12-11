package cli

import (
	"strings"
	"testing"
)

func TestResolveStandNode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"pg1", "walrus-pg1"},
		{"PG2", "walrus-pg2"},
		{" pg3 ", "walrus-pg3"},
		{"dcs1", "walrus-dcs1"},
		{"haproxy", "walrus-haproxy"},
		{"pgbouncer", "walrus-pgbouncer"},
		{"web", "walrus-web"},
		{"walrus-pg1", "walrus-pg1"},
		{"walrus-custom", "walrus-custom"},
	}
	for _, tc := range cases {
		got, err := resolveStandNode(tc.in)
		if err != nil {
			t.Fatalf("resolveStandNode(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("resolveStandNode(%q) = %q, ожидалось %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveStandNodeUnknown(t *testing.T) {
	if _, err := resolveStandNode("pg9"); err == nil {
		t.Fatal("ожидалась ошибка для неизвестного узла")
	} else if !strings.Contains(err.Error(), "pg1") {
		t.Fatalf("в ошибке нет списка узлов: %v", err)
	}
	if _, err := resolveStandNode("   "); err == nil {
		t.Fatal("ожидалась ошибка для пустого узла")
	}
}

func TestConnectArgs(t *testing.T) {
	tty := connectArgs("walrus-pg1", true, nil)
	wantTTY := []string{"exec", "-it", "walrus-pg1", "bash"}
	if strings.Join(tty, " ") != strings.Join(wantTTY, " ") {
		t.Fatalf("connectArgs(tty) = %v, ожидалось %v", tty, wantTTY)
	}

	pipe := connectArgs("walrus-pg1", false, []string{"psql", "-U", "postgres"})
	wantPipe := []string{"exec", "-i", "walrus-pg1", "psql", "-U", "postgres"}
	if strings.Join(pipe, " ") != strings.Join(wantPipe, " ") {
		t.Fatalf("connectArgs(pipe) = %v, ожидалось %v", pipe, wantPipe)
	}
}

func TestConnectCommandRejectsUnknownNode(t *testing.T) {
	cmd := newConnectCommand(&rootOptions{})
	cmd.SetArgs([]string{"pg9"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("ожидалась ошибка для неизвестного узла")
	}
}
