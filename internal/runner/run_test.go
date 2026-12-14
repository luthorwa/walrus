package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

// Регрессия: у replication-lag Timeout=45s и PollInterval=2s.
// Прежняя константа 5s была слабее детектора (латентность 15-25s),
// из-за чего Recheck возвращал "исправлено" при живом симптоме.
func TestRecheckTimeout_ReplicationLag(t *testing.T) {
	sc := &scenario.Scenario{
		ID:    1,
		Title: "replication-lag",
		Detect: []scenario.Detect{{
			Type:         "sql",
			Target:       "primary",
			PollInterval: 2 * time.Second,
			Timeout:      45 * time.Second,
		}},
	}
	got := recheckTimeout(sc)
	if got != 45*time.Second {
		t.Fatalf("получено %s, ожидалось 45s (прежняя константа 5s - регрессия)", got)
	}
	if got <= 5*time.Second {
		t.Fatal("recheck снова короче прежней константы - правка откатилась")
	}
}

func TestRecheckTimeout_Ceiling(t *testing.T) {
	tests := []struct {
		name string
		det  []scenario.Detect
		want time.Duration
	}{
		{
			name: "replication-lag: Timeout 45s больше PollInterval*5",
			det:  []scenario.Detect{{Timeout: 45 * time.Second, PollInterval: 2 * time.Second}},
			want: 45 * time.Second,
		},
		{
			name: "wraparound: 120s урезается потолком до 60s",
			det:  []scenario.Detect{{Timeout: 120 * time.Second, PollInterval: 5 * time.Second}},
			want: 60 * time.Second,
		},
		{
			name: "PollInterval доминирует: 2s против poll 5s",
			det:  []scenario.Detect{{Timeout: 2 * time.Second, PollInterval: 5 * time.Second}},
			want: 25 * time.Second,
		},
		{
			name: "ни Timeout, ни PollInterval",
			det:  []scenario.Detect{{}},
			want: 30 * time.Second,
		},
		{
			name: "несколько детекторов: берём максимум",
			det: []scenario.Detect{
				{Timeout: 10 * time.Second},
				{PollInterval: 3 * time.Second},
			},
			want: 15 * time.Second,
		},
		{
			name: "потолок применяется и к PollInterval*5",
			det:  []scenario.Detect{{PollInterval: 30 * time.Second}},
			want: 60 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := &scenario.Scenario{Detect: tt.det}
			if got := recheckTimeout(sc); got != tt.want {
				t.Fatalf("recheckTimeout = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestReportFinishError(t *testing.T) {
	t.Run("успешный откат ничего не печатает", func(t *testing.T) {
		var buf bytes.Buffer
		if reportFinishError(&buf, nil) {
			t.Fatalf("reportFinishError(nil) вернул true")
		}
		if buf.Len() != 0 {
			t.Fatalf("при nil ошибке что-то напечатано: %q", buf.String())
		}
	})

	t.Run("одна ошибка: предупреждение и детали", func(t *testing.T) {
		var buf bytes.Buffer
		err := fmt.Errorf("resolve step 2: exit status 1")
		if !reportFinishError(&buf, err) {
			t.Fatalf("reportFinishError(err) вернул false")
		}
		out := buf.String()
		if !strings.Contains(out, "ВНИМАНИЕ") {
			t.Fatalf("нет предупреждения: %q", out)
		}
		if !strings.Contains(out, "resolve step 2") {
			t.Fatalf("нет деталей ошибки: %q", out)
		}
		if !strings.Contains(out, "walrus reset") {
			t.Fatalf("нет подсказки про reset: %q", out)
		}
	})

	t.Run("errors.Join: печатаются все шаги", func(t *testing.T) {
		var buf bytes.Buffer
		err := errors.Join(
			fmt.Errorf("walrus-pg2: exit status 1"),
			fmt.Errorf("walrus-pg3: exit status 2"),
		)
		reportFinishError(&buf, err)
		out := buf.String()
		if !strings.Contains(out, "walrus-pg2") || !strings.Contains(out, "walrus-pg3") {
			t.Fatalf("потерялись детали из errors.Join: %q", out)
		}
	})

	t.Run("nil writer не паникует", func(t *testing.T) {
		if !reportFinishError(nil, errors.New("boom")) {
			t.Fatalf("reportFinishError(nil, err) вернул false")
		}
	})
}

func TestPrintSolution(t *testing.T) {
	sc := &scenario.Scenario{
		Hints:    []string{"первая подсказка", "вторая подсказка"},
		Solution: "Почему возникает. Демонстрационная причина.\n\nКак исправить. Демонстрационное решение.",
		Resolve: []scenario.Step{{
			Type:   "sql",
			Target: "primary",
			Query:  "SELECT pg_drop_replication_slot('orphaned_slot_demo')",
		}},
	}

	buf := &bytes.Buffer{}
	printSolution(buf, sc)
	got := buf.String()
	for _, want := range []string{
		"Решение:",
		"Подсказки:",
		"1. первая подсказка",
		"2. вторая подсказка",
		"Разбор:",
		"Почему возникает. Демонстрационная причина.",
		"Как исправить. Демонстрационное решение.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("в решении нет %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{
		"Команды восстановления",
		"sql -> primary",
		"pg_drop_replication_slot('orphaned_slot_demo')",
	} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("в решении не должно быть %q:\n%s", unwanted, got)
		}
	}
}

func TestFindScenario_ByIDAndTitle(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 1, Title: "replication-lag"},
		{ID: 2, Title: "lock-contention"},
	}

	for _, tc := range []struct{ ref, want string }{
		{"1", "replication-lag"},
		{"replication-lag", "replication-lag"},
		{" 2 ", "lock-contention"},
	} {
		sc, err := findScenario(scs, tc.ref)
		if err != nil {
			t.Fatalf("findScenario(%q): %v", tc.ref, err)
		}
		if sc.Title != tc.want {
			t.Fatalf("findScenario(%q) = %q, ожидалось %q", tc.ref, sc.Title, tc.want)
		}
	}

	if _, err := findScenario(scs, "3"); err == nil {
		t.Fatal("несуществующий числовой id должен давать ошибку")
	}
	if _, err := findScenario(scs, "unknown"); err == nil {
		t.Fatal("несуществующий title должен давать ошибку")
	}
	if _, err := findScenario(scs, ""); err == nil {
		t.Fatal("пустая ссылка должна давать ошибку")
	}
}

func TestFindScenario_Random(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 1, Title: "replication-lag"},
		{ID: 2, Title: "lock-contention"},
	}

	for i := 0; i < 20; i++ {
		sc, err := findScenario(scs, "random")
		if err != nil {
			t.Fatalf("findScenario(random): %v", err)
		}
		if sc != scs[0] && sc != scs[1] {
			t.Fatalf("random вернул сценарий вне списка: %+v", sc)
		}
	}

	// Один сценарий - random обязан вернуть именно его.
	one := scs[:1]
	sc, err := findScenario(one, "random")
	if err != nil {
		t.Fatalf("findScenario(random) с одним сценарием: %v", err)
	}
	if sc != one[0] {
		t.Fatalf("random вернул %+v, ожидался единственный сценарий", sc)
	}

	if _, err := findScenario(nil, "random"); err == nil {
		t.Fatal("random без сценариев должен давать ошибку")
	}
}

