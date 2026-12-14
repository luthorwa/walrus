package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakeRunner struct {
	calls []string
	err   error
	noOut bool
}

func (f *fakeRunner) Run(name string, args ...string) error {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.err != nil {
		return f.err
	}
	if f.noOut {
		return nil
	}
	if name == "sips" {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--out" {
				_ = os.WriteFile(args[i+1], []byte("png"), 0o644)
			}
		}
	}
	if name == "iconutil" {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-o" {
				_ = os.WriteFile(args[i+1], []byte("icns"), 0o644)
			}
		}
	}
	return nil
}

func newTestManager(t *testing.T, goos string, runner CommandRunner) (*Manager, string, string) {
	t.Helper()
	home := t.TempDir()
	desktopDir := filepath.Join(home, "Desktop")
	bin := filepath.Join(home, "my walrus", "walrus")
	appsDir := filepath.Join(home, "Applications")
	if goos == "linux" {
		appsDir = filepath.Join(home, ".local", "share", "applications")
	}
	return &Manager{
		GOOS:            goos,
		HomeDir:         func() (string, error) { return home, nil },
		Executable:      func() (string, error) { return bin, nil },
		DesktopDir:      desktopDir,
		ApplicationsDir: appsDir,
		Runner:          runner,
	}, home, desktopDir
}

func TestInstallLinuxAndRemove(t *testing.T) {
	runner := &fakeRunner{}
	m, home, desktopDir := newTestManager(t, "linux", runner)
	installed, err := m.Install()
	if err != nil {
		t.Fatalf("Install linux: %v", err)
	}
	appsDir := filepath.Join(home, ".local", "share", "applications")
	appPath := filepath.Join(appsDir, "walrus.desktop")
	shortcut := filepath.Join(desktopDir, "walrus.desktop")
	if installed.AppPath != appPath || installed.ShortcutPath != shortcut {
		t.Fatalf("installed = %+v, ожидались %q и %q", installed, appPath, shortcut)
	}
	for _, path := range []string{appPath, shortcut} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Fatalf("%s должен быть исполняемым: %o", path, info.Mode().Perm())
		}
		data, _ := os.ReadFile(path)
		content := string(data)
		support := filepath.Join(home, ".walrus", "desktop")
		runScript := filepath.Join(support, "run.command")
		for _, want := range []string{
			"Type=Application",
			"Name=Walrus",
			"Terminal=true",
			"Exec=\"" + runScript + "\"",
			"Icon=" + filepath.Join(support, "walrus.svg"),
		} {
			if !strings.Contains(content, want) {
				t.Errorf("в %s нет %q:\n%s", path, want, content)
			}
		}
	}
	support := filepath.Join(home, ".walrus", "desktop")
	runScript := filepath.Join(support, "run.command")
	for _, f := range []string{"run.command", "walrus.svg", "walrus.png", "walrus-1024.png"} {
		if _, err := os.Stat(filepath.Join(support, f)); err != nil {
			t.Errorf("нет служебного файла %s: %v", f, err)
		}
	}
	scriptData, _ := os.ReadFile(runScript)
	script := string(scriptData)
	for _, want := range []string{
		"BIN='" + filepath.Join(home, "my walrus", "walrus") + "'",
		`"$BIN" start`,
		"xdg-open 'http://127.0.0.1:8080'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("в run.command нет %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "exec \"${SHELL") {
		t.Errorf("run.command не должен запускать вложенный shell:\n%s", script)
	}
	if len(runner.calls) == 0 || !strings.Contains(runner.calls[len(runner.calls)-1], "gio set") {
		t.Fatalf("ожидался best-effort gio trusted: %v", runner.calls)
	}

	// Удаляем только свой ярлык.
	other := filepath.Join(desktopDir, "other.desktop")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatalf("write other: %v", err)
	}
	removed, err := m.Remove()
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed != shortcut {
		t.Fatalf("Remove вернул %q, ожидался %q", removed, shortcut)
	}
	for _, path := range []string{appPath, shortcut} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s не удалён: %v", path, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("чужой файл на рабочем столе удалён: %v", err)
	}
	if _, err := os.Stat(support); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("служебный каталог не удалён: %v", err)
	}
}

