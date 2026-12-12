package scenario

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const validScenario = `
id: 1
title: replication-lag
description: "Репликация отстаёт"
solution: "Причина: остановлен walreceiver. Исправление: продолжить процесс и проверить лаг. Профилактика: мониторинг лага."
inject:
  - type: shell
    target: replica
    cmd: "kill -STOP $(pgrep -f 'walreceiver')"
detect:
  - type: sql
    target: primary
    query: "SELECT state FROM pg_stat_replication WHERE application_name = 'replica1'"
    expect_not: "streaming"
    poll_interval: 2s
hints:
  - "Проверь pg_stat_replication на primary"
  - "Обрати внимание на поле state и write_lag"
resolve:
  - type: shell
    target: replica
    cmd: "kill -CONT $(pgrep -f 'walreceiver')"
`

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("запись %s: %v", path, err)
	}
	return path
}

func loadString(t *testing.T, content string) (*Scenario, error) {
	t.Helper()
	return Load(writeTemp(t, "s.yaml", content))
}

func TestLoad_Valid(t *testing.T) {
	sc, err := loadString(t, validScenario)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if sc.ID != 1 {
		t.Errorf("ID = %d, ожидалось 1", sc.ID)
	}
	if sc.Title != "replication-lag" {
		t.Errorf("Title = %q, ожидалось %q", sc.Title, "replication-lag")
	}
	if sc.Description == "" {
		t.Error("Description пуст")
	}
	if sc.StorageKey() != sc.Title {
		t.Errorf("StorageKey = %q, ожидалось title %q", sc.StorageKey(), sc.Title)
	}
	if len(sc.Inject) != 1 || len(sc.Resolve) != 1 {
		t.Fatalf("inject/resolve: %d/%d, ожидалось 1/1", len(sc.Inject), len(sc.Resolve))
	}
	if len(sc.Detect) != 1 {
		t.Fatalf("detect: %d, ожидался 1", len(sc.Detect))
	}

	d := sc.Detect[0]
	if d.Type != "sql" {
		t.Errorf("detect.type = %q, ожидалось sql", d.Type)
	}
	if d.Expect != nil {
		t.Errorf("expect должен быть nil, получено %q", *d.Expect)
	}
	if d.ExpectNot == nil || *d.ExpectNot != "streaming" {
		t.Fatalf("expect_not не разобран: %v", d.ExpectNot)
	}
	if d.PollInterval != 2*time.Second {
		t.Errorf("poll_interval = %v, ожидалось 2s", d.PollInterval)
	}
	if d.Timeout != 0 {
		t.Errorf("timeout = %v, ожидался 0", d.Timeout)
	}
	if len(sc.Hints) != 2 {
		t.Errorf("hints: %d, ожидалось 2", len(sc.Hints))
	}
}

func TestLoad_CategoryOptional(t *testing.T) {
	without, err := loadString(t, validScenario)
	if err != nil {
		t.Fatalf("без category: неожиданная ошибка: %v", err)
	}
	if without.Category != "" {
		t.Errorf("Category = %q, ожидалась пустая строка", without.Category)
	}

	with, err := loadString(t, strings.Replace(
		validScenario, "title: replication-lag", "category: sql-correctness\ntitle: replication-lag", 1,
	))
	if err != nil {
		t.Fatalf("с category: неожиданная ошибка: %v", err)
	}
	if with.Category != "sql-correctness" {
		t.Errorf("Category = %q, ожидалось sql-correctness", with.Category)
	}
}

func TestLoad_Grade(t *testing.T) {
	without, err := loadString(t, validScenario)
	if err != nil {
		t.Fatalf("без grade: неожиданная ошибка: %v", err)
	}
	if without.Grade != "" {
		t.Errorf("Grade = %q, ожидалась пустая строка", without.Grade)
	}

	for _, grade := range []string{GradeJunior, GradeMiddle, GradeSenior} {
		sc, err := loadString(t, strings.Replace(
			validScenario, "title: replication-lag", "grade: "+grade+"\ntitle: replication-lag", 1,
		))
		if err != nil {
			t.Fatalf("grade=%s: неожиданная ошибка: %v", grade, err)
		}
		if sc.Grade != grade {
			t.Errorf("Grade = %q, ожидалось %q", sc.Grade, grade)
		}
	}

	// Регистр в YAML не важен: при загрузке значение приводится к нижнему.
	mixed, err := loadString(t, strings.Replace(
		validScenario, "title: replication-lag", "grade: Middle\ntitle: replication-lag", 1,
	))
	if err != nil {
		t.Fatalf("grade=Middle: неожиданная ошибка: %v", err)
	}
	if mixed.Grade != GradeMiddle {
		t.Errorf("Grade = %q, ожидалось %q", mixed.Grade, GradeMiddle)
	}

	_, err = loadString(t, strings.Replace(
		validScenario, "title: replication-lag", "grade: lead\ntitle: replication-lag", 1,
	))
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("grade=lead: ожидалась ошибка валидации, получено %v", err)
	}
}

