package runner

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

// LoadScenarios читает и валидирует все сценарии каталога.
func LoadScenarios(dir string) ([]*scenario.Scenario, error) {
	return scenario.LoadDir(dir)
}

// LoadScenario загружает каталог и находит сценарий по числовому id или title.
func LoadScenario(dir, ref string) (*scenario.Scenario, error) {
	return loadScenario(dir, ref)
}

// FindScenario ищет сценарий по id (1, 2, ...), title или random.
func FindScenario(scs []*scenario.Scenario, ref string) (*scenario.Scenario, error) {
	return findScenario(scs, ref)
}

// FormatSeconds печатает длительность в человекочитаемом виде.
func FormatSeconds(sec int) string {
	return formatSeconds(sec)
}

// RecheckTimeout возвращает бюджет на команду done для сценария.
func RecheckTimeout(sc *scenario.Scenario) time.Duration {
	return recheckTimeout(sc)
}

// loadScenario загружает каталог и находит сценарий по числовому id или title.
// Имя файла не обязано совпадать с id/title: сценарии ищутся по содержимому.
func loadScenario(dir, ref string) (*scenario.Scenario, error) {
	scs, err := scenario.LoadDir(dir)
	if err != nil {
		return nil, err
	}
	return findScenario(scs, ref)
}

// ResolveScenario загружает каталог и находит сценарий с учётом фильтров
// random и флагов --resolved/--unresolved. Нужен веб-терминалу, чтобы до
// старта показать выбранный сценарий в статусе.
func ResolveScenario(dir, ref string, filters []string, st *store.Store, resolved *bool) (*scenario.Scenario, error) {
	scs, err := LoadScenarios(dir)
	if err != nil {
		return nil, err
	}
	return resolveScenario(scs, ref, filters, st, resolved)
}

// resolveScenario - общая логика выбора для CLI и веба.
func resolveScenario(scs []*scenario.Scenario, ref string, filters []string, st *store.Store, resolved *bool) (*scenario.Scenario, error) {
	if resolved != nil {
		if !strings.EqualFold(strings.TrimSpace(ref), randomScenarioRef) {
			return nil, contextf(ErrScenarioNotFound, "флаги --resolved/--unresolved допустимы только с random")
		}
		if st == nil {
			return nil, contextf(ErrScenarioNotFound, "для фильтра по рекордам нужна база состояния")
		}
		var err error
		scs, err = filterScenariosByResolved(scs, st, *resolved)
		if err != nil {
			return nil, err
		}
	}
	return findScenarioWithFilters(scs, ref, filters)
}

// randomScenarioRef - зарезервированное имя для случайного сценария. Title
// с таким значением запускается только по числовому id.
const randomScenarioRef = "random"