func TestParseRandomFilters(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 1, Title: "a", Category: "ops-incident", Grade: scenario.GradeJunior},
		{ID: 2, Title: "b", Category: "ops-incident", Grade: scenario.GradeSenior},
		{ID: 3, Title: "c", Category: "sql-correctness", Grade: scenario.GradeJunior},
	}

	for _, tc := range []struct {
		name   string
		tokens []string
		grade  string
		cat    string
	}{
		{"грейд и категория", []string{"junior", "Ops-incidents"}, scenario.GradeJunior, "ops-incident"},
		{"обратный порядок", []string{"OPS_INCIDENTS", "Junior"}, scenario.GradeJunior, "ops-incident"},
		{"категория двумя словами", []string{"SQL", "Correctness", "junior"}, scenario.GradeJunior, "sql-correctness"},
		{"только грейд", []string{"senior"}, scenario.GradeSenior, ""},
		{"только категория", []string{"sql"}, "", "sql-correctness"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRandomFilters(scs, tc.tokens)
			if err != nil {
				t.Fatalf("ParseRandomFilters: %v", err)
			}
			if got.Grade != tc.grade || got.Category != tc.cat {
				t.Fatalf("получено %+v, ожидались grade=%q category=%q", got, tc.grade, tc.cat)
			}
		})
	}
}

