package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

func TestResolveScenarioAndFilters(t *testing.T) {
	dir, st := testEnv(t)
	second := strings.Replace(flowScenarioTwo, "title: second-demo",
		"grade: junior\ncategory: sql-correctness\ntitle: second-demo", 1)
	if err := os.WriteFile(filepath.Join(dir, "second.yaml"), []byte(second), 0o600); err != nil {
		t.Fatalf("запись второго сценария: %v", err)
	}

	t.Run("ResolveScenario по id", func(t *testing.T) {
		sc, err := ResolveScenario(dir, "2", nil, st, nil)
		if err != nil {
			t.Fatalf("ResolveScenario: %v", err)
		}
		if sc.ID != 2 || sc.Title != "second-demo" {
			t.Fatalf("scenario = %+v", sc)
		}
	})

	t.Run("ResolveScenario random с фильтрами", func(t *testing.T) {
		sc, err := ResolveScenario(dir, "random", []string{"junior", "SQL"}, st, nil)
		if err != nil {
			t.Fatalf("ResolveScenario random: %v", err)
		}
		if sc.ID != 2 {
			t.Fatalf("фильтр junior+SQL вернул сценарий id=%d", sc.ID)
		}
	})

	scs := []*scenario.Scenario{
		{ID: 1, Title: "solved", Category: "ops-incident", Grade: scenario.GradeJunior},
		{ID: 2, Title: "unsolved", Category: "sql-correctness", Grade: scenario.GradeSenior},
	}
	if _, err := st.RecordBestTime("solved", 10, 0); err != nil {
		t.Fatalf("RecordBestTime: %v", err)
	}

	t.Run("resolved-флаг только для random", func(t *testing.T) {
		yes := true
		_, err := resolveScenario(scs, "1", nil, st, &yes)
		if !errors.Is(err, ErrScenarioNotFound) {
			t.Fatalf("err = %v, ожидался ErrScenarioNotFound", err)
		}
	})

	t.Run("resolved-фильтр без store", func(t *testing.T) {
		yes := true
		_, err := resolveScenario(scs, "random", nil, nil, &yes)
		if !errors.Is(err, ErrScenarioNotFound) {
			t.Fatalf("err = %v, ожидался ErrScenarioNotFound", err)
		}
	})

	t.Run("resolved-фильтр выбирает решённый", func(t *testing.T) {
		yes := true
		sc, err := resolveScenario(scs, "random", nil, st, &yes)
		if err != nil {
			t.Fatalf("resolveScenario resolved: %v", err)
		}
		if sc.Title != "solved" {
			t.Fatalf("выбран %q, ожидался solved", sc.Title)
		}
	})

	t.Run("resolved-фильтр когда решённых нет", func(t *testing.T) {
		yes := false
		empty := []*scenario.Scenario{{ID: 1, Title: "solved"}}
		_, err := resolveScenario(empty, "random", nil, st, &yes)
		if !errors.Is(err, ErrScenarioNotFound) || !strings.Contains(err.Error(), "нерешённых") {
			t.Fatalf("err = %v, ожидалась ошибка про нерешённые", err)
		}
	})

	t.Run("фильтр решённых при ошибке store", func(t *testing.T) {
		st2, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		_ = st2.Close()
		yes := true
		if _, err := resolveScenario(scs, "random", nil, st2, &yes); !errors.Is(err, store.ErrClosed) {
			t.Fatalf("err = %v, ожидался ErrClosed", err)
		}
	})
}

func TestParseRandomFilters_AliasesAndConflicts(t *testing.T) {
	scs := []*scenario.Scenario{
		{ID: 1, Title: "a", Category: "ops-incident", Grade: scenario.GradeJunior},
		{ID: 2, Title: "b", Category: "sql-correctness", Grade: scenario.GradeMiddle},
		{ID: 3, Title: "c", Category: "connection-pooling", Grade: scenario.GradeSenior},
		{ID: 4, Title: "d", Category: "haproxy"},
		{ID: 5, Title: "e", Category: "dcs"},
	}

	for _, tc := range []struct {
		token string
		want  string
	}{
		{"pool", "connection-pooling"},
		{"pgbouncer", "connection-pooling"},
		{"lb", "haproxy"},
		{"load-balancer", "haproxy"},
		{"etcd", "dcs"},
		{"patroni", "dcs"},
	} {
		got, err := ParseRandomFilters(scs, []string{tc.token})
		if err != nil {
			t.Fatalf("ParseRandomFilters(%q): %v", tc.token, err)
		}
		if got.Category != tc.want {
			t.Fatalf("алиас %q дал категорию %q, ожидалась %q", tc.token, got.Category, tc.want)
		}
	}

	if got, err := ParseRandomFilters(scs, []string{"", "   ", "junior"}); err != nil || got.Grade != scenario.GradeJunior {
		t.Fatalf("пустые токены должны игнорироваться: %+v, %v", got, err)
	}
	if _, err := ParseRandomFilters(scs, []string{"junior", "senior"}); err == nil || !strings.Contains(err.Error(), "один грейд") {
		t.Fatalf("два грейда: %v", err)
	}
	if _, err := ParseRandomFilters(scs, []string{"SQL", "OPS"}); err == nil || !strings.Contains(err.Error(), "одну категорию") {
		t.Fatalf("две категории: %v", err)
	}
	if _, err := ParseRandomFilters(scs, []string{"SQL", "Pooling"}); err == nil || !strings.Contains(err.Error(), "одну категорию") {
		t.Fatalf("две категории (алиас): %v", err)
	}
}

