package stand

import (
	"os"
	"path/filepath"
	"testing"
)

// Каталоги прошлых версий ассетов не должны копиться: после обновления
// бинарника рядом с актуальным каталогом остаётся только он.
func TestPruneStaleStandDirs(t *testing.T) {
	parent := t.TempDir()
	current := filepath.Join(parent, "aaaaaaaaaaaaaaaa")
	stale := filepath.Join(parent, "bbbbbbbbbbbbbbbb")
	pending := filepath.Join(parent, ".extract-1234")
	noMarker := filepath.Join(parent, "cccccccccccccccc")
	foreign := filepath.Join(parent, "not-a-hash")
	for _, dir := range []string{current, stale, pending, noMarker, foreign} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	// Маркер .ready есть только у настоящих каталогов ассетов.
	for _, dir := range []string{current, stale} {
		if err := os.WriteFile(filepath.Join(dir, ".ready"), []byte("hash"), 0o600); err != nil {
			t.Fatalf("write marker: %v", err)
		}
	}

	pruneStaleStandDirs(current)

	if _, err := os.Stat(current); err != nil {
		t.Errorf("актуальный каталог удалён: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("старый каталог с маркером должен быть удалён, err = %v", err)
	}
	for _, dir := range []string{pending, noMarker, foreign} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("каталог %s не должен удаляться: %v", filepath.Base(dir), err)
		}
	}
}

func TestIsStandDirName(t *testing.T) {
	cases := map[string]bool{
		"0123456789abcdef":  true,
		"AAAAAAAAAAAAAAAA":  false,
		"0123456789abcde":   false,
		"0123456789abcdef0": false,
		"":                  false,
		".extract-abcdef1":  false,
	}
	for name, want := range cases {
		if got := isStandDirName(name); got != want {
			t.Errorf("isStandDirName(%q) = %v, ожидалось %v", name, got, want)
		}
	}
}
