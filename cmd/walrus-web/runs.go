package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"

	"github.com/luthorwa/walrus/internal/runner"
)

var (
	errRunActive = errors.New("запуск уже идёт")
	errNoRun     = errors.New("нет активного запуска")
)

// runManager гарантирует, что во всём веб-сервере одновременно выполняется не
// более одного runner.Run. Это второй рубеж после уникального индекса в
// store: он защищает от двух вкладок, одновременно приславших `run`.
type runManager struct {
	ctx  context.Context
	opts runner.Options
	hub  *hub

	mu     sync.Mutex
	active *activeRun
	wg     sync.WaitGroup
}

type activeRun struct {
	writer *io.PipeWriter
	cancel context.CancelFunc

	scenarioID    int
	scenarioTitle string

	sendMu sync.Mutex
	closed bool
}

// scenarioRef - то, что видно в статусе активного прогона.
type scenarioRef struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

func newRunManager(ctx context.Context, opts runner.Options, h *hub) *runManager {
	return &runManager{ctx: ctx, opts: opts, hub: h}
}

// Start запускает сценарий и подключает его ввод/вывод к общему hub.
// filters и resolved применяются только к ref=random.
func (m *runManager) Start(ref string, filters []string, resolved *bool) error {
	sc, err := runner.ResolveScenario(m.opts.ScenariosDir, ref, filters, m.opts.Store, resolved)
	if err != nil {
		return err
	}

	m.mu.Lock()
	if m.active != nil {
		m.mu.Unlock()
		return errRunActive
	}

	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(m.ctx)
	ar := &activeRun{
		writer:        pw,
		cancel:        cancel,
		scenarioID:    sc.ID,
		scenarioTitle: sc.Title,
	}
	m.active = ar

	out := m.hub.startRun()
	opts := m.opts
	opts.In = pr
	opts.Out = out
	opts.ErrOut = out
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := runner.Run(ctx, opts, strconv.Itoa(sc.ID))
		if err != nil {
			fmt.Fprintf(out, "\r\nОшибка: %v\r\n", err)
		}

		m.hub.endRun()

		m.mu.Lock()
		if m.active == ar {
			m.active = nil
		}
		m.mu.Unlock()

		ar.closeInput()
		cancel()
	}()
	return nil
}

// SendLine передаёт строку из вкладки в stdin общего интерактивного цикла.
func (m *runManager) SendLine(line string) error {
	m.mu.Lock()
	ar := m.active
	m.mu.Unlock()
	if ar == nil {
		return errNoRun
	}
	return ar.send(line)
}

// Cancel прерывает активный прогон. Сначала закрываем stdin: Prompter на
// вопросе «восстановить стенд?» получит EOF и выберет безопасный ответ по
// умолчанию, поэтому откат не зависит от уже закрытой вкладки браузера.
func (m *runManager) Cancel() bool {
	m.mu.Lock()
	ar := m.active
	m.mu.Unlock()
	if ar == nil {
		return false
	}
	ar.closeInput()
	if ar.cancel != nil {
		ar.cancel()
	}
	return true
}

func (m *runManager) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active != nil
}

// Current возвращает ссылку на активный сценарий для баннера и статуса.
func (m *runManager) Current() (scenarioRef, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil {
		return scenarioRef{}, false
	}
	return scenarioRef{ID: m.active.scenarioID, Title: m.active.scenarioTitle}, true
}

// HintsUsed возвращает число подсказок, показанных в активной сессии.
// Источник — store: его обновляет и веб-команда hint, и CLI, поэтому счётчик
// в интерфейсе не зависит от того, откуда пришла команда.
func (m *runManager) HintsUsed() int {
	m.mu.Lock()
	ar := m.active
	m.mu.Unlock()
	if ar == nil || m.opts.Store == nil {
		return 0
	}
	active, err := m.opts.Store.GetActiveSession()
	if err != nil || active == nil || active.ScenarioID != ar.scenarioTitle {
		return 0
	}
	return active.HintsUsed
}

// Wait дожидается завершения текущего прогона (используется при shutdown).
func (m *runManager) Wait() {
	m.wg.Wait()
}

// StopUsedAtShutdown закрывает ввод активного прогона, чтобы Prompter получил
// EOF и завершил сценарий (с восстановлением стенда), а не висел до конца
// процесса.
func (m *runManager) StopUsedAtShutdown() {
	m.mu.Lock()
	ar := m.active
	m.mu.Unlock()
	if ar != nil {
		ar.closeInput()
	}
}

func (a *activeRun) send(line string) error {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	if a.closed {
		return errNoRun
	}
	_, err := io.WriteString(a.writer, line+"\n")
	return err
}

func (a *activeRun) closeInput() {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	if a.closed {
		return
	}
	a.closed = true
	_ = a.writer.Close()
}
