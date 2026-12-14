package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseTime_AllFormats(t *testing.T) {
	ts := time.Now().UTC().Truncate(time.Second)
	cases := []string{
		ts.Format(time.RFC3339Nano),
		ts.Format(time.RFC3339),
		ts.Format("2006-01-02 15:04:05.999999999-07:00"),
		ts.Format("2006-01-02 15:04:05"),
		ts.Format("2006-01-02"),
	}
	for _, raw := range cases {
		got, err := parseTime(raw)
		if err != nil {
			t.Fatalf("parseTime(%q): %v", raw, err)
		}
		if got.IsZero() {
			t.Fatalf("parseTime(%q) вернул нулевое время", raw)
		}
	}
	if _, err := parseTime("not-a-time"); err == nil {
		t.Fatal("ожидалась ошибка для невалидного времени")
	}
}

func TestNilAndEmptyStoreHelpers(t *testing.T) {
	var nilStore *Store
	if err := nilStore.Close(); err != nil {
		t.Fatalf("Close у nil Store = %v", err)
	}
	if got := nilStore.Path(); got != "" {
		t.Fatalf("Path у nil Store = %q", got)
	}
	if _, err := nilStore.dbHandle(); !errors.Is(err, ErrClosed) {
		t.Fatalf("dbHandle у nil Store = %v", err)
	}

	empty := &Store{}
	if err := empty.Close(); err != nil {
		t.Fatalf("Close у пустого Store = %v", err)
	}
	if got := empty.Path(); got != "" {
		t.Fatalf("Path у пустого Store = %q", got)
	}
	if _, err := empty.dbHandle(); !errors.Is(err, ErrClosed) {
		t.Fatalf("dbHandle у пустого Store = %v", err)
	}
}