func TestLoad_TimeoutParsed(t *testing.T) {
	content := strings.Replace(validScenario, "poll_interval: 2s", "poll_interval: 500ms\n    timeout: 1m30s", 1)

	sc, err := loadString(t, content)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	d := sc.Detect[0]
	if d.PollInterval != 500*time.Millisecond {
		t.Errorf("poll_interval = %v, ожидалось 500ms", d.PollInterval)
	}
	if d.Timeout != 90*time.Second {
		t.Errorf("timeout = %v, ожидалось 1m30s", d.Timeout)
	}
}

func TestLoad_HintsOptional(t *testing.T) {
	content := validScenario[:strings.Index(validScenario, "hints:")] +
		"resolve:\n  - type: shell\n    target: replica\n    cmd: \"echo done\"\n"

	sc, err := loadString(t, content)
	if err != nil {
		t.Fatalf("сценарий без hints должен грузиться: %v", err)
	}
	if len(sc.Hints) != 0 {
		t.Errorf("hints: %d, ожидалось 0", len(sc.Hints))
	}
}

func TestLoad_MissingID(t *testing.T) {
	content := strings.Replace(validScenario, "id: 1\n", "", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "id:") {
		t.Errorf("в тексте ошибки нет упоминания id: %v", err)
	}
}

func TestLoad_MissingTitle(t *testing.T) {
	content := strings.Replace(validScenario, "title: replication-lag\n", "", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "title:") {
		t.Errorf("в тексте ошибки нет упоминания title: %v", err)
	}
}

func TestLoad_MissingDescription(t *testing.T) {
	content := strings.Replace(validScenario, "description: \"Репликация отстаёт\"\n", "", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "description:") {
		t.Errorf("в тексте ошибки нет упоминания description: %v", err)
	}
}

func TestLoad_MissingSolution(t *testing.T) {
	content := strings.Replace(validScenario, "solution: \"Причина: остановлен walreceiver. Исправление: продолжить процесс и проверить лаг. Профилактика: мониторинг лага.\"\n", "", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "solution:") {
		t.Errorf("в тексте ошибки нет упоминания solution: %v", err)
	}
}

func TestLoad_EmptyInject(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject: []
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "inject") {
		t.Errorf("в тексте ошибки нет inject: %v", err)
	}
}

func TestLoad_EmptyDetect(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "detect") {
		t.Errorf("в тексте ошибки нет detect: %v", err)
	}
}

func TestLoad_StepShellWithQuery(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    query: "SELECT 1"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "inject[0].cmd") {
		t.Errorf("нет ошибки про отсутствующий cmd: %v", err)
	}
	if !strings.Contains(msg, "inject[0].query") {
		t.Errorf("нет ошибки про лишний query: %v", err)
	}
}

func TestLoad_StepSQLWithCmd(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: sql
    target: primary
    query: "SELECT 1"
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "inject[0].cmd") {
		t.Errorf("нет ошибки про лишний cmd: %v", err)
	}
}

func TestLoad_StepInvalidType(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: http
    target: primary
    cmd: "curl"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "inject[0].type") {
		t.Errorf("нет ошибки про type: %v", err)
	}
}

func TestLoad_StepEmptyTarget(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: ""
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "inject[0].target") {
		t.Errorf("нет ошибки про target: %v", err)
	}
}

