package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// openTestStore открывает in-memory хранилище и закрывает его по завершении теста.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(memoryDSN)
	if err != nil {
		t.Fatalf("Open(%q): %v", memoryDSN, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// --- Open / Close -----------------------------------------------------------

func TestOpen_DefaultPath_CreatesStateDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // windows

	s, err := Open("")
	if err != nil {
		t.Fatalf("Open(\"\"): %v", err)
	}
	defer func() { _ = s.Close() }()

	want := filepath.Join(home, stateDirName, stateFileName)
	if s.Path() != want {
		t.Fatalf("Path() = %q, ожидалось %q", s.Path(), want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("файл БД не создан: %v", err)
	}
}

func TestOpen_CustomPath_CreatesParentDirs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "deep", "state.db")

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	defer func() { _ = s.Close() }()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("файл БД не создан: %v", err)
	}
}

func TestOpen_File_UsesDeleteJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	defer func() { _ = s.Close() }()

	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "delete" {
		t.Fatalf("journal_mode = %q, ожидался delete (WAL небезопасен на bind-mount хоста и контейнера)", mode)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); err == nil {
			t.Fatalf("файл %s не должен создаваться в режиме delete", path+suffix)
		}
	}
}

func TestOpen_Memory_AppliesSchema(t *testing.T) {
	s := openTestStore(t)
	// Схема применена, если запросы к обеим таблицам не падают.
	if _, err := s.GetActiveSession(); err != nil {
		t.Fatalf("GetActiveSession на пустой БД: %v", err)
	}
	if _, err := s.GetBestTime("нет-такого"); err != nil {
		t.Fatalf("GetBestTime на пустой БД: %v", err)
	}
}

func TestClose_Idempotent(t *testing.T) {
	s, err := Open(memoryDSN)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("первый Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("повторный Close должен быть no-op, получено: %v", err)
	}
}

func TestClosedStore_ReturnsErrClosed(t *testing.T) {
	s, err := Open(memoryDSN)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := s.StartSession("scn"); !errors.Is(err, ErrClosed) {
		t.Errorf("StartSession: ожидался ErrClosed, получено %v", err)
	}
	if err := s.FinishSession(1, StatusSolved, 0); !errors.Is(err, ErrClosed) {
		t.Errorf("FinishSession: ожидался ErrClosed, получено %v", err)
	}
	if _, err := s.GetActiveSession(); !errors.Is(err, ErrClosed) {
		t.Errorf("GetActiveSession: ожидался ErrClosed, получено %v", err)
	}
	if _, err := s.RecordBestTime("scn", 10, 0); !errors.Is(err, ErrClosed) {
		t.Errorf("RecordBestTime: ожидался ErrClosed, получено %v", err)
	}
	if _, err := s.GetBestTime("scn"); !errors.Is(err, ErrClosed) {
		t.Errorf("GetBestTime: ожидался ErrClosed, получено %v", err)
	}
}

// --- StartSession / GetActiveSession ----------------------------------------

func TestStartSession_ThenGetActiveSession(t *testing.T) {
	s := openTestStore(t)

	before := time.Now().Add(-time.Second)
	id, err := s.StartSession("scn-1")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if id <= 0 {
		t.Fatalf("id = %d, ожидался положительный", id)
	}

	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil {
		t.Fatal("ожидалась активная сессия, получен nil")
	}
	if active.ID != id {
		t.Errorf("ID = %d, ожидался %d", active.ID, id)
	}
	if active.ScenarioID != "scn-1" {
		t.Errorf("ScenarioID = %q, ожидался %q", active.ScenarioID, "scn-1")
	}
	if active.Status != StatusInProgress {
		t.Errorf("Status = %q, ожидался %q", active.Status, StatusInProgress)
	}
	if active.FinishedAt != nil {
		t.Errorf("FinishedAt = %v, ожидался nil", active.FinishedAt)
	}
	if active.HintsUsed != 0 {
		t.Errorf("HintsUsed = %d, ожидался 0", active.HintsUsed)
	}
	if active.StartedAt.Before(before) || active.StartedAt.After(time.Now().Add(time.Second)) {
		t.Errorf("StartedAt = %v, вне разумного интервала", active.StartedAt)
	}
}

func TestStartSession_TrimsScenarioID(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.StartSession("  scn-trim  "); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil || active.ScenarioID != "scn-trim" {
		t.Fatalf("ScenarioID = %+v, ожидался %q", active, "scn-trim")
	}
}

