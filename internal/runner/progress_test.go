package runner

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luthorwa/walrus/internal/engine"
	"github.com/luthorwa/walrus/internal/scenario"
)

// syncBuffer - потокобезопасный bytes.Buffer: progressUI пишет из тикер-горутины,
// а тест читает между тиками.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func TestProgressBar(t *testing.T) {
	cases := []struct {
		name        string
		done, total int
		want        string
	}{
		{"пусто", 0, 10, "░░░░░░░░░░"},
		{"половина", 5, 10, "█████░░░░░"},
		{"полностью", 10, 10, "██████████"},
		{"больше total", 11, 10, "██████████"},
		{"отрицательный done", -3, 10, "░░░░░░░░░░"},
		{"total не задан", 5, 0, "░░░░░░░░░░"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := progressBar(c.done, c.total, progressBarWidth); got != c.want {
				t.Fatalf("progressBar(%d, %d) = %q, ожидалось %q", c.done, c.total, got, c.want)
			}
		})
	}

	if got := progressBar(0, 0, 0); got != "" {
		t.Fatalf("нулевая ширина дала %q", got)
	}
}

func TestWalrusWaveWraps(t *testing.T) {
	for frame := 0; frame < len(walrusWaves)*2; frame++ {
		want := walrusWaves[frame%len(walrusWaves)]
		if got := walrusWave(frame); got != want {
			t.Fatalf("walrusWave(%d) = %q, ожидалось %q", frame, got, want)
		}
	}
}

func TestRunProgressLine(t *testing.T) {
	updates := 0
	p := newRunProgress(2, func() { updates++ })

	if got := p.Line(time.Second, 0); !strings.Contains(got, "Морж выходит на лёд") {
		t.Fatalf("до старта получено %q", got)
	}

	p.Update(engine.ProgressEvent{
		Stage: engine.ProgressStageInject,
		Index: 1,
		Total: 2,
		Step:  scenario.Step{Type: "shell", Target: "primary"},
	})
	got := p.Line(time.Second, 1)
	for _, sub := range []string{"inject: shell → primary", "1/2", progressBar(1, 2, progressBarWidth)} {
		if !strings.Contains(got, sub) {
			t.Fatalf("inject-строка %q не содержит %q", got, sub)
		}
	}

	p.Update(engine.ProgressEvent{Stage: engine.ProgressStageDetect})
	if got := p.Line(time.Second, 2); !strings.Contains(got, "Морж ждёт, когда треснет лёд") {
		t.Fatalf("detect-строка %q", got)
	}

	if updates != 2 {
		t.Fatalf("onChange вызван %d раз, ожидалось 2", updates)
	}
}

func TestRecheckLineClampsPercent(t *testing.T) {
	cases := []struct {
		name    string
		elapsed time.Duration
		timeout time.Duration
		want    string
	}{
		{"начало", 0, 10 * time.Second, " 0%"},
		{"середина", 5 * time.Second, 10 * time.Second, "50%"},
		{"после таймаута", 20 * time.Second, 10 * time.Second, "100%"},
		{"timeout не задан", 5 * time.Second, 0, " 0%"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := recheckLine(c.elapsed, c.timeout, 0)
			if !strings.Contains(got, c.want) {
				t.Fatalf("recheckLine = %q, ожидалось вхождение %q", got, c.want)
			}
			if !strings.Contains(got, "Морж проверяет полынью") {
				t.Fatalf("recheckLine потерял подпись: %q", got)
			}
		})
	}
}

func TestProgressUIDisabledWritesNothing(t *testing.T) {
	var out bytes.Buffer
	u := newProgressUI(&out, false)
	if u.Enabled() {
		t.Fatal("Enabled должен быть false")
	}

	stop := u.Start(func(time.Duration, int) string { return "nope" })
	stop()
	stop() // идемпотентность

	u.Redraw()
	if out.Len() != 0 {
		t.Fatalf("отключённый прогресс что-то написал: %q", out.String())
	}

	lw := u.LogWriter(&out)
	if lw != &out {
		t.Fatal("LogWriter должен возвращать исходный writer без обёртки")
	}
	if _, err := lw.Write([]byte("log\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := out.String(); got != "log\n" {
		t.Fatalf("лог = %q, ожидалось %q", got, "log\n")
	}
}

func TestProgressUIEnabledDrawsLogAndTicks(t *testing.T) {
	var out syncBuffer
	u := newProgressUI(&out, true)
	if !u.Enabled() {
		t.Fatal("Enabled должен быть true")
	}

	stop := u.Start(func(_ time.Duration, frame int) string {
		return fmt.Sprintf("frame-%d", frame)
	})
	if got := out.String(); !strings.Contains(got, "\r\x1b[Kframe-0") {
		t.Fatalf("стартовая отрисовка не найдена: %q", got)
	}

	lw := u.LogWriter(&out)
	if _, err := lw.Write([]byte("log\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "\r\x1b[Klog\n") {
		t.Fatalf("лог не перерисовал строку: %q", got)
	}

	// Тикер перерисовывает строку сам; ждём один интервал с запасом.
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "frame-1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := out.String(); !strings.Contains(got, "frame-1") {
		t.Fatalf("тикер не перерисовал строку: %q", got)
	}

	u.Redraw()
	stop()
	stop() // повторный вызов не должен паниковать

	if got := out.String(); !strings.HasSuffix(got, "\r\x1b[K") {
		t.Fatalf("остановка не очистила строку: %q", got)
	}
}
