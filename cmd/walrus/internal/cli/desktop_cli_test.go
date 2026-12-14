package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luthorwa/walrus/internal/desktop"
)

func TestDesktopCommandInstallAndRemove(t *testing.T) {
	home := t.TempDir()
	desktopDir := filepath.Join(home, "Desktop")
	mgr := &desktop.Manager{
		GOOS:       "linux",
		HomeDir:    func() (string, error) { return home, nil },
		Executable: func() (string, error) { return filepath.Join(home, "walrus"), nil },
		DesktopDir: desktopDir,
	}
	var out bytes.Buffer
	opts := &rootOptions{out: &out, errOut: &out, desktop: mgr}

	cmd := newDesktopCommand(opts)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"install"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("desktop install: %v", err)
	}
	shortcut := filepath.Join(desktopDir, "walrus.desktop")
	if _, err := os.Stat(shortcut); err != nil {
		t.Fatalf("ярлык не создан: %v", err)
	}
	if !strings.Contains(out.String(), "Приложение:") ||
		!strings.Contains(out.String(), "Ярлык на рабочем столе:") ||
		!strings.Contains(out.String(), "127.0.0.1:8080") {
		t.Fatalf("вывод install:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "share", "applications", "walrus.desktop")); err != nil {
		t.Fatalf("пункт меню приложений не создан: %v", err)
	}

	out.Reset()
	remove := newDesktopCommand(opts)
	remove.SetOut(&out)
	remove.SetArgs([]string{"remove"})
	if err := remove.Execute(); err != nil {
		t.Fatalf("desktop remove: %v", err)
	}
	if _, err := os.Stat(shortcut); !os.IsNotExist(err) {
		t.Fatalf("ярлык не удалён: %v", err)
	}
	if !strings.Contains(out.String(), "Ярлык удалён") {
		t.Fatalf("вывод remove:\n%s", out.String())
	}
}

func TestReadonlyBlocksDesktop(t *testing.T) {
	t.Setenv(readonlyEnv, "1")
	opts := &rootOptions{out: &bytes.Buffer{}, desktop: &desktop.Manager{GOOS: "linux"}}
	for _, sub := range []string{"install", "remove"} {
		cmd := newDesktopCommand(opts)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetArgs([]string{sub})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "диагностической вкладке") {
			t.Fatalf("desktop %s в readonly = %v", sub, err)
		}
	}
}