func TestStartSession_InvalidArgs(t *testing.T) {
	s := openTestStore(t)

	for _, scenarioID := range []string{"", "   ", "\t\n"} {
		if _, err := s.StartSession(scenarioID); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("StartSession(%q): ожидался ErrInvalidArgument, получено %v", scenarioID, err)
		}
	}
}

func TestGetActiveSession_None(t *testing.T) {
	s := openTestStore(t)

	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active != nil {
		t.Fatalf("ожидался nil, получено %+v", active)
	}
}

func TestGetActiveSession_PicksLatestUnfinished(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Эмулируем БД, созданную до появления уникального индекса: тогда две
	// незавершённые сессии могли появиться из-за гонки. При следующем Open
	// миграция должна оставить активной последнюю, а старую закрыть как reset.
	if _, err := s.db.Exec(`DROP INDEX sessions_single_active_idx`); err != nil {
		t.Fatalf("DROP INDEX: %v", err)
	}
	now := time.Now()
	insert := func(scenarioID string, startedAt time.Time) int64 {
		t.Helper()
		res, err := s.db.Exec(
			`INSERT INTO sessions (scenario_id, started_at, finished_at, status, hints_used)
			 VALUES (?, ?, NULL, ?, 0)`,
			scenarioID, formatTime(startedAt), StatusInProgress)
		if err != nil {
			t.Fatalf("insert %q: %v", scenarioID, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatalf("LastInsertId: %v", err)
		}
		return id
	}
	firstID := insert("scn-a", now.Add(-time.Minute))
	secondID := insert("scn-b", now)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatalf("повторный Open: %v", err)
	}
	defer func() { _ = s.Close() }()

	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil {
		t.Fatal("ожидалась активная сессия, получен nil")
	}
	if active.ID != secondID {
		t.Errorf("ID = %d, ожидалась последняя сессия %d (первая: %d)", active.ID, secondID, firstID)
	}

	// Дубликат закрыт как reset: возобновить его нельзя, а оставлять
	// in_progress -- значит нарушить инвариант уникального индекса.
	var (
		status     string
		finishedAt *string
	)
	row := s.db.QueryRow(`SELECT status, finished_at FROM sessions WHERE id = ?`, firstID)
	if err := row.Scan(&status, &finishedAt); err != nil {
		t.Fatalf("чтение первой сессии: %v", err)
	}
	if status != StatusReset || finishedAt == nil {
		t.Errorf("первая сессия = (%q, %v), ожидалось (%q, не NULL)", status, finishedAt, StatusReset)
	}
}

func TestStartSession_RejectsWhenActive(t *testing.T) {
	s := openTestStore(t)

	firstID, err := s.StartSession("scn-a")
	if err != nil {
		t.Fatalf("первый StartSession: %v", err)
	}

	secondID, err := s.StartSession("scn-b")
	if !errors.Is(err, ErrSessionAlreadyActive) {
		t.Fatalf("второй StartSession: ожидался ErrSessionAlreadyActive, получено %v", err)
	}
	if secondID != 0 {
		t.Errorf("id = %d, при конфликте ожидался 0", secondID)
	}

	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil || active.ID != firstID || active.ScenarioID != "scn-a" {
		t.Fatalf("активная сессия = %+v, ожидалась первая (id=%d, scn-a)", active, firstID)
	}

	// Вторая строка in_progress не создана даже в истории.
	var count int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE status = ? AND finished_at IS NULL`,
		StatusInProgress).Scan(&count); err != nil {
		t.Fatalf("COUNT: %v", err)
	}
	if count != 1 {
		t.Fatalf("активных строк = %d, ожидалась ровно 1", count)
	}
}

func TestStartSession_Concurrent_OnlyOneSucceeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	const workers = 16

	// У каждого "процесса" своё подключение к одному файлу: один Store с
	// SetMaxOpenConns(1) сериализовал бы вызовы сам и не проверил бы защиту
	// на уровне БД.
	stores := make([]*Store, workers)
	for i := range stores {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("Open #%d: %v", i, err)
		}
		stores[i] = s
		t.Cleanup(func() { _ = s.Close() })
	}

	type result struct {
		id  int64
		err error
	}

	start := make(chan struct{}) // barrier: все горутины стартуют одновременно
	results := make(chan result, workers)
	var wg sync.WaitGroup

	for i, s := range stores {
		wg.Add(1)
		go func(i int, s *Store) {
			defer wg.Done()
			<-start
			id, err := s.StartSession(fmt.Sprintf("scn-%d", i))
			results <- result{id: id, err: err}
		}(i, s)
	}

	close(start)
	wg.Wait()
	close(results)

	var (
		succeeded int
		conflicts int
	)
	for res := range results {
		switch {
		case res.err == nil:
			succeeded++
			if res.id <= 0 {
				t.Errorf("успешный StartSession вернул id=%d", res.id)
			}
		case errors.Is(res.err, ErrSessionAlreadyActive):
			conflicts++
			if res.id != 0 {
				t.Errorf("ErrSessionAlreadyActive вернул id=%d, ожидался 0", res.id)
			}
		default:
			t.Errorf("неожиданная ошибка StartSession: %v", res.err)
		}
	}

	if succeeded != 1 {
		t.Errorf("успешных StartSession = %d, ожидался ровно 1", succeeded)
	}
	if conflicts != workers-1 {
		t.Errorf("ErrSessionAlreadyActive = %d, ожидалось %d", conflicts, workers-1)
	}

	// Независимо от исхода гонки в БД ровно одна активная строка.
	active, err := stores[0].GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil {
		t.Fatal("после гонки нет активной сессии")
	}
	var count int
	if err := stores[0].db.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE status = ? AND finished_at IS NULL`,
		StatusInProgress).Scan(&count); err != nil {
		t.Fatalf("COUNT: %v", err)
	}
	if count != 1 {
		t.Fatalf("активных строк = %d, ожидалась ровно 1", count)
	}
}