func TestInstallDarwinAndRemove(t *testing.T) {
	runner := &fakeRunner{}
	m, home, desktopDir := newTestManager(t, "darwin", runner)
	installed, err := m.Install()
	if err != nil {
		t.Fatalf("Install darwin: %v", err)
	}
	appDir := filepath.Join(home, "Applications", "Walrus.app")
	shortcut := filepath.Join(desktopDir, "Walrus.app")
	if installed.AppPath != appDir || installed.ShortcutPath != shortcut {
		t.Fatalf("installed = %+v, ожидались %q и %q", installed, appDir, shortcut)
	}
	linkInfo, err := os.Lstat(shortcut)
	if err != nil {
		t.Fatalf("lstat shortcut: %v", err)
	}
	if linkInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("ярлык на рабочем столе должен быть symlink: %v", linkInfo.Mode())
	}
	if target, err := os.Readlink(shortcut); err != nil || target != appDir {
		t.Fatalf("readlink = %q, %v; ожидался %q", target, err, appDir)
	}
	support := filepath.Join(home, ".walrus", "desktop")
	runScript := filepath.Join(support, "run.command")

	plistData, err := os.ReadFile(filepath.Join(appDir, "Contents", "Info.plist"))
	if err != nil {
		t.Fatalf("Info.plist: %v", err)
	}
	for _, want := range []string{"<string>Walrus</string>", "<string>walrus.icns</string>", "CFBundleExecutable"} {
		if !strings.Contains(string(plistData), want) {
			t.Errorf("в Info.plist нет %q", want)
		}
	}
	launcherPath := filepath.Join(appDir, "Contents", "MacOS", "Walrus")
	launcher, err := os.ReadFile(launcherPath)
	if err != nil {
		t.Fatalf("launcher: %v", err)
	}
	if !strings.Contains(string(launcher), "open -a Terminal '"+runScript+"'") {
		t.Fatalf("launcher = %s", launcher)
	}
	if info, _ := os.Stat(launcherPath); info.Mode().Perm()&0o111 == 0 {
		t.Fatal("launcher должен быть исполняемым")
	}
	icns, err := os.ReadFile(filepath.Join(appDir, "Contents", "Resources", "walrus.icns"))
	if err != nil || string(icns) != "icns" {
		t.Fatalf("resources/walrus.icns = %q, %v", icns, err)
	}
	scriptData, _ := os.ReadFile(runScript)
	script := string(scriptData)
	for _, want := range []string{
		"open 'http://127.0.0.1:8080'",
		`"$BIN" start`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("в run.command нет %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "exec \"${SHELL") {
		t.Errorf("run.command не должен запускать вложенный shell:\n%s", script)
	}
	sipsCount := 0
	for _, c := range runner.calls {
		if strings.HasPrefix(c, "sips ") {
			sipsCount++
		}
	}
	if sipsCount != 10 {
		t.Fatalf("sips вызван %d раз, ожидалось 10: %v", sipsCount, runner.calls)
	}
	if len(runner.calls) == 0 || !strings.HasPrefix(runner.calls[len(runner.calls)-1], "iconutil -c icns") {
		t.Fatalf("iconutil не вызван: %v", runner.calls)
	}

	if _, err := m.Remove(); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	for _, path := range []string{appDir, shortcut} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s не удалён: %v", path, err)
		}
	}
	if _, err := os.Stat(support); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("support не удалён: %v", err)
	}
}

func TestDesktopErrors(t *testing.T) {
	t.Run("неподдерживаемая ОС", func(t *testing.T) {
		m, _, _ := newTestManager(t, "windows", nil)
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "только для macOS и Linux") {
			t.Fatalf("Install windows = %v", err)
		}
		if _, err := m.Remove(); err == nil || !strings.Contains(err.Error(), "только для macOS и Linux") {
			t.Fatalf("Remove windows = %v", err)
		}
	})

	t.Run("ошибка sips", func(t *testing.T) {
		m, _, _ := newTestManager(t, "darwin", &fakeRunner{err: errors.New("sips failed")})
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "иконки macOS") {
			t.Fatalf("Install при ошибке sips = %v", err)
		}
	})

	t.Run("iconutil не создал icns", func(t *testing.T) {
		m, _, _ := newTestManager(t, "darwin", &fakeRunner{noOut: true})
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), ".icns") {
			t.Fatalf("Install без icns = %v", err)
		}
	})

	t.Run("ошибка Executable", func(t *testing.T) {
		m, _, _ := newTestManager(t, "linux", nil)
		m.Executable = func() (string, error) { return "", errors.New("no exe") }
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "путь к walrus") {
			t.Fatalf("Install без Executable = %v", err)
		}
	})

	t.Run("ошибка HomeDir", func(t *testing.T) {
		m, _, _ := newTestManager(t, "linux", nil)
		m.HomeDir = func() (string, error) { return "", errors.New("no home") }
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "домашний каталог") {
			t.Fatalf("Install без HomeDir = %v", err)
		}
	})

	t.Run("рабочий стол — файл", func(t *testing.T) {
		m, _, _ := newTestManager(t, "linux", nil)
		file := filepath.Join(t.TempDir(), "desktop-file")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		m.DesktopDir = file
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "рабочего стола") {
			t.Fatalf("Install с файлом вместо Desktop = %v", err)
		}
	})
}

func TestRealMacICNS(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("реальная сборка .icns проверяется только на macOS")
	}
	m, _, _ := newTestManager(t, "darwin", nil)
	installed, err := m.Install()
	if err != nil {
		t.Fatalf("Install на macOS: %v", err)
	}
	info, err := os.Stat(filepath.Join(installed.AppPath, "Contents", "Resources", "walrus.icns"))
	if err != nil {
		t.Fatalf("stat icns: %v", err)
	}
	if info.Size() < 100 {
		t.Fatalf("подозрительно маленький .icns: %d байт", info.Size())
	}
	if _, err := m.Remove(); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func TestQuotes(t *testing.T) {
	if got := shellQuote("a'b"); got != `'a'\''b'` {
		t.Fatalf("shellQuote = %q", got)
	}
	if got := desktopExecQuote(`a "b"\c`); got != `"a \"b\"\\c"` {
		t.Fatalf("desktopExecQuote = %q", got)
	}
}