func TestOpen_ErrorPaths(t *testing.T) {
	t.Run("родительский путь является файлом", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if _, err := Open(filepath.Join(file, "state.db")); err == nil {
			t.Fatal("Open с файлом вместо каталога должен падать")
		}
	})

	t.Run("путь БД является каталогом", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := Open(dir); err == nil {
			t.Fatal("Open с каталогом вместо файла БД должен падать")
		}
	})

	t.Run("не удаётся создать каталог по умолчанию", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "home-as-file")
		if err := os.WriteFile(home, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		if _, err := Open(""); err == nil {
			t.Fatal("Open(\"\") при HOME-файле должен падать")
		}
	})

	t.Run("несовместимая схема", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bad-schema.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE sessions (id INTEGER PRIMARY KEY, wrong TEXT)`); err != nil {
			_ = db.Close()
			t.Fatalf("создание несовместимой схемы: %v", err)
		}
		_ = db.Close()
		if _, err := Open(path); err == nil {
			t.Fatal("Open с несовместимой схемой должен падать")
		}
	})
}

func TestScanHelpers_ParseAndScanErrors(t *testing.T) {
	s := openTestStore(t)

	row := s.db.QueryRow(`SELECT 1, 'scn', 'bad-time', NULL, 'in_progress', 0`)
	if _, err := scanSession(row); err == nil || !strings.Contains(err.Error(), "не удалось разобрать время") {
		t.Fatalf("scanSession с битым started_at: %v", err)
	}

	row = s.db.QueryRow(`SELECT 1, 'scn', ?, 'bad-finish', 'solved', 0`, formatTime(time.Now()))
	if _, err := scanSession(row); err == nil || !strings.Contains(err.Error(), "не удалось разобрать время") {
		t.Fatalf("scanSession с битым finished_at: %v", err)
	}

	row = s.db.QueryRow(`SELECT 1`)
	if _, err := scanSession(row); err == nil {
		t.Fatal("scanSession должен вернуть ошибку Scan")
	}

	row = s.db.QueryRow(`SELECT 'scn', 10, 'bad-time', 0`)
	if _, err := scanBestTime(row); err == nil || !strings.Contains(err.Error(), "не удалось разобрать время") {
		t.Fatalf("scanBestTime с битым achieved_at: %v", err)
	}

	row = s.db.QueryRow(`SELECT 1`)
	if _, err := scanBestTime(row); err == nil {
		t.Fatal("scanBestTime должен вернуть ошибку Scan")
	}
}

func TestQueries_DatabaseErrors(t *testing.T) {
	t.Run("StartSession: ошибка INSERT", func(t *testing.T) {
		s := openTestStore(t)
		if _, err := s.db.Exec(`CREATE TRIGGER fail_session_insert BEFORE INSERT ON sessions
			BEGIN SELECT RAISE(ABORT, 'insert boom'); END`); err != nil {
			t.Fatalf("CREATE TRIGGER: %v", err)
		}
		if _, err := s.StartSession("scn"); err == nil || !strings.Contains(err.Error(), "insert boom") {
			t.Fatalf("StartSession = %v, ожидалась ошибка trigger", err)
		}
	})

	t.Run("FinishSession: ошибка UPDATE", func(t *testing.T) {
		s := openTestStore(t)
		id, err := s.StartSession("scn")
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		if _, err := s.db.Exec(`CREATE TRIGGER fail_session_update BEFORE UPDATE ON sessions
			BEGIN SELECT RAISE(ABORT, 'update boom'); END`); err != nil {
			t.Fatalf("CREATE TRIGGER: %v", err)
		}
		if err := s.FinishSession(id, StatusSolved, 0); err == nil || !strings.Contains(err.Error(), "update boom") {
			t.Fatalf("FinishSession = %v, ожидалась ошибка trigger", err)
		}
	})

	t.Run("UpdateHintsUsed: ошибка UPDATE", func(t *testing.T) {
		s := openTestStore(t)
		id, err := s.StartSession("scn")
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		if _, err := s.db.Exec(`CREATE TRIGGER fail_hints_update BEFORE UPDATE ON sessions
			BEGIN SELECT RAISE(ABORT, 'hints boom'); END`); err != nil {
			t.Fatalf("CREATE TRIGGER: %v", err)
		}
		if err := s.UpdateHintsUsed(id, 1); err == nil || !strings.Contains(err.Error(), "hints boom") {
			t.Fatalf("UpdateHintsUsed = %v, ожидалась ошибка trigger", err)
		}
	})

	t.Run("RecordBestTime: ошибка INSERT", func(t *testing.T) {
		s := openTestStore(t)
		if _, err := s.db.Exec(`CREATE TRIGGER fail_best_insert BEFORE INSERT ON best_times
			BEGIN SELECT RAISE(ABORT, 'best boom'); END`); err != nil {
			t.Fatalf("CREATE TRIGGER: %v", err)
		}
		if _, err := s.RecordBestTime("scn", 10, 0); err == nil || !strings.Contains(err.Error(), "best boom") {
			t.Fatalf("RecordBestTime = %v, ожидалась ошибка trigger", err)
		}
	})

	t.Run("GetActiveSession: битая строка", func(t *testing.T) {
		s := openTestStore(t)
		if _, err := s.db.Exec(
			`INSERT INTO sessions (scenario_id, started_at, finished_at, status, hints_used)
			 VALUES ('scn', 'broken', NULL, ?, 0)`, StatusInProgress); err != nil {
			t.Fatalf("INSERT: %v", err)
		}
		if _, err := s.GetActiveSession(); err == nil || !strings.Contains(err.Error(), "активная сессия") {
			t.Fatalf("GetActiveSession = %v, ожидалась ошибка разбора", err)
		}
	})

	t.Run("GetBestTime: битая строка", func(t *testing.T) {
		s := openTestStore(t)
		if _, err := s.db.Exec(
			`INSERT INTO best_times (scenario_id, best_seconds, achieved_at, hints_used)
			 VALUES ('scn', 10, 'broken', 0)`); err != nil {
			t.Fatalf("INSERT: %v", err)
		}
		if _, err := s.GetBestTime("scn"); err == nil || !strings.Contains(err.Error(), "рекорд") {
			t.Fatalf("GetBestTime = %v, ожидалась ошибка разбора", err)
		}
	})
}