func TestGetActiveSession_SkipsFinishedSessions(t *testing.T) {
	s := openTestStore(t)

	firstID, err := s.StartSession("scn-a")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := s.FinishSession(firstID, StatusSolved, 1); err != nil {
		t.Fatalf("FinishSession: %v", err)
	}

	secondID, err := s.StartSession("scn-b")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil || active.ID != secondID {
		t.Fatalf("ожидалась сессия %d, получено %+v", secondID, active)
	}

	if err := s.FinishSession(secondID, StatusGaveUp, 0); err != nil {
		t.Fatalf("FinishSession: %v", err)
	}
	active, err = s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active != nil {
		t.Fatalf("ожидался nil после завершения всех сессий, получено %+v", active)
	}
}

// --- FinishSession ----------------------------------------------------------

func TestFinishSession_ClosesActiveSession(t *testing.T) {
	for _, status := range []string{StatusSolved, StatusGaveUp, StatusReset} {
		t.Run(status, func(t *testing.T) {
			s := openTestStore(t)

			id, err := s.StartSession("scn")
			if err != nil {
				t.Fatalf("StartSession: %v", err)
			}
			if err := s.FinishSession(id, status, 2); err != nil {
				t.Fatalf("FinishSession: %v", err)
			}

			active, err := s.GetActiveSession()
			if err != nil {
				t.Fatalf("GetActiveSession: %v", err)
			}
			if active != nil {
				t.Fatalf("после завершения ожидался nil, получено %+v", active)
			}
		})
	}
}

func TestFinishSession_RejectsInProgress(t *testing.T) {
	s := openTestStore(t)

	id, err := s.StartSession("scn")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	err = s.FinishSession(id, StatusInProgress, 0)
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ожидался ErrInvalidArgument, получено %v", err)
	}

	// Сессия должна остаться активной: отклонённый вызов ничего не записал.
	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil || active.ID != id {
		t.Fatalf("сессия %d должна остаться активной, получено %+v", id, active)
	}
	if active.FinishedAt != nil {
		t.Errorf("FinishedAt = %v, ожидался nil", active.FinishedAt)
	}
}

func TestFinishSession_InvalidArgs(t *testing.T) {
	s := openTestStore(t)

	id, err := s.StartSession("scn")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	tests := []struct {
		name      string
		sessionID int64
		status    string
		hintsUsed int
	}{
		{name: "нулевой id", sessionID: 0, status: StatusSolved},
		{name: "отрицательный id", sessionID: -1, status: StatusSolved},
		{name: "пустой статус", sessionID: id, status: ""},
		{name: "пробелы вместо статуса", sessionID: id, status: "   "},
		{name: "неизвестный статус", sessionID: id, status: "abandoned"},
		{name: "статус в верхнем регистре", sessionID: id, status: "SOLVED"},
		{name: "отрицательные подсказки", sessionID: id, status: StatusSolved, hintsUsed: -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := s.FinishSession(tc.sessionID, tc.status, tc.hintsUsed)
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("ожидался ErrInvalidArgument, получено %v", err)
			}
		})
	}
}

