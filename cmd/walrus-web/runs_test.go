package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

func TestActiveRunSendAndClose(t *testing.T) {
	pr, pw := io.Pipe()
	ar := &activeRun{writer: pw}

	lines := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	if err := ar.send("hint"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case got := <-lines:
		if got != "hint" {
			t.Fatalf("получено %q, ожидалось hint", got)
		}
	case <-time.After(time.Second):
		t.Fatal("строка не дошла до stdin прогона")
	}

	ar.closeInput()
	ar.closeInput() // повторный вызов не должен паниковать

	if err := ar.send("after-close"); !errors.Is(err, errNoRun) {
		t.Fatalf("после closeInput send вернул %v, ожидался errNoRun", err)
	}

	select {
	case _, ok := <-lines:
		if ok {
			t.Fatal("после closeInput reader должен получить EOF")
		}
	case <-time.After(time.Second):
		t.Fatal("pipe не закрылся после closeInput")
	}
}

func TestRunManagerWithoutActiveRun(t *testing.T) {
	m := newRunManager(context.Background(), runner.Options{}, newHub())

	if m.Active() {
		t.Fatal("новый менеджер не должен быть активен")
	}
	if _, ok := m.Current(); ok {
		t.Fatal("Current без прогона должен возвращать false")
	}
	if err := m.SendLine("hint"); !errors.Is(err, errNoRun) {
		t.Fatalf("SendLine без прогона = %v, ожидался errNoRun", err)
	}

	// Shutdown без активного прогона не должен паниковать.
	m.StopUsedAtShutdown()
	m.Wait()
}

func TestRunManagerCurrentRef(t *testing.T) {
	m := newRunManager(context.Background(), runner.Options{}, newHub())
	pr, pw := io.Pipe()
	defer pr.Close()

	m.active = &activeRun{
		writer:        pw,
		cancel:        func() {},
		scenarioID:    81,
		scenarioTitle: "pgbouncer-max-client-conn-reached",
	}

	ref, ok := m.Current()
	if !ok || ref.ID != 81 || ref.Title != "pgbouncer-max-client-conn-reached" {
		t.Fatalf("Current = %+v, %v", ref, ok)
	}
	if !m.Active() {
		t.Fatal("Active должен быть true при активном прогоне")
	}

	m.StopUsedAtShutdown()
	if err := m.SendLine("hint"); !errors.Is(err, errNoRun) {
		t.Fatalf("после shutdown SendLine = %v, ожидался errNoRun", err)
	}
}

func TestRunManagerHintsUsed(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	m := newRunManager(context.Background(), runner.Options{Store: st}, newHub())
	if got := m.HintsUsed(); got != 0 {
		t.Fatalf("HintsUsed без прогона = %d, ожидался 0", got)
	}

	sessionID, err := st.StartSession("replication-lag")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := st.UpdateHintsUsed(sessionID, 2); err != nil {
		t.Fatalf("UpdateHintsUsed: %v", err)
	}

	m.active = &activeRun{scenarioID: 68, scenarioTitle: "other-scenario"}
	if got := m.HintsUsed(); got != 0 {
		t.Fatalf("HintsUsed для чужого сценария = %d, ожидался 0", got)
	}

	m.active = &activeRun{scenarioID: 68, scenarioTitle: "replication-lag"}
	if got := m.HintsUsed(); got != 2 {
		t.Fatalf("HintsUsed = %d, ожидалось 2", got)
	}
}

// webTestAdapter подменяет Docker в runManager.Start: симптом сразу
// обнаружен, шаги ничего не делают.
type webTestAdapter struct{}

func (webTestAdapter) Resolve(_ context.Context, target string) (string, error) {
	return "container-" + target, nil
}

func (webTestAdapter) RunStep(_ context.Context, _ scenario.Step) error { return nil }

func (webTestAdapter) Check(_ context.Context, _ scenario.Detect) (string, error) {
	return "1", nil
}