func TestLoad_DetectShellValid(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: shell
    target: pgbouncer
    cmd: "echo true"
    expect: "true"
    poll_interval: 1s
`
	sc, err := loadString(t, content)
	if err != nil {
		t.Fatalf("shell-детектор должен грузиться: %v", err)
	}
	d := sc.Detect[0]
	if d.Type != DetectTypeShell || d.Cmd != "echo true" || d.Query != "" {
		t.Fatalf("shell-детектор разобран неверно: %+v", d)
	}
}

func TestLoad_DetectShellMissingCmd(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: shell
    target: primary
    expect: "true"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "detect[0].cmd") {
		t.Errorf("нет ошибки про detect.cmd: %v", err)
	}
}

func TestLoad_DetectSQLWithCmd(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    cmd: "echo true"
    expect: "1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "detect[0].cmd") {
		t.Errorf("нет ошибки про лишний detect.cmd: %v", err)
	}
}

func TestLoad_DetectShellWithQuery(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: shell
    target: primary
    query: "SELECT 1"
    cmd: "echo true"
    expect: "true"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "detect[0].query") {
		t.Errorf("нет ошибки про лишний detect.query: %v", err)
	}
}

func TestLoad_DetectInvalidType(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: prometheus
    target: primary
    query: "up"
    expect: "0"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "detect[0].type") {
		t.Errorf("нет ошибки про detect.type: %v", err)
	}
}

func TestLoad_DetectBothExpect(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: "1"
    expect_not: "0"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "взаимоисключающие") {
		t.Errorf("нет ошибки про взаимоисключение: %v", err)
	}
}

func TestLoad_DetectNoExpect(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "expect") {
		t.Errorf("нет ошибки про expect/expect_not: %v", err)
	}
}

func TestLoad_DetectNullExpectTreatedAsAbsent(t *testing.T) {
	content := `id: 1
title: "X"
description: "X"
solution: "Кратко: причина, исправление, профилактика."
inject:
  - type: shell
    target: primary
    cmd: "echo hi"
detect:
  - type: sql
    target: primary
    query: "SELECT 1"
    expect: null
    poll_interval: 1s
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation (expect пуст, expect_not тоже), получено %v", err)
	}
}

func TestLoad_DetectMissingPollInterval(t *testing.T) {
	content := strings.Replace(validScenario, "    poll_interval: 2s\n", "", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "poll_interval") {
		t.Errorf("нет ошибки про poll_interval: %v", err)
	}
}

func TestLoad_DetectZeroPollInterval(t *testing.T) {
	content := strings.Replace(validScenario, "poll_interval: 2s", "poll_interval: 0s", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "poll_interval") {
		t.Errorf("нет ошибки про poll_interval: %v", err)
	}
}

func TestLoad_InvalidPollInterval(t *testing.T) {
	content := strings.Replace(validScenario, "poll_interval: 2s", "poll_interval: abc", 1)

	_, err := loadString(t, content)
	if err == nil {
		t.Fatal("ожидалась ошибка разбора, получено nil")
	}
	if !errors.Is(err, ErrValidation) {
		t.Errorf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "abc") {
		t.Errorf("в тексте ошибки нет исходного значения: %v", err)
	}
}

func TestLoad_PollIntervalWithoutUnits(t *testing.T) {
	content := strings.Replace(validScenario, "poll_interval: 2s", "poll_interval: 2", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "единиц") {
		t.Errorf("нет подсказки про единицы измерения: %v", err)
	}
}

func TestLoad_UnknownDetectKey(t *testing.T) {
	content := strings.Replace(validScenario, "expect_not:", "expect_no:", 1)

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "expect_no") {
		t.Errorf("в тексте ошибки нет имени опечатанного ключа: %v", err)
	}
}

func TestLoad_UnknownTopLevelKey(t *testing.T) {
	content := validScenario + "difficulty: hard\n"

	_, err := loadString(t, content)
	if err == nil {
		t.Fatal("неизвестный ключ верхнего уровня должен приводить к ошибке")
	}
}

func TestLoad_MultipleDocuments(t *testing.T) {
	content := validScenario + "\n---\nid: 2\ntitle: \"Second\"\ndescription: \"Second\"\nsolution: \"Second\"\n"

	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "документ") {
		t.Errorf("нет ошибки про несколько документов: %v", err)
	}
}

