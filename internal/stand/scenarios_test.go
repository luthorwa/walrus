package stand

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedScenariosDir(t *testing.T) {
	home := t.TempDir()
	dir, err := embeddedScenariosDir(func() (string, error) { return home, nil })
	if err != nil {
		t.Fatalf("embeddedScenariosDir: %v", err)
	}
	if !strings.HasPrefix(dir, filepath.Join(home, ".walrus", "scenarios")+string(os.PathSeparator)) {
		t.Fatalf("каталог %q вне ~/.walrus/scenarios", dir)
	}
	for _, name := range []string{".ready", "README.md", "api-view-missing-new-column.yaml"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s не развёрнут: %v", name, err)
		}
		if info.IsDir() {
			t.Fatalf("%s оказался каталогом", name)
		}
	}

	// Повторный вызов переиспользует тот же каталог.
	again, err := embeddedScenariosDir(func() (string, error) { return home, nil })
	if err != nil {
		t.Fatalf("повторный embeddedScenariosDir: %v", err)
	}
	if again != dir {
		t.Fatalf("получен другой каталог: %q != %q", again, dir)
	}
}

func TestEmbeddedScenariosDir_HomeError(t *testing.T) {
	_, err := embeddedScenariosDir(func() (string, error) { return "", errors.New("no home") })
	if err == nil || !strings.Contains(err.Error(), "домашний каталог") {
		t.Fatalf("ошибка = %v", err)
	}
}
