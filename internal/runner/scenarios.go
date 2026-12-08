package runner

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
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

// randomScenarioRef - зарезервированное имя для случайного сценария. Title
// с таким значением запускается только по числовому id.
const randomScenarioRef = "random"

// findScenario принимает числовой id (1, 2, ...), title (replication-lag)
// или random.
func findScenario(scs []*scenario.Scenario, ref string) (*scenario.Scenario, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, contextf(ErrScenarioNotFound, "пустой id/title сценария")
	}
	if ref == randomScenarioRef {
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
	if len(scs) == 0 {
		return nil, contextf(ErrScenarioNotFound, "нет доступных сценариев для random")
	}
	return scs[rand.IntN(len(scs))], nil
}

// formatSeconds печатает длительность в человекочитаемом виде.
func formatSeconds(sec int) string {
	if sec <= 0 {
		return "0s"
	}
	return (time.Duration(sec) * time.Second).String()
}
