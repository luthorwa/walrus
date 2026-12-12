package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
)

// Второй сценарий нужен, чтобы проверить сортировку и поиск в каталоге.
const flowScenarioTwo = `id: 2
title: second-demo
description: "Второй демо-сценарий"
solution: "Демонстрационный разбор."
inject:
  - type: shell
    target: primary
    cmd: "echo inject"
detect:
  - type: shell
    target: primary
    cmd: "echo symptom"
    expect: "true"
    poll_interval: 10ms
    timeout: 100ms
`

func TestLoadScenariosAndFind(t *testing.T) {
	dir, _ := testEnv(t)
	if err := os.WriteFile(filepath.Join(dir, "second.yaml"), []byte(flowScenarioTwo), 0o600); err != nil {
		t.Fatalf("запись сценария: %v", err)
	}

	scs, err := LoadScenarios(dir)
	if err != nil {
		t.Fatalf("LoadScenarios: %v", err)
	}
	if len(scs) != 2 || scs[0].ID != 1 || scs[1].ID != 2 {
		t.Fatalf("каталог загружен неверно: %+v", scs)
	}

	byID, err := LoadScenario(dir, "2")
	if err != nil {
		t.Fatalf("LoadScenario по id: %v", err)
	}
	if byID.Title != "second-demo" {
		t.Fatalf("по id 2 получен сценарий %q", byID.Title)
	}

	byTitle, err := LoadScenario(dir, "demo")
	if err != nil {
		t.Fatalf("LoadScenario по title: %v", err)
	}
	if byTitle.ID != 1 {
		t.Fatalf("по title demo получен id %d", byTitle.ID)
	}

	random, err := FindScenario(scs, "random")
	if err != nil {
		t.Fatalf("FindScenario random: %v", err)
	}
	if random == nil {
		t.Fatal("random вернул nil")
	}

	if _, err := LoadScenario(dir, "нет-такого"); err == nil {
		t.Fatal("несуществующий сценарий должен давать ошибку")
	}
}

func TestFormatSecondsWrapper(t *testing.T) {
	cases := map[int]string{
		0:  "0s",
		-5: "0s",
		9:  "9s",
		90: "1m30s",
	}
	for sec, want := range cases {
		if got := FormatSeconds(sec); got != want {
			t.Fatalf("FormatSeconds(%d) = %q, ожидалось %q", sec, got, want)
		}
	}
}

func TestRecheckTimeoutWrapper(t *testing.T) {
	sc := &scenario.Scenario{
		Detect: []scenario.Detect{{PollInterval: 10 * time.Millisecond, Timeout: 100 * time.Millisecond}},
	}
	if got := RecheckTimeout(sc); got != 100*time.Millisecond {
		t.Fatalf("RecheckTimeout = %s, ожидалось 100ms", got)
	}
}

// Проверяем, что Adapter действительно можно собрать из одного fakeAdapter:
// интерфейс должен покрывать все три роли движка.
func TestAdapterSatisfiedByFake(t *testing.T) {
	var _ Adapter = &fakeAdapter{}
}
