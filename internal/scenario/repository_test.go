package scenario

import (
	"path/filepath"
	"runtime"
	"testing"
)

// TestRepositoryScenarios загружает реальный каталог сценариев репозитория:
// так go test ловит битый YAML, дубли id/title и предупреждения lint ещё до
// запуска Docker-стенда.
func TestRepositoryScenarios(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller не вернул путь к тесту")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "scenarios")

	scenarios, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir(%s): %v", dir, err)
	}
	if len(scenarios) == 0 {
		t.Fatalf("в каталоге %s нет сценариев", dir)
	}

	found := make(map[int]string, len(scenarios))
	for _, sc := range scenarios {
		found[sc.ID] = sc.Title
		if warns := sc.Lint(); len(warns) > 0 {
			t.Errorf("сценарий %d %q: предупреждения lint: %v", sc.ID, sc.Title, warns)
		}
		if sc.Title == "random" {
			t.Errorf("сценарий %d использует зарезервированный title random", sc.ID)
		}
	}

	for id := 98; id <= 179; id++ {
		if _, ok := found[id]; !ok {
			t.Errorf("в каталоге нет сценария id %d", id)
		}
	}
}