func TestLoad_EmptyFile(t *testing.T) {
	_, err := loadString(t, "\n\n")
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if !errors.Is(err, ErrFileNotFound) {
		t.Fatalf("ожидалась ErrFileNotFound, получено %v", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("исходная os-ошибка потеряна: %v", err)
	}
}

func TestLoad_AllErrorsReported(t *testing.T) {
	content := `inject: []
detect: []
`
	_, err := loadString(t, content)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}

	msg := err.Error()
	for _, want := range []string{"id:", "title:", "description:", "solution:", "inject", "detect"} {
		if !strings.Contains(msg, want) {
			t.Errorf("в составной ошибке нет %q: %v", want, err)
		}
	}
}

func TestLoadDir_Empty(t *testing.T) {
	dir := t.TempDir()

	got, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("пустой каталог не должен быть ошибкой: %v", err)
	}
	if got == nil {
		t.Fatal("ожидался не-nil пустой слайс")
	}
	if len(got) != 0 {
		t.Fatalf("получено %d сценариев, ожидалось 0", len(got))
	}
}

func TestLoadDir_DuplicateID(t *testing.T) {
	dir := t.TempDir()
	writeDir := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("запись %s: %v", name, err)
		}
	}
	writeDir("a.yaml", validScenario)
	writeDir("b.yaml", validScenario)

	_, err := LoadDir(dir)
	if !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("ожидалась ErrDuplicateID, получено %v", err)
	}
	if !strings.Contains(err.Error(), "a.yaml") || !strings.Contains(err.Error(), "b.yaml") {
		t.Errorf("в ошибке нет обоих файлов: %v", err)
	}
}

func TestLoadDir_DuplicateTitle(t *testing.T) {
	dir := t.TempDir()
	writeDir := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("запись %s: %v", name, err)
		}
	}
	// Разные id, один и тот же title: по title тоже запускают, поэтому
	// неоднозначность должна отлавливаться.
	writeDir("a.yaml", validScenario)
	writeDir("b.yaml", strings.Replace(validScenario, "id: 1\n", "id: 2\n", 1))

	_, err := LoadDir(dir)
	if !errors.Is(err, ErrDuplicateTitle) {
		t.Fatalf("ожидалась ErrDuplicateTitle, получено %v", err)
	}
	if !strings.Contains(err.Error(), "a.yaml") || !strings.Contains(err.Error(), "b.yaml") {
		t.Errorf("в ошибке нет обоих файлов: %v", err)
	}
}