func TestFinishSession_SessionNotFound(t *testing.T) {
	s := openTestStore(t)

	if err := s.FinishSession(4242, StatusSolved, 0); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("ожидался ErrSessionNotFound, получено %v", err)
	}
}

func TestFinishSession_PersistsFinishedAtAndHints(t *testing.T) {
	s := openTestStore(t)

	id, err := s.StartSession("scn")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	before := time.Now().Add(-time.Second)
	if err := s.FinishSession(id, StatusSolved, 3); err != nil {
		t.Fatalf("FinishSession: %v", err)
	}

	// Публичного геттера по id нет, поэтому читаем напрямую (тест в том же пакете).
	var (
		finishedAt *string
		status     string
		hints      int
	)
	row := s.db.QueryRow(`SELECT finished_at, status, hints_used FROM sessions WHERE id = ?`, id)
	if err := row.Scan(&finishedAt, &status, &hints); err != nil {
		t.Fatalf("чтение сессии: %v", err)
	}
	if finishedAt == nil {
		t.Fatal("finished_at = NULL, ожидалось значение")
	}
	parsed, err := parseTime(*finishedAt)
	if err != nil {
		t.Fatalf("parseTime: %v", err)
	}
	if parsed.Before(before) || parsed.After(time.Now().Add(time.Second)) {
		t.Errorf("finished_at = %v, вне разумного интервала", parsed)
	}
	if status != StatusSolved {
		t.Errorf("status = %q, ожидался %q", status, StatusSolved)
	}
	if hints != 3 {
		t.Errorf("hints_used = %d, ожидалось 3", hints)
	}
}

// --- UpdateHintsUsed --------------------------------------------------------

func TestUpdateHintsUsed_UpdatesActiveSession(t *testing.T) {
	s := openTestStore(t)

	id, err := s.StartSession("scn")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if err := s.UpdateHintsUsed(id, 2); err != nil {
		t.Fatalf("UpdateHintsUsed(2): %v", err)
	}
	active, err := s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil || active.ID != id {
		t.Fatalf("ожидалась активная сессия id=%d, получено %+v", id, active)
	}
	if active.HintsUsed != 2 {
		t.Fatalf("HintsUsed=%d, ожидалось 2", active.HintsUsed)
	}

	// Повторное обновление перезаписывает, а не суммирует.
	if err := s.UpdateHintsUsed(id, 3); err != nil {
		t.Fatalf("UpdateHintsUsed(3): %v", err)
	}
	active, err = s.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession после второго обновления: %v", err)
	}
	if active.HintsUsed != 3 {
		t.Fatalf("HintsUsed=%d, ожидалось 3", active.HintsUsed)
	}
}

func TestUpdateHintsUsed_InvalidArgs(t *testing.T) {
	s := openTestStore(t)

	id, err := s.StartSession("scn")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	for _, tc := range []struct {
		name      string
		sessionID int64
		hintsUsed int
	}{
		{name: "нулевой id", sessionID: 0, hintsUsed: 1},
		{name: "отрицательный id", sessionID: -1, hintsUsed: 1},
		{name: "отрицательные подсказки", sessionID: id, hintsUsed: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.UpdateHintsUsed(tc.sessionID, tc.hintsUsed); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("ожидался ErrInvalidArgument, получено %v", err)
			}
		})
	}
}

func TestUpdateHintsUsed_SessionNotFound(t *testing.T) {
	s := openTestStore(t)

	if err := s.UpdateHintsUsed(4242, 1); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("неизвестный id: ожидался ErrSessionNotFound, получено %v", err)
	}

	// Закрытая сессия: дописывать hints_used в историю нельзя.
	id, err := s.StartSession("scn")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := s.FinishSession(id, StatusSolved, 1); err != nil {
		t.Fatalf("FinishSession: %v", err)
	}
	if err := s.UpdateHintsUsed(id, 2); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("закрытая сессия: ожидался ErrSessionNotFound, получено %v", err)
	}
}

// --- RecordBestTime / GetBestTime -------------------------------------------

func TestGetBestTime_NoRecord(t *testing.T) {
	s := openTestStore(t)

	best, err := s.GetBestTime("нет-рекорда")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if best != nil {
		t.Fatalf("ожидался nil, получено %+v", best)
	}
}

func TestGetBestTime_InvalidArgs(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.GetBestTime(""); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ожидался ErrInvalidArgument, получено %v", err)
	}
}

