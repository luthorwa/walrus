// Package desktop создаёт ярлык Walrus на рабочем столе: запускает
// `walrus start` в терминале и открывает веб-интерфейс в браузере.
package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	walrus "github.com/luthorwa/walrus"
)

const webURL = "http://127.0.0.1:8080"

type CommandRunner interface {
	Run(name string, args ...string) error
}

type osRunner struct{}

func (osRunner) Run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Manager создаёт и удаляет ярлык. Поля можно подменять в тестах.
type Manager struct {
	GOOS            string
	HomeDir         func() (string, error)
	Executable      func() (string, error)
	DesktopDir      string
	ApplicationsDir string
	Runner          CommandRunner
}

// Installed — пути установленного приложения/пункта меню и ярлыка на Desktop.
type Installed struct {
	AppPath      string
	ShortcutPath string
}

func New() *Manager {
	return &Manager{
		GOOS:       runtime.GOOS,
		HomeDir:    os.UserHomeDir,
		Executable: os.Executable,
	}
}

func (m *Manager) goos() string {
	if m.GOOS != "" {
		return m.GOOS
	}
	return runtime.GOOS
}

func (m *Manager) homeDir() (string, error) {
	if m.HomeDir != nil {
		return m.HomeDir()
	}
	return os.UserHomeDir()
}

func (m *Manager) executable() (string, error) {
	fn := m.Executable
	if fn == nil {
		fn = os.Executable
	}
	p, err := fn()
	if err != nil {
		return "", err
	}
	if p == "" {
		return "", errors.New("пустой путь к walrus")
	}
	return filepath.Abs(p)
}

func (m *Manager) runner() CommandRunner {
	if m.Runner != nil {
		return m.Runner
	}
	return osRunner{}
}

func defaultDesktopDir(home string) string {
	if runtime.GOOS == "linux" {
		if out, err := exec.Command("xdg-user-dir", "DESKTOP").Output(); err == nil {
			if dir := strings.TrimSpace(string(out)); dir != "" && dir != home {
				return dir
			}
		}
	}
	return filepath.Join(home, "Desktop")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func desktopExecQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func (m *Manager) paths() (home, desktopDir, appsDir, supportDir, binPath string, err error) {
	home, err = m.homeDir()
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("не удалось определить домашний каталог: %w", err)
	}
	binPath, err = m.executable()
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("не удалось определить путь к walrus: %w", err)
	}
	supportDir = filepath.Join(home, ".walrus", "desktop")
	if strings.TrimSpace(m.DesktopDir) != "" {
		desktopDir, err = filepath.Abs(m.DesktopDir)
		if err != nil {
			return "", "", "", "", "", err
		}
	} else {
		desktopDir = defaultDesktopDir(home)
	}
	if strings.TrimSpace(m.ApplicationsDir) != "" {
		appsDir, err = filepath.Abs(m.ApplicationsDir)
		if err != nil {
			return "", "", "", "", "", err
		}
	} else if m.goos() == "darwin" {
		// Сначала ставим в системные «Программы» (/Applications), чтобы
		// приложение было видно в Finder/Launchpad; без прав — в ~/Applications.
		appsDir = "/Applications"
		if !writableDir(appsDir) {
			appsDir = filepath.Join(home, "Applications")
		}
	} else {
		appsDir = filepath.Join(home, ".local", "share", "applications")
	}
	return home, desktopDir, appsDir, supportDir, binPath, nil
}

func writableDir(dir string) bool {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".walrus-write-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (m *Manager) writeIcons(supportDir string) (pngPath, png1024Path, svgPath string, err error) {
	pngData, err := walrus.Assets.ReadFile("assets/logo/walrus-app-icon-512.png")
	if err != nil {
		return "", "", "", fmt.Errorf("иконка PNG: %w", err)
	}
	png1024Data, err := walrus.Assets.ReadFile("assets/logo/walrus-app-icon-1024.png")
	if err != nil {
		return "", "", "", fmt.Errorf("иконка PNG 1024: %w", err)
	}
	svgData, err := walrus.Assets.ReadFile("assets/logo/walrus-app-icon.svg")
	if err != nil {
		return "", "", "", fmt.Errorf("иконка SVG: %w", err)
	}
	pngPath = filepath.Join(supportDir, "walrus.png")
	png1024Path = filepath.Join(supportDir, "walrus-1024.png")
	svgPath = filepath.Join(supportDir, "walrus.svg")
	if err := os.WriteFile(pngPath, pngData, 0o644); err != nil {
		return "", "", "", err
	}
	if err := os.WriteFile(png1024Path, png1024Data, 0o644); err != nil {
		return "", "", "", err
	}
	if err := os.WriteFile(svgPath, svgData, 0o644); err != nil {
		return "", "", "", err
	}
	return pngPath, png1024Path, svgPath, nil
}

