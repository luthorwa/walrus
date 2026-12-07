package scenario

import (
	"fmt"
	"regexp"
	"strings"
)

// lintSelfMatchRe ищет pgrep/pkill с флагом -f и захватывает шаблон.
//
// Между именем утилиты и -f допускаются другие флаги (pkill -CONT -f ...).
// Пробел перед -f обязателен, поэтому --force и подобные не совпадут.
var lintSelfMatchRe = regexp.MustCompile(
	`\b(?:pgrep|pkill)\b[^\n;]*?\s-f\s+(?:'([^']*)'|"([^"]*)"|(\S+))`,
)

// Lint возвращает НЕфатальные эвристические предупреждения о содержании
// сценария. Он не влияет на Load/LoadDir: сценарий с предупреждениями всё равно
// загружается и выполняется. Проверки приблизительные и могут ложно срабатывать
// -- это подсказка автору, а не валидатор.
func (s *Scenario) Lint() []string {
	warnings := make([]string, 0)
	if s == nil {
		return warnings
	}

	for i, step := range s.Inject {
		warnings = append(warnings, lintStep(fmt.Sprintf("inject[%d]", i), step)...)
	}
	for i, step := range s.Resolve {
		warnings = append(warnings, lintStep(fmt.Sprintf("resolve[%d]", i), step)...)
	}
	for i, d := range s.Detect {
		warnings = append(warnings, lintDetect(fmt.Sprintf("detect[%d]", i), d)...)
	}
	return warnings
}

func lintStep(prefix string, step Step) []string {
	var warnings []string
	warnings = append(warnings, lintQueryNamespace(prefix+".query", step.Query)...)
	warnings = append(warnings, lintSelfMatch(prefix+".cmd", step.Cmd)...)
	return warnings
}

func lintDetect(prefix string, d Detect) []string {
	var warnings []string
	warnings = append(warnings, lintQueryNamespace(prefix+".query", d.Query)...)

	if strings.TrimSpace(d.Type) == DetectTypeSQL &&
		strings.TrimSpace(d.Target) == TargetReplica &&
		!strings.Contains(strings.ToLower(d.Query), "count(") {

		warnings = append(warnings, fmt.Sprintf(
			"%s: эвристика (может ложно срабатывать): detect с target: replica и не агрегатным запросом может целиться не в тот узел, который был сломан; рассмотрите target: primary с агрегатом count(...)",
			prefix,
		))
	}
	return warnings
}

// lintQueryNamespace ловит путаницу walrus-pgN (имя контейнера) и pgN (член
// кластера Patroni) в application_name.
func lintQueryNamespace(prefix, query string) []string {
	lower := strings.ToLower(query)
	if !strings.Contains(lower, "application_name = 'walrus-") &&
		!strings.Contains(lower, "application_name='walrus-") {
		return nil
	}
	return []string{fmt.Sprintf(
		"%s: возможно спутаны пространства имён: application_name использует префикс walrus-, но член кластера Patroni называется без префикса (ожидается 'pg1'/'pg2'/'pg3', не 'walrus-pg1')",
		prefix,
	)}
}

// lintSelfMatch ловит pgrep/pkill -f с незамаскированным шаблоном: sh -c "..."
// содержит ту же подстроку, и команда может найти сама себя.
func lintSelfMatch(prefix, cmd string) []string {
	if cmd == "" {
		return nil
	}

	seen := map[string]struct{}{}
	var warnings []string

	for _, m := range lintSelfMatchRe.FindAllStringSubmatch(cmd, -1) {
		pattern := ""
		for _, group := range m[1:] {
			if group != "" {
				pattern = group
				break
			}
		}
		if strings.HasPrefix(pattern, "[") {
			continue // уже маска вида [w]alreceiver
		}
		if _, dup := seen[pattern]; dup {
			continue
		}
		seen[pattern] = struct{}{}

		warnings = append(warnings, fmt.Sprintf(
			"%s: возможное самосовпадение pgrep/pkill -f: шаблон %q не замаскирован, а sh -c \"...\" содержит ту же подстроку; используйте класс символов, например -f '[w]alreceiver' вместо -f 'walreceiver'",
			prefix, pattern,
		))
	}
	return warnings
}
