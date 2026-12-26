package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luthorwa/walrus/internal/scenario"
)

func TestList_HeaderAndColumns(t *testing.T) {
	dir := t.TempDir()
	const content = `id: 7
title: replication-lag
description: "Репликация отстаёт"
solution: "Разбор сценария."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`
	if err := os.WriteFile(filepath.Join(dir, "s.yaml"), []byte(content), 0o600); err != nil {
		t.Fatalf("запись сценария: %v", err)
	}

	buf := &bytes.Buffer{}
	cmd := newListCommand(&rootOptions{
		scenariosDir: dir,
		stateDB:      filepath.Join(dir, "state.db"),
	})
	cmd.SetOut(buf)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("list: %v", err)
	}

	fields := strings.Fields(buf.String())
	wantHeader := []string{"ID", "TITLE", "CATEGORY", "DESCRIPTION", "BEST"}
	if len(fields) < len(wantHeader)+3 {
		t.Fatalf("слишком короткий вывод: %q", buf.String())
	}
	for i, want := range wantHeader {
		if fields[i] != want {
			t.Fatalf("колонка %d = %q, ожидалось %q (вывод: %q)", i, fields[i], want, buf.String())
		}
	}
	row := fields[len(wantHeader):]
	if row[0] != "7" || row[1] != "replication-lag" || row[2] != "-" {
		t.Fatalf("строка = %v, ожидались id 7, title replication-lag и категория -", row)
	}
	if row[len(row)-1] != "-" {
		t.Fatalf("BEST = %q, ожидался прочерк", row[len(row)-1])
	}
	if !strings.Contains(buf.String(), "Репликация отстаёт") {
		t.Fatalf("в выводе нет description: %q", buf.String())
	}
}

func TestSortScenariosByCategory(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 5, Category: "ops-incident"},
		{ID: 9, Category: "sql-correctness"},
		{ID: 3, Category: "sql-correctness"},
		{ID: 1, Category: "dcs"},
		{ID: 4, Category: "zzz"},
		{ID: 2, Category: ""},
		{ID: 6, Category: "haproxy"},
		{ID: 8, Category: "aaa"},
	}
	sortScenariosByCategory(scs)

	want := []int{3, 9, 5, 6, 1, 8, 4, 2}
	got := make([]int, len(scs))
	for i, sc := range scs {
		got[i] = sc.ID
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("порядок ID = %v, ожидался %v", got, want)
		}
	}
}

func TestLintCommand_ReportsOnlyWarnedScenarios(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("запись %s: %v", name, err)
		}
	}
	write("noisy.yaml", `id: 1
title: noisy-pgrep
description: "Самосовпадение"
solution: "Разбор сценария."
inject:
  - type: shell
    target: primary
    cmd: "pgrep -f walreceiver"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`)
	write("clean.yaml", `id: 2
title: clean-scenario
description: "Чистый"
solution: "Разбор сценария."
inject:
  - type: shell
    target: primary
    cmd: "pgrep -f '[w]alreceiver'"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`)

	buf := &bytes.Buffer{}
	cmd := newLintCommand(&rootOptions{scenariosDir: dir})
	cmd.SetOut(buf)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("lint: %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, "1  noisy-pgrep") {
		t.Fatalf("в выводе нет сценария с предупреждением:\n%s", got)
	}
	if !strings.Contains(got, "самосовпадение") {
		t.Fatalf("в выводе нет текста предупреждения:\n%s", got)
	}
	if strings.Contains(got, "clean-scenario") {
		t.Fatalf("сценарий без предупреждений попал в вывод:\n%s", got)
	}

	// Фильтр по id: чистый сценарий даёт явное "Предупреждений нет".
	buf.Reset()
	one := newLintCommand(&rootOptions{scenariosDir: dir})
	one.SetOut(buf)
	one.SetArgs([]string{"2"})
	if err := one.Execute(); err != nil {
		t.Fatalf("lint 2: %v", err)
	}
	if !strings.Contains(buf.String(), "Предупреждений нет.") {
		t.Fatalf("фильтр по id не сработал:\n%s", buf.String())
	}
}