func runScript(binPath, goos string) string {
	var openBlock string
	if goos == "darwin" {
		openBlock = fmt.Sprintf("  open %s >/dev/null 2>&1 &\n", shellQuote(webURL))
	} else {
		openBlock = fmt.Sprintf(`  if command -v xdg-open >/dev/null 2>&1; then
    xdg-open %s >/dev/null 2>&1 &
  elif command -v sensible-browser >/dev/null 2>&1; then
    sensible-browser %s >/dev/null 2>&1 &
  elif command -v x-www-browser >/dev/null 2>&1; then
    x-www-browser %s >/dev/null 2>&1 &
  fi
`, shellQuote(webURL), shellQuote(webURL), shellQuote(webURL))
	}
	return fmt.Sprintf(`#!/bin/bash
# Ярлык Walrus: запускает стенд и открывает веб-интерфейс. Скрипт не
# запускает вложенный shell: после его завершения Terminal возвращает
# обычный родительский shell, поэтому закрытие окна не вызывает предупреждения.
cd "$HOME" 2>/dev/null || true
BIN=%s
"$BIN" start
code=$?
if [ "$code" -eq 0 ]; then
%sfi
if [ "$code" -ne 0 ]; then
  printf '\nНе удалось запустить стенд. Проверьте сообщение выше.\n'
fi
`, shellQuote(binPath), openBlock)
}

func (m *Manager) writeRunScript(supportDir, binPath, goos string) (string, error) {
	scriptPath := filepath.Join(supportDir, "run.command")
	content := runScript(binPath, goos)
	if err := os.WriteFile(scriptPath, []byte(content), 0o755); err != nil {
		return "", fmt.Errorf("запись скрипта запуска: %w", err)
	}
	return scriptPath, nil
}

func (m *Manager) buildMacICNS(supportDir, png1024Path string) (string, error) {
	tmp, err := os.MkdirTemp(supportDir, "iconset-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	iconset := filepath.Join(tmp, "walrus.iconset")
	if err := os.MkdirAll(iconset, 0o755); err != nil {
		return "", err
	}
	sizes := []struct {
		name string
		size int
	}{
		{"icon_16x16.png", 16},
		{"icon_16x16@2x.png", 32},
		{"icon_32x32.png", 32},
		{"icon_32x32@2x.png", 64},
		{"icon_128x128.png", 128},
		{"icon_128x128@2x.png", 256},
		{"icon_256x256.png", 256},
		{"icon_256x256@2x.png", 512},
		{"icon_512x512.png", 512},
		{"icon_512x512@2x.png", 1024},
	}
	runner := m.runner()
	for _, it := range sizes {
		outPath := filepath.Join(iconset, it.name)
		sz := strconv.Itoa(it.size)
		if err := runner.Run("sips", "-z", sz, sz, png1024Path, "--out", outPath); err != nil {
			return "", fmt.Errorf("подготовка иконки macOS: %w", err)
		}
	}
	outICNS := filepath.Join(supportDir, "walrus.icns")
	if err := runner.Run("iconutil", "-c", "icns", iconset, "-o", outICNS); err != nil {
		return "", fmt.Errorf("сборка .icns: %w", err)
	}
	if _, err := os.Stat(outICNS); err != nil {
		return "", fmt.Errorf("иконка .icns не создана: %w", err)
	}
	return outICNS, nil
}

func (m *Manager) installDarwin(home, desktopDir, appsDir, supportDir, runScriptPath, png1024Path string) (Installed, error) {
	icnsPath, err := m.buildMacICNS(supportDir, png1024Path)
	if err != nil {
		return Installed{}, err
	}
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		return Installed{}, fmt.Errorf("создание каталога программ %q: %w", appsDir, err)
	}
	appDir := filepath.Join(appsDir, "Walrus.app")
	// Убираем старую пользовательскую копию, если раньше ставили в ~/Applications.
	legacyUserApp := filepath.Join(home, "Applications", "Walrus.app")
	if legacyUserApp != appDir {
		_ = os.RemoveAll(legacyUserApp)
	}
	if err := os.RemoveAll(appDir); err != nil {
		return Installed{}, err
	}
	macOSDir := filepath.Join(appDir, "Contents", "MacOS")
	resourcesDir := filepath.Join(appDir, "Contents", "Resources")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		return Installed{}, err
	}
	if err := os.MkdirAll(resourcesDir, 0o755); err != nil {
		return Installed{}, err
	}

	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>Walrus</string>
  <key>CFBundleDisplayName</key><string>Walrus</string>
  <key>CFBundleIdentifier</key><string>local.walrus.launcher</string>
  <key>CFBundleVersion</key><string>1.0</string>
  <key>CFBundleShortVersionString</key><string>1.0</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleExecutable</key><string>Walrus</string>
  <key>CFBundleIconFile</key><string>walrus.icns</string>
  <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
