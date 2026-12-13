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
		{"etcd", "walrus-dcs1"},
		{"patroni", "walrus-pg1"},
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
	tty := connectArgs("walrus-pg1", true, "", nil, []string{"bash"})
	wantTTY := []string{"exec", "-it", "walrus-pg1", "bash"}
	if strings.Join(tty, " ") != strings.Join(wantTTY, " ") {
		t.Fatalf("connectArgs(tty) = %v, ожидалось %v", tty, wantTTY)
	}

	pipe := connectArgs("walrus-pg1", false, "", nil, []string{"psql", "-U", "postgres"})
	wantPipe := []string{"exec", "-i", "walrus-pg1", "psql", "-U", "postgres"}
	if strings.Join(pipe, " ") != strings.Join(wantPipe, " ") {
		t.Fatalf("connectArgs(pipe) = %v, ожидалось %v", pipe, wantPipe)
	}
}

func TestConnectPgBouncerAdminConsole(t *testing.T) {
	command := connectCommand("pgbouncer", pgbouncerContainer, false)
	joined := strings.Join(command, " ")
	for _, want := range []string{"psql", "-p 6432", "-U walrus_admin", "-d pgbouncer", "-P expanded=auto"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("connectCommand(pgbouncer) = %q, нет %q", joined, want)
		}
	}

	env := connectEnv(pgbouncerContainer)
	if len(env) != 2 || env[0] != "PGPASSWORD="+pgbouncerAdminPassword || env[1] != "PSQL_PAGER=cat" {
		t.Fatalf("connectEnv(pgbouncer) = %v", env)
	}

	args := connectArgs(pgbouncerContainer, false, connectWorkdir(pgbouncerContainer), env, command)
	wantPrefix := "exec -i -w /etc/pgbouncer -e PGPASSWORD=walrus_admin -e PSQL_PAGER=cat walrus-pgbouncer psql"
	if !strings.HasPrefix(strings.Join(args, " "), wantPrefix) {
		t.Fatalf("connectArgs(pgbouncer) = %v, ожидался префикс %q", args, wantPrefix)
	}
}

func TestConnectEtcdClusterView(t *testing.T) {
	container, env, command, err := connectInvocation("etcd", nil)
	if err != nil {
		t.Fatalf("connectInvocation(etcd): %v", err)
	}
	if container != dcs1Container {
		t.Fatalf("контейнер etcd = %q, ожидался %q", container, dcs1Container)
	}
	if env != nil {
		t.Fatalf("env etcd = %v, ожидался nil", env)
	}

	joined := strings.Join(command, " ")
	for _, want := range []string{
		"etcdctl",
		"http://dcs1:2379,http://dcs2:2379,http://dcs3:2379",
		"--command-timeout=3s",
		"endpoint status",
		"cut -d, -f1,3,5-9",
		"IS_LEADER",
		"exec bash",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("команда etcd = %q, нет %q", joined, want)
		}
	}
}

func TestConnectExplicitCommandWins(t *testing.T) {
	container, env, command, err := connectInvocation("pgbouncer", []string{"bash"})
	if err != nil {
		t.Fatalf("connectInvocation(pgbouncer, bash): %v", err)
	}
	if container != pgbouncerContainer || strings.Join(command, " ") != "bash" {
		t.Fatalf("container=%q command=%v, ожидались %q и bash", container, command, pgbouncerContainer)
	}
	if len(env) == 0 {
		t.Fatal("для pgbouncer PGPASSWORD должен передаваться и с явной командой")
	}

	container, env, command, err = connectInvocation("etcd", []string{"bash"})
	if err != nil {
		t.Fatalf("connectInvocation(etcd, bash): %v", err)
	}
	if container != dcs1Container || strings.Join(command, " ") != "bash" || env != nil {
		t.Fatalf("etcd -- bash: container=%q command=%v env=%v", container, command, env)
	}

	if env := connectEnv("walrus-pg1"); env != nil {
		t.Fatalf("connectEnv(pg1) = %v, ожидался nil", env)
	}
	if command := connectCommand("pg1", "walrus-pg1", false); strings.Join(command, " ") != "bash" {
		t.Fatalf("connectCommand(pg1) = %v, ожидался bash", command)
	}
}

func TestConnectEtcdLeaderHint(t *testing.T) {
	command := connectCommand("etcd", "walrus-dcs3", true)
	joined := strings.Join(command, " ")
	if !strings.Contains(joined, "Сейчас подключен к dcs3 (лидер etcd).") {
		t.Fatalf("команда etcd без подсказки о лидере: %q", joined)
	}

	fallback := connectCommand("etcd", dcs1Container, false)
	if !strings.Contains(strings.Join(fallback, " "), "Сейчас подключен к dcs1 (лидер etcd не определён).") {
		t.Fatalf("команда etcd без fallback-подсказки: %v", fallback)
	}
}