func TestRunManagerStartRandomFilters(t *testing.T) {
	srv := newTestServer(t)
	m := newRunManager(context.Background(), runner.Options{
		ScenariosDir: srv.cfg.ScenariosDir,
		Store:        srv.store,
		Adapter:      webTestAdapter{},
	}, srv.hub)

	c := &wsClient{send: make(chan []byte, 1024), done: make(chan struct{})}
	srv.hub.add(c)

	if err := m.Start("random", []string{"junior", "Ops"}, nil); err != nil {
		t.Fatalf("Start random junior Ops: %v", err)
	}
	ref, ok := m.Current()
	if !ok || ref.ID != 1 {
		t.Fatalf("Current = %+v, %v; ожидался сценарий id 1", ref, ok)
	}
	if err := m.SendLine("giveup"); err != nil {
		t.Fatalf("SendLine: %v", err)
	}
	m.Wait()
	if m.Active() {
		t.Fatal("после Wait активный прогон должен исчезнуть")
	}
}

// TestRunManagerHintUpdatesHintsUsed проверяет, что статус активной сессии
// видит подсказку, полученную командой hint из терминала, а не только из UI.
func TestRunManagerHintUpdatesHintsUsed(t *testing.T) {
	srv := newTestServer(t)
	m := newRunManager(context.Background(), runner.Options{
		ScenariosDir: srv.cfg.ScenariosDir,
		Store:        srv.store,
		Adapter:      webTestAdapter{},
	}, srv.hub)

	c := &wsClient{send: make(chan []byte, 1024), done: make(chan struct{})}
	srv.hub.add(c)

	if err := m.Start("1", nil, nil); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := m.SendLine("hint"); err != nil {
		t.Fatalf("SendLine hint: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for m.HintsUsed() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("HintsUsed = %d, ожидалось 1", m.HintsUsed())
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := m.SendLine("giveup"); err != nil {
		t.Fatalf("SendLine giveup: %v", err)
	}
	m.Wait()
}

// TestRunManagerStartLifecycle проходит полный путь веб-прогона без Docker:
// загрузка сценария, запрет второго прогона, ввод giveup через общий stdin,
// завершение и снятие активной сессии.
func TestRunManagerStartLifecycle(t *testing.T) {
	srv := newTestServer(t)
	m := newRunManager(context.Background(), runner.Options{
		ScenariosDir: srv.cfg.ScenariosDir,
		Store:        srv.store,
		Adapter:      webTestAdapter{},
	}, srv.hub)

	// Буфера с запасом хватает на весь вывод прогона: на этом клиенте не
	// должно срабатывать отключение переполненной очереди.
	c := &wsClient{send: make(chan []byte, 1024), done: make(chan struct{})}
	srv.hub.add(c)

	if err := m.Start("999", nil, nil); err == nil {
		t.Fatal("несуществующий сценарий должен давать ошибку")
	}
	if m.Active() {
		t.Fatal("неудачный Start не должен оставлять активный прогон")
	}

	if err := m.Start("1", nil, nil); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !m.Active() {
		t.Fatal("после Start менеджер должен быть активен")
	}
	ref, ok := m.Current()
	if !ok || ref.ID != 1 || ref.Title != "replication-lag" {
		t.Fatalf("Current = %+v, %v", ref, ok)
	}

	if err := m.Start("2", nil, nil); !errors.Is(err, errRunActive) {
		t.Fatalf("второй Start = %v, ожидался errRunActive", err)
	}

	if err := m.SendLine("giveup"); err != nil {
		t.Fatalf("SendLine: %v", err)
	}
	m.Wait()

	if m.Active() {
		t.Fatal("после Wait активный прогон должен исчезнуть")
	}
	if _, ok := m.Current(); ok {
		t.Fatal("Current после завершения должен вернуть false")
	}
	if srv.hub.isActive() {
		t.Fatal("hub должен снять флаг active после endRun")
	}

	var out bytes.Buffer
drain:
	for {
		select {
		case msg := <-c.send:
			out.Write(msg)
		default:
			break drain
		}
	}
	if !strings.Contains(out.String(), "gave_up") {
		t.Fatalf("в выводе нет gave_up:\n%s", out.String())
	}

	active, err := srv.store.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active != nil {
		t.Fatalf("сессия осталась активной: %+v", active)
	}
}
