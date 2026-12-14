package scenario

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad_DetectUnmarshalEdgeCases(t *testing.T) {
	t.Run("detect не словарь", func(t *testing.T) {
		content := `id: 1
title: x
description: x
solution: x
inject:
  - type: shell
    target: primary
    cmd: "true"
detect:
  - just-a-string
`
		_, err := loadString(t, content)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "словарь") {
			t.Fatalf("err = %v, ожидалась ошибка про словарь", err)
		}
	})

	t.Run("expect списком", func(t *testing.T) {
		content := strings.Replace(validScenario, `expect_not: "streaming"`, `expect_not: [a, b]`, 1)
		_, err := loadString(t, content)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "скаляр") {
			t.Fatalf("err = %v, ожидалась ошибка про скалярное значение", err)
		}
	})

	t.Run("poll_interval null", func(t *testing.T) {
		content := strings.Replace(validScenario, "poll_interval: 2s", "poll_interval: null", 1)
		_, err := loadString(t, content)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "poll_interval") {
			t.Fatalf("err = %v, ожидалась ошибка обязательного poll_interval", err)
		}
	})

	t.Run("poll_interval списком", func(t *testing.T) {
		content := strings.Replace(validScenario, "poll_interval: 2s", "poll_interval: [2s]", 1)
		_, err := loadString(t, content)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "строк") {
			t.Fatalf("err = %v, ожидалась ошибка про строку с единицами", err)
		}
	})
}

func TestLoad_PathIsDirectoryAndSecondDocumentBroken(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil || errors.Is(err, ErrFileNotFound) {
		t.Fatalf("Load каталога = %v, ожидалась ошибка чтения", err)
	}

	// Второй документ с синтаксической ошибкой должен дать ErrValidation.
	dir := t.TempDir()
	path := filepath.Join(dir, "multi.yaml")
	if err := os.WriteFile(path, []byte(validScenario+"\n---\n[unclosed\n"), 0o600); err != nil {
		t.Fatalf("запись: %v", err)
	}
	if _, err := Load(path); !errors.Is(err, ErrValidation) {
		t.Fatalf("Load с битым вторым документом = %v, ожидался ErrValidation", err)
	}
}

func TestLoadDir_ErrorPaths(t *testing.T) {
	if _, err := LoadDir(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, ErrFileNotFound) {
		t.Fatalf("LoadDir отсутствующего каталога = %v, ожидался ErrFileNotFound", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadDir(file); err == nil {
		t.Fatal("LoadDir файла должен возвращать ошибку")
	}
}

func TestValidate_NilAndDetectFields(t *testing.T) {
	var nilScenario *Scenario
	if err := nilScenario.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("Validate(nil) = %v, ожидался ErrValidation", err)
	}

	base := func(t *testing.T) *Scenario {
		t.Helper()
		sc, err := loadString(t, validScenario)
		if err != nil {
			t.Fatalf("loadString: %v", err)
		}
		return sc
	}

	t.Run("пустой тип шага", func(t *testing.T) {
		sc := base(t)
		sc.Inject[0].Type = ""
		if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), "inject[0].type") {
			t.Fatalf("Validate = %v, ожидалась ошибка inject[0].type", err)
		}
	})

	t.Run("detect без типа и target", func(t *testing.T) {
		sc := base(t)
		sc.Detect[0].Type = ""
		sc.Detect[0].Target = ""
		err := sc.Validate()
		if err == nil {
			t.Fatal("ожидалась ошибка валидации")
		}
		for _, part := range []string{"detect[0].type", "detect[0].target"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("в ошибке нет %q: %v", part, err)
			}
		}
	})

	t.Run("detect shell без cmd", func(t *testing.T) {
		sc := base(t)
		sc.Detect[0] = Detect{
			Type:         DetectTypeShell,
			Target:       TargetPrimary,
			Expect:       strPtr("true"),
			PollInterval: time.Second,
		}
		if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), "detect[0].cmd") {
			t.Fatalf("Validate = %v, ожидалась ошибка detect[0].cmd", err)
		}
	})

	t.Run("отрицательный timeout", func(t *testing.T) {
		sc := base(t)
		sc.Detect[0].Timeout = -time.Second
		if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("Validate = %v, ожидалась ошибка timeout", err)
		}
	})
}

func strPtr(s string) *string { return &s }

func TestLint_NilAndDuplicates(t *testing.T) {
	var sc *Scenario
	if warns := sc.Lint(); len(warns) != 0 {
		t.Fatalf("Lint(nil) = %v, ожидался пустой срез", warns)
	}
	dup := &Scenario{Inject: []Step{{
		Type: StepTypeShell, Target: TargetPrimary,
		Cmd: "pgrep -f 'walreceiver'; pgrep -f 'walreceiver'",
	}}}
	if warns := dup.Lint(); len(warns) != 1 {
		t.Fatalf("одинаковый шаблон должен давать одно предупреждение: %v", warns)
	}
	empty := &Scenario{Inject: []Step{{Type: StepTypeShell, Target: TargetPrimary}}}
	if warns := empty.Lint(); len(warns) != 0 {
		t.Fatalf("пустая команда не должна давать предупреждений: %v", warns)
	}
}