func TestConnectPatroniClusterView(t *testing.T) {
	container, env, command, err := connectInvocation("patroni", nil)
	if err != nil {
		t.Fatalf("connectInvocation(patroni): %v", err)
	}
	if container != "walrus-pg1" {
		t.Fatalf("контейнер patroni = %q, ожидался walrus-pg1", container)
	}
	if env != nil {
		t.Fatalf("env patroni = %v, ожидался nil", env)
	}
	joined := strings.Join(command, " ")
	for _, want := range []string{
		"patronictl list",
		"Отдельный узел: exit, затем walrus connect pg1 (pg2, pg3).",
		"Сейчас подключен к pg1 (лидер Patroni не определён).",
		"exec bash",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("команда patroni = %q, нет %q", joined, want)
		}
	}

	leader := connectCommand("patroni", "walrus-pg2", true)
	if !strings.Contains(strings.Join(leader, " "), "Сейчас подключен к pg2 (лидер Patroni).") {
		t.Fatalf("нет подсказки о лидере Patroni: %v", leader)
	}
}

func TestPatroniLeaderFromJSON(t *testing.T) {
	raw := []byte(`[
		{"Member":"pg1","Role":"Replica","State":"streaming"},
		{"Member":"pg2","Role":"Leader","State":"running"},
		{"Member":"pg3","Role":"Replica","State":"streaming"}
	]`)
	if got, ok := patroniLeaderFromJSON(raw); !ok || got != "walrus-pg2" {
		t.Fatalf("patroniLeaderFromJSON = %q, %v; ожидался walrus-pg2", got, ok)
	}
	if got, ok := patroniLeaderFromJSON([]byte(`[]`)); ok || got != "" {
		t.Fatalf("без лидера получено %q, %v", got, ok)
	}
	if got, ok := patroniLeaderFromJSON([]byte(`not json`)); ok || got != "" {
		t.Fatalf("битый JSON дал %q, %v", got, ok)
	}
}

func TestConnectHAProxyStats(t *testing.T) {
	container, env, command, err := connectInvocation("haproxy", nil)
	if err != nil {
		t.Fatalf("connectInvocation(haproxy): %v", err)
	}
	if container != "walrus-haproxy" || env != nil {
		t.Fatalf("container=%q env=%v", container, env)
	}
	joined := strings.Join(command, " ")
	for _, want := range []string{"walrus_primary", "walrus_replicas", "curl", "exec bash"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("команда haproxy = %q, нет %q", joined, want)
		}
	}
	if got := displayConnectCommand(container, connectWorkdir(container), command); got != "docker exec -it -w /etc/haproxy walrus-haproxy bash" {
		t.Fatalf("display haproxy = %q", got)
	}
}

func TestEtcdLeaderFromJSON(t *testing.T) {
	raw := []byte(`[
		{"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":3}},
		{"Endpoint":"http://dcs2:2379","Status":{"header":{"member_id":2},"leader":3}},
		{"Endpoint":"http://dcs3:2379","Status":{"header":{"member_id":3},"leader":3}}
	]`)
	if got, ok := etcdLeaderFromJSON(raw); !ok || got != "walrus-dcs3" {
		t.Fatalf("etcdLeaderFromJSON = %q, %v; ожидался walrus-dcs3", got, ok)
	}
	if got, ok := etcdLeaderFromJSON([]byte(`not json`)); ok || got != "" {
		t.Fatalf("битый JSON дал %q, %v", got, ok)
	}
	if got, ok := etcdLeaderFromJSON([]byte(`[
		{"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":0}}
	]`)); ok || got != "" {
		t.Fatalf("без лидера получено %q, %v", got, ok)
	}
}

func TestDisplayConnectCommand(t *testing.T) {
	etcd := displayConnectCommand("walrus-dcs2", connectWorkdir("walrus-dcs2"),
		[]string{"bash", "-lc", "echo 'secret'; etcdctl endpoint status; exec bash"})
	if etcd != "docker exec -it -w /var/lib/dcs walrus-dcs2 bash" {
		t.Fatalf("etcd display = %q", etcd)
	}

	pg := displayConnectCommand("walrus-pg2", connectWorkdir("walrus-pg2"),
		[]string{"psql", "-U", "postgres"})
	if pg != "docker exec -it walrus-pg2 psql -U postgres" {
		t.Fatalf("pg display = %q", pg)
	}

	pool := displayConnectCommand("walrus-pgbouncer", connectWorkdir("walrus-pgbouncer"),
		[]string{"psql", "-X", "-c", "SHOW POOLS;"})
	if strings.Contains(pool, "PGPASSWORD") || !strings.Contains(pool, "'SHOW POOLS;'") {
		t.Fatalf("pool display = %q", pool)
	}
	if !strings.Contains(pool, "-w /etc/pgbouncer") {
		t.Fatalf("pool display без рабочего каталога: %q", pool)
	}
}

func TestConnectWorkdir(t *testing.T) {
	cases := map[string]string{
		"walrus-pg1":       "",
		"walrus-dcs1":      "/var/lib/dcs",
		"walrus-dcs3":      "/var/lib/dcs",
		"walrus-pgbouncer": "/etc/pgbouncer",
		"walrus-haproxy":   "/etc/haproxy",
		"walrus-web":       "/app",
	}
	for container, want := range cases {
		if got := connectWorkdir(container); got != want {
			t.Fatalf("connectWorkdir(%s) = %q, ожидалось %q", container, got, want)
		}
	}
}

func TestConnectCommandRejectsUnknownNode(t *testing.T) {
	cmd := newConnectCommand(&rootOptions{})
	cmd.SetArgs([]string{"pg9"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("ожидалась ошибка для неизвестного узла")
	}
}
