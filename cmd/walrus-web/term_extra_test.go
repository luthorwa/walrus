package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTermManagerPathsAndEnv(t *testing.T) {
	t.Run("shellPath: конфиг важнее окружения", func(t *testing.T) {
		t.Setenv("WALRUS_SHELL", "/env/shell")
		m := newTermManager(config{Shell: "  /bin/custom  "})
		if got := m.shellPath(); got != "/bin/custom" {
			t.Fatalf("shellPath = %q, ожидался /bin/custom", got)
		}
	})

	t.Run("shellPath: WALRUS_SHELL и fallback", func(t *testing.T) {
		t.Setenv("WALRUS_SHELL", "  /env/shell  ")
		if got := newTermManager(config{}).shellPath(); got != "/env/shell" {
			t.Fatalf("shellPath из env = %q", got)
		}
		t.Setenv("WALRUS_SHELL", "")
		t.Setenv("PATH", "")
		if got := newTermManager(config{}).shellPath(); got != "/bin/sh" {
			t.Fatalf("fallback shellPath = %q, ожидался /bin/sh", got)
		}
	})

	t.Run("scenariosDir только существующий каталог", func(t *testing.T) {
		dir := t.TempDir()
		abs, err := filepath.Abs(dir)
		if err != nil {
			t.Fatalf("Abs: %v", err)
		}
		if got := newTermManager(config{ScenariosDir: dir}).scenariosDir(); got != abs {
			t.Fatalf("scenariosDir = %q, ожидался %q", got, abs)
		}
		if got := newTermManager(config{ScenariosDir: filepath.Join(dir, "missing")}).scenariosDir(); got != "" {
			t.Fatalf("несуществующий каталог дал %q", got)
		}
		file := filepath.Join(dir, "file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if got := newTermManager(config{ScenariosDir: file}).scenariosDir(); got != "" {
			t.Fatalf("файл вместо каталога дал %q", got)
		}
	})

	t.Run("env: PGHOST, HOME и каталог сценариев", func(t *testing.T) {
		dir := t.TempDir()
		m := newTermManager(config{DBHost: "  db.local  ", ScenariosDir: dir})
		env := m.env("/bin/sh", "/home/walrus")
		values := map[string]string{}
		for _, item := range env {
			k, v, ok := strings.Cut(item, "=")
			if ok {
				values[k] = v
			}
		}
		if values["PGHOST"] != "db.local" || values["WALRUS_DB_HOST"] != "db.local" {
			t.Fatalf("хост БД не проброшен: PGHOST=%q WALRUS_DB_HOST=%q", values["PGHOST"], values["WALRUS_DB_HOST"])
		}
		if values["HOME"] != "/home/walrus" || values["USER"] != termUser || values["LOGNAME"] != termUser {
			t.Fatalf("переменные HOME/USER/LOGNAME = %q/%q/%q", values["HOME"], values["USER"], values["LOGNAME"])
		}
		if !strings.HasPrefix(values["HISTFILE"], "/home/walrus/") {
			t.Fatalf("HISTFILE = %q", values["HISTFILE"])
		}
		if values["WALRUS_READONLY"] != "1" {
			t.Fatalf("WALRUS_READONLY = %q, ожидалось 1", values["WALRUS_READONLY"])
		}
		abs, _ := filepath.Abs(dir)
		if values["WALRUS_SCENARIOS_DIR"] != abs {
			t.Fatalf("WALRUS_SCENARIOS_DIR = %q, ожидался %q", values["WALRUS_SCENARIOS_DIR"], abs)
		}
	})

	t.Run("dbHost по умолчанию localhost", func(t *testing.T) {
		if got := newTermManager(config{}).dbHost(); got != "localhost" {
			t.Fatalf("dbHost = %q", got)
		}
	})
}

func TestTermManagerGetAndSessionLifecycle(t *testing.T) {
	m := newTermManager(config{Shell: "/bin/sh", ScenariosDir: t.TempDir()})
	if _, ok := m.Get("missing"); ok {
		t.Fatal("Get несуществующей сессии вернул true")
	}

	sess, err := m.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, ok := m.Get(sess.id)
	if !ok || got != sess {
		t.Fatalf("Get(%q) = (%p, %v), ожидалась сессия %p", sess.id, got, ok, sess)
	}

	c1 := testClient()
	sess.attach(c1)
	if msg := readTermMessage(t, c1); msg.Type != "ready" {
		t.Fatalf("первое сообщение = %+v, ожидался ready", msg)
	}
	// История (баннер) приходит отдельным output-сообщением.
	if msg := readTermMessage(t, c1); msg.Type != "output" {
		t.Fatalf("второе сообщение = %+v, ожидался output с баннером", msg)
	}

	// Переподключение новым клиентом закрывает старое соединение.
	c2 := testClient()
	sess.attach(c2)
	if !c1.closed.Load() {
		t.Fatal("старый клиент должен быть закрыт при переподключении")
	}
	if msg := readTermMessage(t, c2); msg.Type != "ready" {
		t.Fatalf("c2 первое сообщение = %+v, ожидался ready", msg)
	}
	_ = readTermMessage(t, c2) // история

	// Busy на свежей сессии: дочернего процесса ещё нет.
	if sess.Busy() {
		t.Fatal("свежая сессия не должна быть busy")
	}
	sess.Write("sleep 3\n")
	deadline := time.Now().Add(4 * time.Second)
	for !sess.Busy() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !sess.Busy() {
		t.Fatal("Busy не увидел дочерний процесс sleep")
	}

	// Пустой ввод и некорректный resize — no-op.
	sess.Write("")
	sess.Resize(0, 10)
	sess.Resize(1500, 10)

	sess.detach(c2)
	sess.Close()
	sess.Close() // повторный Close безопасен

	if _, ok := m.Get(sess.id); ok {
		t.Fatal("после Close сессия должна исчезнуть из менеджера")
	}
	if sess.Busy() {
		t.Fatal("закрытая сессия не может быть busy")
	}
	sess.Write("echo after-close\n")
	sess.Resize(80, 24)

	// Подключение к уже закрытой сессии отдаёт ready, историю и exit.
	c3 := testClient()
	sess.attach(c3)
	var types []string
	for i := 0; i < 4; i++ {
		msg := readTermMessage(t, c3)
		types = append(types, msg.Type)
		if msg.Type == "exit" {
			break
		}
	}
	if len(types) == 0 || types[len(types)-1] != "exit" {
		t.Fatalf("закрытая сессия не прислала exit: %v", types)
	}
	sess.detach(c3)
}
