package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Явный --scenarios-dir важнее env и автопоиска.
func TestResolveScenariosDir_Explicit(t *testing.T) {
	t.Setenv("WALRUS_SCENARIOS_DIR", "/from-env")
	if got := resolveScenariosDir("custom"); got != "custom" {
		t.Fatalf("получено %q, ожидалось custom", got)
	}
}

// WALRUS_SCENARIOS_DIR важнее автопоиска.
func TestResolveScenariosDir_Env(t *testing.T) {
	t.Setenv("WALRUS_SCENARIOS_DIR", "/from-env")
	if got := resolveScenariosDir(""); got != "/from-env" {
		t.Fatalf("получено %q, ожидалось /from-env", got)
	}
}

// Если ./scenarios есть, он важнее встроенных сценариев.
func TestResolveScenariosDir_PrefersCWD(t *testing.T) {
	t.Setenv("WALRUS_SCENARIOS_DIR", "")
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll("scenarios", 0o755); err != nil {
		t.Fatal(err)
	}
	old := embeddedScenariosDir
	t.Cleanup(func() { embeddedScenariosDir = old })
	embeddedScenariosDir = func() (string, error) {
		t.Fatal("встроенные сценарии не должны запрашиваться при наличии ./scenarios")
		return "", nil
	}

	if got := resolveScenariosDir(""); got != defaultScenariosDir {
		t.Fatalf("получено %q, ожидалось %q", got, defaultScenariosDir)
	}
}

// Если внешнего каталога нет, используются встроенные сценарии.
func TestResolveScenariosDir_FallsBackToEmbedded(t *testing.T) {
	t.Setenv("WALRUS_SCENARIOS_DIR", "")
	t.Chdir(t.TempDir())
	embedded := filepath.Join(t.TempDir(), "embedded", "scenarios")
	old := embeddedScenariosDir
	t.Cleanup(func() { embeddedScenariosDir = old })
	embeddedScenariosDir = func() (string, error) { return embedded, nil }

	if got := resolveScenariosDir(""); got != embedded {
		t.Fatalf("получено %q, ожидалось %q", got, embedded)
	}
}

// Если развернуть встроенные сценарии не удалось, остаётся ./scenarios.
func TestResolveScenariosDir_EmbeddedError(t *testing.T) {
	t.Setenv("WALRUS_SCENARIOS_DIR", "")
	t.Chdir(t.TempDir())
	old := embeddedScenariosDir
	t.Cleanup(func() { embeddedScenariosDir = old })
	embeddedScenariosDir = func() (string, error) { return "", errors.New("нет доступа") }

	if got := resolveScenariosDir(""); got != defaultScenariosDir {
		t.Fatalf("получено %q, ожидалось %q", got, defaultScenariosDir)
	}
}

func TestFindExistingDir_PrefersFirst(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd")
	exeDir := filepath.Join(base, "bin")
	for _, dir := range []string{cwd, filepath.Join(exeDir, "scenarios")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	got, ok := findExistingDir(cwd, filepath.Join(exeDir, "scenarios"))
	if !ok || got != cwd {
		t.Fatalf("получено %q, %v, ожидалось %q", got, ok, cwd)
	}
}

// Если ./scenarios нет, берём каталог рядом с бинарником.
func TestFindExistingDir_BinaryDir(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd")
	exeScenarios := filepath.Join(base, "bin", "scenarios")
	if err := os.MkdirAll(exeScenarios, 0o755); err != nil {
		t.Fatal(err)
	}

	got, ok := findExistingDir(cwd, exeScenarios)
	if !ok || got != exeScenarios {
		t.Fatalf("получено %q, %v, ожидалось %q", got, ok, exeScenarios)
	}
}

// Ничего не нашли - ok=false, вызывающий сам решает, что делать.
func TestFindExistingDir_NotFound(t *testing.T) {
	base := t.TempDir()
	if _, ok := findExistingDir(filepath.Join(base, "cwd"), filepath.Join(base, "bin", "scenarios")); ok {
		t.Fatal("ожидалось, что каталог не найден")
	}
}

// Файл с именем scenarios - не каталог, его игнорируем.
func TestFindExistingDir_FileIsNotDir(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "scenarios")
	if err := os.WriteFile(file, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := findExistingDir(file); ok {
		t.Fatal("файл не должен считаться каталогом сценариев")
	}
}