// filterScenariosByResolved оставляет сценарии с рекордом или без него.
// Рекорд - единственный признак того, что сценарий уже решён.
func filterScenariosByResolved(scs []*scenario.Scenario, st *store.Store, resolved bool) ([]*scenario.Scenario, error) {
	out := make([]*scenario.Scenario, 0, len(scs))
	for _, sc := range scs {
		best, err := st.GetBestTime(sc.StorageKey())
		if err != nil {
			return nil, err
		}
		if (best != nil) == resolved {
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		label := "нерешённых"
		if resolved {
			label = "решённых"
		}
		return nil, contextf(ErrScenarioNotFound, "нет %s сценариев для random", label)
	}
	return out, nil
}

// RandomFilters - необязательные ограничения для walrus run random.
type RandomFilters struct {
	Grade    string
	Category string
}

// ParseRandomFilters разбирает аргументы `walrus run random ...` без учёта
// порядка: грейд и категория могут идти в любом порядке. Имена категорий
// нормализуются (регистр, пробелы, подчёркивания, простое множественное
// число), грейды - только junior/middle/senior.
func ParseRandomFilters(scs []*scenario.Scenario, tokens []string) (RandomFilters, error) {
	var out RandomFilters
	categories := scenarioCategories(scs)

	for i := 0; i < len(tokens); i++ {
		raw := tokens[i]
		token := normalizeFilterToken(raw)
		if token == "" {
			continue
		}

		// Разрешаем писать название категории двумя словами без кавычек:
		// «Ops Incidents», «SQL Correctness», «Connection Pooling».
		if i+1 < len(tokens) {
			pair := normalizeFilterToken(raw + " " + tokens[i+1])
			if cat, ok := matchCategory(pair, categories); ok {
				if out.Category != "" && out.Category != cat {
					return out, fmt.Errorf("укажите только одну категорию, получено %q и %q", out.Category, cat)
				}
				out.Category = cat
				i++
				continue
			}
		}

		if isGrade(token) {
			if out.Grade != "" && out.Grade != token {
				return out, fmt.Errorf("укажите только один грейд, получено %q и %q", out.Grade, token)
			}
			out.Grade = token
			continue
		}

		if cat, ok := matchCategory(token, categories); ok {
			if out.Category != "" && out.Category != cat {
				return out, fmt.Errorf("укажите только одну категорию, получено %q и %q", out.Category, cat)
			}
			out.Category = cat
			continue
		}

		return out, fmt.Errorf(
			"неизвестная категория %q; доступные категории: %s; грейды: %s",
			raw, strings.Join(categoryDisplayNames(categories), ", "), strings.Join(gradeNames(), ", "),
		)
	}

	return out, nil
}

// findScenarioWithFilters принимает те же ссылки, что и findScenario, но
// позволяет ограничить random грейдом и категорией.
func findScenarioWithFilters(scs []*scenario.Scenario, ref string, filters []string) (*scenario.Scenario, error) {
	ref = strings.TrimSpace(ref)
	if len(filters) == 0 {
		return findScenario(scs, ref)
	}
	if !strings.EqualFold(ref, randomScenarioRef) {
		return nil, contextf(ErrScenarioNotFound, "фильтры можно указывать только для random")
	}

	rf, err := ParseRandomFilters(scs, filters)
	if err != nil {
		return nil, contextf(ErrScenarioNotFound, "%v", err)
	}
	return pickRandomScenarioFiltered(scs, rf)
}

// findScenario принимает числовой id (1, 2, ...), title (replication-lag)
// или random.
func findScenario(scs []*scenario.Scenario, ref string) (*scenario.Scenario, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, contextf(ErrScenarioNotFound, "пустой id/title сценария")
	}
	if strings.EqualFold(ref, randomScenarioRef) {
		return pickRandomScenario(scs)
	}

	if id, err := strconv.Atoi(ref); err == nil {
		for _, sc := range scs {
			if sc.ID == id {
				return sc, nil
			}
		}
		return nil, contextf(ErrScenarioNotFound, "сценарий с id %d не найден", id)
	}

	for _, sc := range scs {
		if sc.Title == ref {
			return sc, nil
		}
	}
	return nil, contextf(ErrScenarioNotFound, "сценарий %q не найден (укажите id, title или random)", ref)
}

// pickRandomScenario выбирает один сценарий из загруженного списка.
func pickRandomScenario(scs []*scenario.Scenario) (*scenario.Scenario, error) {
	return pickRandomScenarioFiltered(scs, RandomFilters{})
}

// pickRandomScenarioFiltered выбирает случайный сценарий среди подходящих
// под фильтры. Если подходящих нет, это ошибка, а не тихий запуск любого.
func pickRandomScenarioFiltered(scs []*scenario.Scenario, rf RandomFilters) (*scenario.Scenario, error) {
	pool := make([]*scenario.Scenario, 0, len(scs))
	for _, sc := range scs {
		if rf.Grade != "" && sc.Grade != rf.Grade {
			continue
		}
		if rf.Category != "" && sc.Category != rf.Category {
			continue
		}
		pool = append(pool, sc)
	}
	if len(pool) == 0 {
		parts := make([]string, 0, 2)
		if rf.Grade != "" {
			parts = append(parts, "грейд "+rf.Grade)
		}
		if rf.Category != "" {
			parts = append(parts, "категория "+rf.Category)
		}
		if len(parts) == 0 {
			return nil, contextf(ErrScenarioNotFound, "нет доступных сценариев для random")
		}
		return nil, contextf(ErrScenarioNotFound, "нет сценариев с фильтрами (%s)", strings.Join(parts, ", "))
	}
	return pool[rand.IntN(len(pool))], nil
}