func TestCategoryDisplayHelpers(t *testing.T) {
	categories := []string{"zzz", "dcs", "haproxy", "connection-pooling", "sql-correctness", "ops-incident"}
	names := categoryDisplayNames(categories)
	want := []string{"OPS", "SQL", "PGBOUNCER", "HAPROXY", "DCS", "zzz"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("categoryDisplayNames = %v, ожидалось %v", names, want)
	}
	if got := categoryDisplayName("unknown"); got != "unknown" {
		t.Fatalf("categoryDisplayName(unknown) = %q", got)
	}
	if aliases := categoryAliases("unknown"); aliases != nil {
		t.Fatalf("categoryAliases(unknown) = %v, ожидался nil", aliases)
	}
	if got := categoryDisplayRank("unknown"); got != 5 {
		t.Fatalf("categoryDisplayRank(unknown) = %d", got)
	}
	if got := normalizeFilterToken("  Ops__Incidents  "); got != "ops-incidents" {
		t.Fatalf("normalizeFilterToken = %q", got)
	}
}

func TestPickRandomScenarioFiltered_ErrorMessages(t *testing.T) {
	scs := []*scenario.Scenario{{ID: 1, Title: "a", Grade: scenario.GradeSenior}}
	if _, err := pickRandomScenarioFiltered(scs, RandomFilters{Grade: scenario.GradeJunior}); err == nil ||
		!strings.Contains(err.Error(), "грейд junior") {
		t.Fatalf("ошибка по грейду: %v", err)
	}
	if _, err := pickRandomScenarioFiltered(scs, RandomFilters{Category: "dcs"}); err == nil ||
		!strings.Contains(err.Error(), "категория dcs") {
		t.Fatalf("ошибка по категории: %v", err)
	}
	if _, err := pickRandomScenarioFiltered(nil, RandomFilters{}); err == nil ||
		!strings.Contains(err.Error(), "нет доступных сценариев") {
		t.Fatalf("ошибка пустого каталога: %v", err)
	}
	if _, err := findScenarioWithFilters(scs, "random", nil); err != nil {
		t.Fatalf("без фильтров должен работать findScenario: %v", err)
	}
}

func TestFinishSolved_SecondAttemptShowsBestTime(t *testing.T) {
	dir, st := testEnv(t)
	runOnce := func() string {
		fa := &fakeAdapter{checkFn: func(call int) (string, error) {
			if call == 1 {
				return "true", nil // detect
			}
			return "false", nil // recheck после done
		}}
		var out bytes.Buffer
		if err := Run(context.Background(), testOptions(dir, st, fa, "done\n", &out), "1"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return out.String()
	}

	first := runOnce()
	if !strings.Contains(first, "Новый рекорд") {
		t.Fatalf("первое решение должно быть рекордом:\n%s", first)
	}
	second := runOnce()
	if !strings.Contains(second, "Лучшее время") {
		t.Fatalf("второе равное решение должно показать лучшее время:\n%s", second)
	}
}

func TestDebugOutputAndLogger(t *testing.T) {
	var disk bytes.Buffer
	ui := newProgressUI(&disk, true)

	t.Setenv("WALRUS_DEBUG", "")
	if got := debugOutput(ui, &disk); got != io.Discard {
		t.Fatalf("без WALRUS_DEBUG должен вернуться io.Discard, получен %T", got)
	}

	t.Setenv("WALRUS_DEBUG", "1")
	w := debugOutput(ui, &disk)
	if _, ok := w.(*progressLogWriter); !ok {
		t.Fatalf("с WALRUS_DEBUG должен вернуться LogWriter, получен %T", w)
	}

	var buf bytes.Buffer
	debugLogger{w: &buf}.Debugf("значение=%d", 7)
	if !strings.Contains(buf.String(), "debug: значение=7") {
		t.Fatalf("debugLogger вывод = %q", buf.String())
	}
	debugLogger{}.Debugf("без writer не должно паниковать")
}