func TestParseRandomFilters_UnknownCategory(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 1, Title: "a", Category: "ops-incident", Grade: scenario.GradeJunior},
		{ID: 2, Title: "b", Category: "sql-correctness", Grade: scenario.GradeMiddle},
	}

	_, err := ParseRandomFilters(scs, []string{"junior", "performance"})
	if err == nil {
		t.Fatal("неизвестная категория должна давать ошибку")
	}
	for _, want := range []string{"performance", "OPS", "SQL", "junior", "middle", "senior"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("в ошибке нет %q: %v", want, err)
		}
	}
}

func TestFilterScenariosByResolved(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	scs := []*scenario.Scenario{
		{ID: 1, Title: "solved"},
		{ID: 2, Title: "unsolved"},
	}
	if _, err := st.RecordBestTime("solved", 30, 0); err != nil {
		t.Fatalf("RecordBestTime: %v", err)
	}

	got, err := filterScenariosByResolved(scs, st, true)
	if err != nil {
		t.Fatalf("filter resolved: %v", err)
	}
	if len(got) != 1 || got[0].Title != "solved" {
		t.Fatalf("решённые: %+v", got)
	}

	got, err = filterScenariosByResolved(scs, st, false)
	if err != nil {
		t.Fatalf("filter unresolved: %v", err)
	}
	if len(got) != 1 || got[0].Title != "unsolved" {
		t.Fatalf("нерешённые: %+v", got)
	}
}

func TestFindScenario_RandomWithFilters(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 1, Title: "a", Category: "ops-incident", Grade: scenario.GradeJunior},
		{ID: 2, Title: "b", Category: "ops-incident", Grade: scenario.GradeSenior},
		{ID: 3, Title: "c", Category: "sql-correctness", Grade: scenario.GradeJunior},
	}

	for i := 0; i < 20; i++ {
		sc, err := findScenarioWithFilters(scs, "random", []string{"junior", "ops-incidents"})
		if err != nil {
			t.Fatalf("findScenarioWithFilters: %v", err)
		}
		if sc.ID != 1 {
			t.Fatalf("фильтр junior+ops-incident вернул %+v", sc)
		}
	}

	if _, err := findScenarioWithFilters(scs, "random", []string{"senior", "sql-correctness"}); err == nil {
		t.Fatal("пустая выборка должна давать ошибку")
	}
	if _, err := findScenarioWithFilters(scs, "1", []string{"junior"}); err == nil {
		t.Fatal("фильтры допустимы только для random")
	}
}

// Отменённый родитель не должен лишать cleanup времени.
func TestFinishContext_FreshAfterCancel(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	cancel()

	ctx, done := finishContext(parent)
	defer done()

	if ctx.Err() != nil {
		t.Fatal("контекст для cleanup не должен быть отменён")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("ожидался deadline")
	}
	if time.Until(deadline) > finishTimeout+time.Second {
		t.Fatalf("deadline дальше ожидаемого: %s", time.Until(deadline))
	}
}

// Живой родитель сохраняется, бюджет всё равно ограничен.
func TestFinishContext_KeepsParent(t *testing.T) {
	ctx, done := finishContext(context.Background())
	defer done()

	if ctx.Err() != nil {
		t.Fatal("контекст не должен быть отменён")
	}
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("ожидался deadline")
	}
}

func TestFinishContext_NilParent(t *testing.T) {
	ctx, done := finishContext(nil)
	defer done()
	if ctx.Err() != nil {
		t.Fatal("nil-родитель не должен приводить к отменённому контексту")
	}
}