func gradeNames() []string {
	return []string{scenario.GradeJunior, scenario.GradeMiddle, scenario.GradeSenior}
}

func isGrade(token string) bool {
	for _, grade := range gradeNames() {
		if token == grade {
			return true
		}
	}
	return false
}

// normalizeFilterToken приводит пользовательский ввод к виду, в котором
// сравниваются категории: регистр, пробелы и подчёркивания не важны.
func normalizeFilterToken(raw string) string {
	token := strings.ToLower(strings.TrimSpace(raw))
	token = strings.ReplaceAll(token, "_", "-")
	token = strings.ReplaceAll(token, " ", "-")
	for strings.Contains(token, "--") {
		token = strings.ReplaceAll(token, "--", "-")
	}
	return strings.Trim(token, "-")
}

// scenarioCategories возвращает реальные категории каталога в стабильном
// порядке. Именно этот список показывается в ошибке неизвестного фильтра.
func scenarioCategories(scs []*scenario.Scenario) []string {
	seen := make(map[string]struct{})
	for _, sc := range scs {
		if sc.Category != "" {
			seen[sc.Category] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for cat := range seen {
		out = append(out, cat)
	}
	sort.Strings(out)
	return out
}

func matchCategory(token string, categories []string) (string, bool) {
	for _, cat := range categories {
		if token == cat {
			return cat, true
		}
		for _, alias := range categoryAliases(cat) {
			if token == alias {
				return cat, true
			}
		}
	}
	return "", false
}

// categoryDisplayNames - короткие подписи для ошибок CLI. В YAML остаются
// полные значения (ops-incident и т.п.), но пользователю показываем те же
// имена, что и в вебе: OPS, SQL, PGBOUNCER, HAPROXY, DCS.
func categoryDisplayNames(categories []string) []string {
	out := make([]string, 0, len(categories))
	for _, cat := range categories {
		out = append(out, categoryDisplayName(cat))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return categoryDisplayRank(out[i]) < categoryDisplayRank(out[j])
	})
	return out
}

func categoryDisplayRank(name string) int {
	switch name {
	case "OPS":
		return 0
	case "SQL":
		return 1
	case "PGBOUNCER":
		return 2
	case "HAPROXY":
		return 3
	case "DCS":
		return 4
	default:
		return 5
	}
}

func categoryDisplayName(cat string) string {
	switch cat {
	case "ops-incident":
		return "OPS"
	case "sql-correctness":
		return "SQL"
	case "connection-pooling":
		return "PGBOUNCER"
	case "haproxy":
		return "HAPROXY"
	case "dcs":
		return "DCS"
	default:
		return cat
	}
}

// categoryAliases - человеческие варианты имён, которые встречаются в
// документации и речи: «Ops-incidents», «SQL», «PgBouncer».
func categoryAliases(cat string) []string {
	switch cat {
	case "ops-incident":
		return []string{"ops-incidents", "ops"}
	case "sql-correctness":
		return []string{"sql"}
	case "connection-pooling":
		return []string{"connection-poolings", "pgbouncer", "pooling", "pool"}
	case "haproxy":
		return []string{"haproxy", "lb", "load-balancer"}
	case "dcs":
		return []string{"dcs", "etcd", "patroni"}
	default:
		return nil
	}
}

// formatSeconds печатает длительность в человекочитаемом виде.
func formatSeconds(sec int) string {
	if sec <= 0 {
		return "0s"
	}
	return (time.Duration(sec) * time.Second).String()
}
