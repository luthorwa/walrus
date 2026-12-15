// Package selfinstall устанавливает бинарник walrus в ~/.local/bin и
// автоматически добавляет этот каталог в PATH в конфиге shell.
package selfinstall

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	beginMarker = "# >>> walrus >>>"
	endMarker   = "# <<< walrus <<<"
)

type Manager struct {
	HomeDir    func() (string, error)
	Executable func() (string, error)
	Shell      string
	PathEnv    string
}

type Result struct {
	BinaryPath    string
	RCPath        string
	BinaryCopied  bool
	PathUpdated   bool
	AlreadyInPath bool
}

func New() *Manager {
	return &Manager{
		HomeDir:    os.UserHomeDir,
		Executable: os.Executable,
		Shell:      os.Getenv("SHELL"),
		PathEnv:    os.Getenv("PATH"),
	}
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

func (m *Manager) shell() string {
	if m.Shell != "" {
		return m.Shell
	}
	return os.Getenv("SHELL")
}

func (m *Manager) pathEnv() string {
	if m.PathEnv != "" {
		return m.PathEnv
	}
	return os.Getenv("PATH")
}

func pathContains(pathEnv, dir string) bool {
	cleanDir := filepath.Clean(dir)
	for _, p := range filepath.SplitList(pathEnv) {
		if p == "" {
			continue
		}
		if filepath.Clean(p) == cleanDir {
			return true
		}
	}
	return false
}

func rcPathFor(home, shellPath string) (path string, fish bool) {
	switch strings.ToLower(filepath.Base(strings.TrimSpace(shellPath))) {
	case "zsh":
		return filepath.Join(home, ".zshrc"), false
	case "bash":
		return filepath.Join(home, ".bashrc"), false
	case "fish":
		return filepath.Join(home, ".config", "fish", "config.fish"), true
	default:
		return filepath.Join(home, ".profile"), false
	}
}

func doubleQuoteShell(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		`$`, `\$`,
		"`", "\\`",
	)
	return `"` + r.Replace(s) + `"`
}

func shellBlock(binDir string, fish bool) string {
	var line string
	if fish {
		line = "fish_add_path " + doubleQuoteShell(binDir)
	} else {
		line = "export PATH=" + doubleQuoteShell(binDir) + `:"$PATH"`
	}
	return beginMarker + "\n" + line + "\n" + endMarker + "\n"
}

func copyBinary(source, target string) (bool, error) {
	sourceAbs, err := filepath.Abs(source)
	if err != nil {
		return false, err
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false, err
	}
	if sourceAbs == targetAbs {
		return false, nil
	}
	info, err := os.Stat(sourceAbs)
	if err != nil {
		return false, fmt.Errorf("исходный бинарник %q: %w", sourceAbs, err)
	}
	data, err := os.ReadFile(sourceAbs)
	if err != nil {
		return false, fmt.Errorf("чтение %q: %w", sourceAbs, err)
	}
	if err := os.MkdirAll(filepath.Dir(targetAbs), 0o755); err != nil {
		return false, fmt.Errorf("создание каталога %q: %w", filepath.Dir(targetAbs), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(targetAbs), ".walrus-install-*")
	if err != nil {
		return false, fmt.Errorf("временный файл рядом с %q: %w", targetAbs, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	mode := info.Mode().Perm()
	if mode&0o111 == 0 {
		mode |= 0o111
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return false, err
	}
	if err := os.Rename(tmpName, targetAbs); err != nil {
		return false, fmt.Errorf("установка в %q: %w", targetAbs, err)
	}
	cleanup = false
	return true, nil
}

// Install копирует бинарник в ~/.local/bin/walrus и при необходимости
// добавляет каталог в PATH в конфиге shell.
func (m *Manager) Install() (Result, error) {
	home, err := m.homeDir()
	if err != nil {
		return Result{}, fmt.Errorf("не удалось определить домашний каталог: %w", err)
	}
	exe, err := m.executable()
	if err != nil {
		return Result{}, fmt.Errorf("не удалось определить путь к walrus: %w", err)
	}
	binDir := filepath.Join(home, ".local", "bin")
	target := filepath.Join(binDir, "walrus")
	res := Result{BinaryPath: target}

	copied, err := copyBinary(exe, target)
	if err != nil {
		return res, err
	}
	res.BinaryCopied = copied

	if pathContains(m.pathEnv(), binDir) {
		res.AlreadyInPath = true
		return res, nil
	}
	rc, fish := rcPathFor(home, m.shell())
	res.RCPath = rc
	data, err := os.ReadFile(rc)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("чтение %q: %w", rc, err)
	}
	content := string(data)
	if strings.Contains(content, beginMarker) && strings.Contains(content, endMarker) {
		return res, nil
	}
	if err := os.MkdirAll(filepath.Dir(rc), 0o755); err != nil {
		return res, fmt.Errorf("создание каталога %q: %w", filepath.Dir(rc), err)
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += shellBlock(binDir, fish)
	if err := os.WriteFile(rc, []byte(content), 0o644); err != nil {
		return res, fmt.Errorf("запись %q: %w", rc, err)
	}
	res.PathUpdated = true
	return res, nil
}