func TestRecordBestTime_Sequence(t *testing.T) {
	s := openTestStore(t)

	// 1. Первый результат -- всегда рекорд.
	improved, err := s.RecordBestTime("scn", 120, 0)
	if err != nil {
		t.Fatalf("RecordBestTime(120): %v", err)
	}
	if !improved {
		t.Fatal("первый результат должен считаться улучшением")
	}

	best, err := s.GetBestTime("scn")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if best == nil || best.BestSeconds != 120 || best.HintsUsed != 0 {
		t.Fatalf("рекорд = %+v, ожидалось 120с / 0 подсказок", best)
	}

	// 2. Хуже текущего -- не улучшение, рекорд не меняется.
	improved, err = s.RecordBestTime("scn", 200, 2)
	if err != nil {
		t.Fatalf("RecordBestTime(200): %v", err)
	}
	if improved {
		t.Fatal("результат хуже рекорда не должен считаться улучшением")
	}
	best, err = s.GetBestTime("scn")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if best.BestSeconds != 120 || best.HintsUsed != 0 {
		t.Fatalf("рекорд изменился на %+v, ожидалось 120с / 0 подсказок", best)
	}

	// 3. Лучше текущего -- улучшение, поля перезаписаны.
	improved, err = s.RecordBestTime("scn", 90, 1)
	if err != nil {
		t.Fatalf("RecordBestTime(90): %v", err)
	}
	if !improved {
		t.Fatal("результат лучше рекорда должен считаться улучшением")
	}
	best, err = s.GetBestTime("scn")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if best.BestSeconds != 90 || best.HintsUsed != 1 {
		t.Fatalf("рекорд = %+v, ожидалось 90с / 1 подсказка", best)
	}
	if best.AchievedAt.IsZero() {
		t.Error("AchievedAt не проставлен")
	}
}

func TestRecordBestTime_EqualIsNotImprovement(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.RecordBestTime("scn", 60, 0); err != nil {
		t.Fatalf("RecordBestTime: %v", err)
	}
	first, err := s.GetBestTime("scn")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}

	improved, err := s.RecordBestTime("scn", 60, 5)
	if err != nil {
		t.Fatalf("RecordBestTime (равное время): %v", err)
	}
	if improved {
		t.Fatal("равное время не должно считаться улучшением")
	}

	second, err := s.GetBestTime("scn")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if second.BestSeconds != 60 || second.HintsUsed != 0 {
		t.Errorf("рекорд = %+v, ожидалось 60с / 0 подсказок", second)
	}
	if !second.AchievedAt.Equal(first.AchievedAt) {
		t.Errorf("AchievedAt изменился (%v -> %v) при равном времени",
			first.AchievedAt, second.AchievedAt)
	}
}

func TestRecordBestTime_InvalidArgs(t *testing.T) {
	s := openTestStore(t)

	tests := []struct {
		name       string
		scenarioID string
		seconds    int
		hintsUsed  int
	}{
		{name: "пустой scenario_id", scenarioID: "", seconds: 10},
		{name: "пробелы в scenario_id", scenarioID: "  ", seconds: 10},
		{name: "отрицательные секунды", scenarioID: "scn", seconds: -1},
		{name: "отрицательные подсказки", scenarioID: "scn", seconds: 10, hintsUsed: -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.RecordBestTime(tc.scenarioID, tc.seconds, tc.hintsUsed); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("ожидался ErrInvalidArgument, получено %v", err)
			}
		})
	}
}

// --- персистентность --------------------------------------------------------

func TestPersistence_SurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	id, err := s.StartSession("scn-persist")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if _, err := s.RecordBestTime("scn-persist", 42, 1); err != nil {
		t.Fatalf("RecordBestTime: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Имитация перезапуска CLI: тот же файл, новый процесс.
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("повторный Open: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	active, err := reopened.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active == nil || active.ID != id || active.ScenarioID != "scn-persist" {
		t.Fatalf("активная сессия не пережила переоткрытие: %+v", active)
	}

	best, err := reopened.GetBestTime("scn-persist")
	if err != nil {
		t.Fatalf("GetBestTime: %v", err)
	}
	if best == nil || best.BestSeconds != 42 {
		t.Fatalf("рекорд не пережил переоткрытие: %+v", best)
	}

	// И завершить её можно уже в "новом" процессе.
	if err := reopened.FinishSession(id, StatusSolved, 2); err != nil {
		t.Fatalf("FinishSession после переоткрытия: %v", err)
	}
	active, err = reopened.GetActiveSession()
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if active != nil {
		t.Fatalf("ожидался nil, получено %+v", active)
	}
}