func TestLoadDir_SortedAndFiltered(t *testing.T) {
	dir := t.TempDir()
	tpl := func(id int, title string) string {
		return `id: ` + strconv.Itoa(id) + `
title: "` + title + `"
description: "` + title + `"
solution: "` + title + `"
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
	}
	files := map[string]string{
		// a.yaml идёт раньше по имени, но id 10 больше id 2: список должен
		// сортироваться по числовому id, а не по имени файла.
		"b.yml":        tpl(10, "bbb"),
		"a.yaml":       tpl(2, "aaa"),
		"README.md":    "не сценарий",
		".hidden.yaml": tpl(5, "hidden"),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("запись %s: %v", name, err)
		}
	}

	got, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("получено %d сценариев, ожидалось 2", len(got))
	}
	if got[0].ID != 2 || got[1].ID != 10 {
		t.Errorf("порядок не отсортирован по id: %d, %d", got[0].ID, got[1].ID)
	}
}

func TestLoadDir_BrokenFileReported(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte("id: ["), 0o600); err != nil {
		t.Fatalf("запись: %v", err)
	}

	_, err := LoadDir(dir)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ожидалась ErrValidation, получено %v", err)
	}
	if !strings.Contains(err.Error(), "bad.yaml") {
		t.Errorf("в ошибке нет имени файла: %v", err)
	}
}

func TestMatches(t *testing.T) {
	expect := "streaming"
	expectNot := "streaming"

	sc := &Scenario{}

	if !sc.Matches(Detect{Expect: &expect}, "streaming") {
		t.Error("expect: равное значение должно совпадать")
	}
	if sc.Matches(Detect{Expect: &expect}, "stopped") {
		t.Error("expect: неравное значение не должно совпадать")
	}
	if !sc.Matches(Detect{ExpectNot: &expectNot}, "stopped") {
		t.Error("expect_not: неравное значение должно совпадать")
	}
	if sc.Matches(Detect{ExpectNot: &expectNot}, "streaming") {
		t.Error("expect_not: равное значение не должно совпадать")
	}
}

// --- Lint -------------------------------------------------------------------

func TestLint_ApplicationNameNamespace(t *testing.T) {
	for _, query := range []string{
		"SELECT 1 WHERE application_name = 'walrus-pg1'",
		"SELECT 1 WHERE application_name='walrus-pg2'",
	} {
		sc := &Scenario{Inject: []Step{{Type: StepTypeSQL, Target: TargetPrimary, Query: query}}}
		warns := sc.Lint()
		if len(warns) != 1 {
			t.Fatalf("Lint(%q) вернул %d предупреждений: %v", query, len(warns), warns)
		}
		if !strings.Contains(warns[0], "application_name") {
			t.Fatalf("предупреждение не про application_name: %q", warns[0])
		}
		if !strings.Contains(warns[0], "walrus-pg1") {
			t.Fatalf("в предупреждении нет примера правильного имени: %q", warns[0])
		}
	}
}

func TestLint_UnmaskedPgrep(t *testing.T) {
	for _, cmd := range []string{
		"pgrep -f walreceiver",
		"pkill -f 'walreceiver'",
		"pkill -CONT -u postgres -f walreceiver",
	} {
		sc := &Scenario{Inject: []Step{{Type: StepTypeShell, Target: TargetReplica, Cmd: cmd}}}
		warns := sc.Lint()
		if len(warns) != 1 {
			t.Fatalf("Lint(%q) вернул %d предупреждений: %v", cmd, len(warns), warns)
		}
		if !strings.Contains(warns[0], "самосовпадение") {
			t.Fatalf("предупреждение не про самосовпадение: %q", warns[0])
		}
		if !strings.Contains(warns[0], "[w]alreceiver") {
			t.Fatalf("в предупреждении нет примера маски: %q", warns[0])
		}
	}
}

func TestLint_MaskedPgrepNoWarning(t *testing.T) {
	sc := &Scenario{Inject: []Step{{
		Type:   StepTypeShell,
		Target: TargetReplica,
		Cmd:    "pkill -CONT -u postgres -f '[w]alreceiver'",
	}}}
	if warns := sc.Lint(); len(warns) != 0 {
		t.Fatalf("маска [w]alreceiver не должна давать предупреждений: %v", warns)
	}
}

func TestLint_DetectReplicaNonAggregate(t *testing.T) {
	sc := &Scenario{Detect: []Detect{{
		Type:   DetectTypeSQL,
		Target: TargetReplica,
		Query:  "SELECT state FROM pg_stat_replication",
	}}}
	warns := sc.Lint()
	if len(warns) != 1 {
		t.Fatalf("ожидалось 1 предупреждение, получено %d: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "эвристика") {
		t.Fatalf("предупреждение должно явно называть себя эвристикой: %q", warns[0])
	}
	if !strings.Contains(warns[0], "count(") {
		t.Fatalf("в предупреждении нет рекомендуемого count(: %q", warns[0])
	}
}

func TestLint_ReplicaAggregateNoWarning(t *testing.T) {
	sc := &Scenario{Detect: []Detect{{
		Type:   DetectTypeSQL,
		Target: TargetReplica,
		Query:  "SELECT count(*) FROM pg_stat_replication",
	}}}
	if warns := sc.Lint(); len(warns) != 0 {
		t.Fatalf("агрегатный detect на replica не должен давать предупреждений: %v", warns)
	}
}

func TestLint_CleanScenario(t *testing.T) {
	sc := &Scenario{
		Inject: []Step{{
			Type:   StepTypeShell,
			Target: TargetReplica,
			Cmd:    "pkill -CONT -u postgres -f '[w]alreceiver'",
		}},
		Detect: []Detect{{
			Type:   DetectTypeSQL,
			Target: TargetReplica,
			Query:  "SELECT count(*) FROM pg_stat_replication WHERE state = 'streaming'",
		}},
		Resolve: []Step{{
			Type:   StepTypeSQL,
			Target: TargetPrimary,
			Query:  "SELECT pg_drop_replication_slot('orphaned_slot_demo')",
		}},
	}

	warns := sc.Lint()
	if warns == nil {
		t.Fatal("Lint должен возвращать пустой слайс, а не nil")
	}
	if len(warns) != 0 {
		t.Fatalf("чистый сценарий дал предупреждения: %v", warns)
	}
}
