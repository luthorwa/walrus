package cli

import (
	"strings"
	"testing"
)

func TestReadonlyMode(t *testing.T) {
	cases := map[string]bool{
		"":      false,
		"0":     false,
		"false": false,
		"мусор": false,
		"1":     true,
		"true":  true,
		"TRUE":  true,
		"on":    true,
	}
	for value, want := range cases {
		t.Setenv(readonlyEnv, value)
		if got := readonlyMode(); got != want {
			t.Fatalf("readonlyMode() при %s=%q = %v, ожидалось %v", readonlyEnv, value, got, want)
		}
	}
}

func TestReadonlyBlocksRun(t *testing.T) {
	t.Setenv(readonlyEnv, "1")
	cmd := newRunCommand(&rootOptions{in: strings.NewReader("")})
	cmd.SetArgs([]string{"1"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("ожидалась ошибка запуска сценария в режиме только для чтения")
	}
	if !strings.Contains(err.Error(), "диагностической вкладке") {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

func TestReadonlyBlocksReset(t *testing.T) {
	t.Setenv(readonlyEnv, "1")
	cmd := newResetCommand(&rootOptions{})
	if err := cmd.Execute(); err == nil {
		t.Fatal("ожидалась ошибка reset в режиме только для чтения")
	} else if !strings.Contains(err.Error(), "диагностической вкладке") {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}
