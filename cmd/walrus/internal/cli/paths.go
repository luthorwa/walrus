package cli

import (
	"os"
	"path/filepath"

	"github.com/luthorwa/walrus/internal/stand"
)

// defaultScenariosDir - каталог сценариев относительно текущей директории.
// Он остаётся первым кандидатом: при работе из корня репозитория правки в
// scenarios/ видны без переустановки.
const defaultScenariosDir = "scenarios"

// embeddedScenariosDir - шов для тестов: по умолчанию разворачивает
// встроенные сценарии в ~/.walrus/scenarios/<hash>.
var embeddedScenariosDir = stand.EmbeddedScenariosDir

// resolveScenariosDir выбирает каталог сценариев для запуска "из любой
// директории".
//
// Приоритет:
//  1. явный --scenarios-dir (не трогаем: относительный путь считается от CWD);
//  2. WALRUS_SCENARIOS_DIR;
//  3. ./scenarios (разработка из корня репозитория);
//  4. <каталог бинарника>/scenarios (portable-раскладка);
//  5. встроенные в бинарник сценарии, развёрнутые в ~/.walrus/scenarios/<hash>.
//
// Сценарии всегда соответствуют версии бинарника: отдельная копия в
// <prefix>/share/walrus больше не нужна и не используется. Если ничего не
// найдено, возвращается ./scenarios: LoadDir покажет обычную ошибку с путём,
// а не молча подставит пустой набор.
func resolveScenariosDir(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if dir := os.Getenv("WALRUS_SCENARIOS_DIR"); dir != "" {
		return dir
	}
	candidates := []string{defaultScenariosDir}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "scenarios"))
	}
	if dir, ok := findExistingDir(candidates...); ok {
		return dir
	}
	if dir, err := embeddedScenariosDir(); err == nil && dir != "" {
		return dir
	}
	return defaultScenariosDir
}

// findExistingDir возвращает первый существующий каталог.
// Вынесено отдельно, чтобы проверять приоритеты без os.Executable.
func findExistingDir(candidates ...string) (string, bool) {
	for _, dir := range candidates {
		info, err := os.Stat(dir)
		if err == nil && info.IsDir() {
			return dir, true
		}
	}
	return "", false
}