`
	if err := os.WriteFile(filepath.Join(appDir, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		return Installed{}, err
	}
	launcher := fmt.Sprintf("#!/bin/sh\n# Открывает Terminal со скриптом запуска Walrus.\nexec open -a Terminal %s\n",
		shellQuote(runScriptPath))
	if err := os.WriteFile(filepath.Join(macOSDir, "Walrus"), []byte(launcher), 0o755); err != nil {
		return Installed{}, err
	}
	icnsData, err := os.ReadFile(icnsPath)
	if err != nil {
		return Installed{}, err
	}
	if err := os.WriteFile(filepath.Join(resourcesDir, "walrus.icns"), icnsData, 0o644); err != nil {
		return Installed{}, err
	}

	// Ярлык на рабочем столе — ссылка на приложение из ~/Applications.
	desktopLink := filepath.Join(desktopDir, "Walrus.app")
	if err := os.RemoveAll(desktopLink); err != nil {
		return Installed{}, err
	}
	if err := os.Symlink(appDir, desktopLink); err != nil {
		// Если symlink почему-то недоступен, кладём копию ярлыка-приложения.
		return Installed{}, fmt.Errorf("ярлык на рабочем столе: %w", err)
	}
	return Installed{AppPath: appDir, ShortcutPath: desktopLink}, nil
}

func (m *Manager) writeLinuxDesktopFile(path, runScriptPath, svgPath string, markTrusted bool) error {
	content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Version=1.0
Name=Walrus
Comment=Тренажёр сценариев отказа PostgreSQL/Patroni
Exec=%s
Icon=%s
Terminal=true
Categories=Development;Education;
StartupNotify=false
`, desktopExecQuote(runScriptPath), svgPath)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		return fmt.Errorf("запись ярлыка %s: %w", path, err)
	}
	if markTrusted {
		// GNOME требует отметку trusted для ярлыков, созданных вне приложения;
		// если gio нет — не страшно, пользователь снимет отметку в UI.
		_ = m.runner().Run("gio", "set", path, "metadata::trusted", "true")
	}
	return nil
}

func (m *Manager) installLinux(desktopDir, appsDir, runScriptPath, svgPath string) (Installed, error) {
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		return Installed{}, fmt.Errorf("создание каталога приложений %q: %w", appsDir, err)
	}
	appFile := filepath.Join(appsDir, "walrus.desktop")
	if err := m.writeLinuxDesktopFile(appFile, runScriptPath, svgPath, false); err != nil {
		return Installed{}, err
	}
	desktopFile := filepath.Join(desktopDir, "walrus.desktop")
	if err := m.writeLinuxDesktopFile(desktopFile, runScriptPath, svgPath, true); err != nil {
		return Installed{}, err
	}
	return Installed{AppPath: appFile, ShortcutPath: desktopFile}, nil
}

// Install создаёт приложение/пункт меню и ярлык на рабочем столе.
func (m *Manager) Install() (Installed, error) {
	goos := m.goos()
	if goos != "darwin" && goos != "linux" {
		return Installed{}, fmt.Errorf("ярлык на рабочем столе поддерживается только для macOS и Linux (текущая ОС: %s)", goos)
	}
	home, desktopDir, appsDir, supportDir, binPath, err := m.paths()
	if err != nil {
		return Installed{}, err
	}
	if err := os.MkdirAll(desktopDir, 0o755); err != nil {
		return Installed{}, fmt.Errorf("создание каталога рабочего стола %q: %w", desktopDir, err)
	}
	if err := os.MkdirAll(supportDir, 0o755); err != nil {
		return Installed{}, fmt.Errorf("создание каталога %q: %w", supportDir, err)
	}
	_, png1024Path, svgPath, err := m.writeIcons(supportDir)
	if err != nil {
		return Installed{}, err
	}
	runScriptPath, err := m.writeRunScript(supportDir, binPath, goos)
	if err != nil {
		return Installed{}, err
	}
	if goos == "darwin" {
		return m.installDarwin(home, desktopDir, appsDir, supportDir, runScriptPath, png1024Path)
	}
	return m.installLinux(desktopDir, appsDir, runScriptPath, svgPath)
}

// Remove удаляет приложение/пункт меню, ярлык с рабочего стола и служебные файлы.
func (m *Manager) Remove() (string, error) {
	goos := m.goos()
	if goos != "darwin" && goos != "linux" {
		return "", fmt.Errorf("ярлык на рабочем столе поддерживается только для macOS и Linux (текущая ОС: %s)", goos)
	}
	home, desktopDir, appsDir, supportDir, _, err := m.paths()
	if err != nil {
		return "", err
	}
	var shortcut string
	if goos == "darwin" {
		appDir := filepath.Join(appsDir, "Walrus.app")
		shortcut = filepath.Join(desktopDir, "Walrus.app")
		if err := os.RemoveAll(appDir); err != nil {
			return "", err
		}
		_ = os.RemoveAll(filepath.Join(home, "Applications", "Walrus.app"))
		if err := os.RemoveAll(shortcut); err != nil {
			return "", err
		}
	} else {
		appFile := filepath.Join(appsDir, "walrus.desktop")
		shortcut = filepath.Join(desktopDir, "walrus.desktop")
		for _, p := range []string{appFile, shortcut} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
	}
	_ = os.RemoveAll(supportDir)
	return shortcut, nil
}
