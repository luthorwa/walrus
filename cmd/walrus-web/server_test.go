package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

const scenarioOne = `id: 1
title: replication-lag
grade: junior
description: "Репликация отстаёт"
solution: "Разбор сценария."
category: ops-incident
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
hints:
  - "первая подсказка"
  - "вторая подсказка"
`

const scenarioTwo = `id: 2
title: wrong-join
description: "JOIN теряет строки"
solution: "Разбор сценария."
category: sql-correctness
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
hints:
  - "единственная подсказка"
`

func newTestServer(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"one.yaml":      scenarioOne,
		"two.yaml":      scenarioTwo,
		"catalog.html":  "<!doctype html><title>Сценарии</title>",
		"scenario.html": "<!doctype html><title>Сценарий</title>",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("запись сценария: %v", err)
		}
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	return newServer(config{
		ScenariosDir: dir,
		StaticDir:    dir,
		Nodes:        map[string]int{"walrus-pg1": 5432},
	}, st, nil)
}

func getJSON(t *testing.T, url string, out any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("разбор JSON: %v", err)
		}
	}
	return resp.StatusCode
}

func TestScenariosAPI_FilterAndFields(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var catalog catalogDTO
	status := getJSON(t, ts.URL+"/api/scenarios?category=sql-correctness", &catalog)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if catalog.Total != 1 || len(catalog.Items) != 1 {
		t.Fatalf("ожидался один сценарий, получено %+v", catalog)
	}
	item := catalog.Items[0]
	if item.ID != 2 || item.Title != "wrong-join" || item.Category != "sql-correctness" {
		t.Fatalf("неверный элемент каталога: %+v", item)
	}
	if len(catalog.Categories) != 2 {
		t.Fatalf("ожидались обе категории, получено %v", catalog.Categories)
	}
	if catalog.CategoryCounts["ops-incident"] != 1 || catalog.CategoryCounts["sql-correctness"] != 1 {
		t.Fatalf("неверные счётчики категорий: %v", catalog.CategoryCounts)
	}

	var byQuery catalogDTO
	getJSON(t, ts.URL+"/api/scenarios?q=lag", &byQuery)
	if byQuery.Total != 1 || byQuery.Items[0].ID != 1 {
		t.Fatalf("поиск q=lag вернул %+v", byQuery)
	}

	var byID catalogDTO
	getJSON(t, ts.URL+"/api/scenarios?q=2", &byID)
	if byID.Total != 1 || byID.Items[0].Title != "wrong-join" {
		t.Fatalf("поиск по id вернул %+v", byID)
	}
}

func TestScenariosAPI_GradeFilter(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var junior catalogDTO
	getJSON(t, ts.URL+"/api/scenarios?grade=junior", &junior)
	if junior.Total != 1 || junior.Items[0].ID != 1 {
		t.Fatalf("grade=junior вернул %+v", junior)
	}
	if junior.GradeCounts[scenario.GradeJunior] != 1 {
		t.Fatalf("неверные счётчики grade: %v", junior.GradeCounts)
	}

	var senior catalogDTO
	getJSON(t, ts.URL+"/api/scenarios?grade=senior", &senior)
	if senior.Total != 0 {
		t.Fatalf("grade=senior вернул %+v", senior)
	}
}

func TestScenarioDetailAPI_Hints(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var card cardDTO
	status := getJSON(t, ts.URL+"/api/scenarios/1", &card)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if card.Title != "replication-lag" || len(card.Hints) != 2 {
		t.Fatalf("неверная карточка: %+v", card)
	}
	if card.Grade != scenario.GradeJunior {
		t.Fatalf("grade = %q, ожидался %q", card.Grade, scenario.GradeJunior)
	}
	if card.Hints[0] != "первая подсказка" {
		t.Fatalf("подсказки не совпадают: %v", card.Hints)
	}
	if card.Solution != "Разбор сценария." {
		t.Fatalf("solution = %q", card.Solution)
	}

	// По title тоже можно открыть карточку.
	var byTitle cardDTO
	getJSON(t, ts.URL+"/api/scenarios/wrong-join", &byTitle)
	if byTitle.ID != 2 {
		t.Fatalf("поиск по title вернул %+v", byTitle)
	}

	if status := getJSON(t, ts.URL+"/api/scenarios/999", nil); status != http.StatusNotFound {
		t.Fatalf("несуществующий сценарий: status = %d, ожидался 404", status)
	}
}

// Без Docker-клиента health обязан вернуть 503 и валидный JSON, а не паниковать:
// в юнит-тестах и при сломанном сокете фронтенд должен показать ошибку.
func TestHealthAPIWithoutDocker(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var health runner.Health
	status := getJSON(t, ts.URL+"/api/cluster/health", &health)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, ожидался 503", status)
	}
	if health.Healthy {
		t.Fatalf("без Docker кластер не может быть healthy: %+v", health)
	}
	if health.Error == "" || health.Nodes == nil || len(health.Nodes) != 0 {
		t.Fatalf("неверный ответ health: %+v", health)
	}
}

// Каталог открывается по короткому адресу /catalog и отдаётся как HTML из
// того же статического каталога, что и консоль.
func TestCatalogPage(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/catalog")
	if err != nil {
		t.Fatalf("GET /catalog: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, ожидался 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, ожидался text/html", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q, ожидался no-cache", cc)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("чтение тела: %v", err)
	}
	if !strings.Contains(string(body), "Сценарии") {
		t.Fatalf("в ответе нет заголовка каталога: %q", string(body))
	}
}

// Карточка сценария отдаётся по /scenario/{id} тем же статическим файлом:
// id разбирает клиент, сервер не подставляет данные в HTML.
func TestScenarioPage(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/scenario/1")
	if err != nil {
		t.Fatalf("GET /scenario/1: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, ожидался 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, ожидался text/html", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q, ожидался no-cache", cc)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("чтение тела: %v", err)
	}
	if !strings.Contains(string(body), "Сценарий") {
		t.Fatalf("в ответе нет заголовка карточки: %q", string(body))
	}
}
