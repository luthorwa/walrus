package selfinstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestManager(t *testing.T, shell, pathEnv string) (*Manager, string, string) {
	t.Helper()
	home := t.TempDir()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "walrus-download")
	if err := os.WriteFile(src, []byte("#!/bin/sh\necho walrus\n"), 0o755); err != nil {
		t.Fatalf("write source: %v", err)
	}
	return &Manager{
		HomeDir:    func() (string, error) { return home, nil },
		Executable: func() (string, error) { return src, nil },
		Shell:      shell,
		PathEnv:    pathEnv,
	}, home, src
}

func TestInstallCopiesAndConfiguresZsh(t *testing.T) {
	m, home, _ := newTestManager(t, "/bin/zsh", "/usr/bin:/bin")
	res, err := m.Install()
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	target := filepath.Join(home, ".local", "bin", "walrus")
	rc := filepath.Join(home, ".zshrc")
	if res.BinaryPath != target || !res.BinaryCopied || res.RCPath != rc || !res.PathUpdated {
		t.Fatalf("result = %+v", res)
	}
	data, err := os.ReadFile(target)
	if err != nil || !strings.Contains(string(data), "echo walrus") {
		t.Fatalf("target = %q, %v", data, err)
	}
	if info, _ := os.Stat(target); info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("target не исполняемый: %o", info.Mode().Perm())
	}
	rcData, err := os.ReadFile(rc)
	if err != nil {
		t.Fatalf("read rc: %v", err)
	}
	content := string(rcData)
	for _, want := range []string{
		beginMarker,
		endMarker,
		`export PATH="` + filepath.Join(home, ".local", "bin") + `":"$PATH"`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("в .zshrc нет %q:\n%s", want, content)
		}
	}

	// Повторный install не дублирует блок.
	if _, err := m.Install(); err != nil {
		t.Fatalf("повторный Install: %v", err)
	}
	rcData2, _ := os.ReadFile(rc)
	if strings.Count(string(rcData2), beginMarker) != 1 {
		t.Fatalf("блок PATH продублирован:\n%s", rcData2)
	}
}

func TestInstallOtherShellsAndAlreadyInPath(t *testing.T) {
	cases := []struct {
		shell    string
		rcRel    string
		wantLine string
	}{
		{"/bin/bash", ".bashrc", `export PATH="`},
		{"/usr/bin/fish", ".config/fish/config.fish", "fish_add_path "},
		{"/bin/sh", ".profile", `export PATH="`},
		{"/bin/ksh", ".profile", `export PATH="`},
	}
	for _, tc := range cases {
		t.Run(tc.shell, func(t *testing.T) {
			m, home, _ := newTestManager(t, tc.shell, "/usr/bin")
			res, err := m.Install()
			if err != nil {
				t.Fatalf("Install: %v", err)
			}
			if res.RCPath != filepath.Join(home, tc.rcRel) || !res.PathUpdated {
				t.Fatalf("result = %+v, ожидался rc %q", res, filepath.Join(home, tc.rcRel))
			}
			data, _ := os.ReadFile(res.RCPath)
			if !strings.Contains(string(data), tc.wantLine) {
				t.Fatalf("в %s нет %q:\n%s", res.RCPath, tc.wantLine, data)
			}
		})
	}

	t.Run("каталог уже в PATH", func(t *testing.T) {
		home := t.TempDir()
		binDir := filepath.Join(home, ".local", "bin")
		m, _, src := newTestManager(t, "/bin/zsh", "/usr/bin:"+binDir)
		m.HomeDir = func() (string, error) { return home, nil }
		res, err := m.Install()
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		if !res.AlreadyInPath || res.PathUpdated || res.RCPath != "" {
			t.Fatalf("result = %+v", res)
		}
		if _, err := os.Stat(filepath.Join(home, ".zshrc")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf(".zshrc не должен создаваться: %v", err)
		}
		if _, err := os.Stat(filepath.Join(binDir, "walrus")); err != nil {
			t.Fatalf("бинарник не скопирован: %v", err)
		}
		_ = src
	})
}

func TestInstallSourceEqualsTarget(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(binDir, "walrus")
	if err := os.WriteFile(target, []byte("bin"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	m := &Manager{
		HomeDir:    func() (string, error) { return home, nil },
		Executable: func() (string, error) { return target, nil },
		Shell:      "/bin/zsh",
		PathEnv:    "/usr/bin",
	}
	res, err := m.Install()
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if res.BinaryCopied || !res.PathUpdated {
		t.Fatalf("result = %+v", res)
	}
}

func TestInstallErrors(t *testing.T) {
	t.Run("HomeDir", func(t *testing.T) {
		m, _, _ := newTestManager(t, "/bin/zsh", "/usr/bin")
		m.HomeDir = func() (string, error) { return "", errors.New("no home") }
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "домашний каталог") {
			t.Fatalf("Install = %v", err)
		}
	})

	t.Run("Executable", func(t *testing.T) {
		m, _, _ := newTestManager(t, "/bin/zsh", "/usr/bin")
		m.Executable = func() (string, error) { return "", errors.New("no exe") }
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "путь к walrus") {
			t.Fatalf("Install = %v", err)
		}
	})

	t.Run("исходник не существует", func(t *testing.T) {
		m, _, _ := newTestManager(t, "/bin/zsh", "/usr/bin")
		m.Executable = func() (string, error) { return filepath.Join(t.TempDir(), "missing"), nil }
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), "исходный бинарник") {
			t.Fatalf("Install = %v", err)
		}
	})

	t.Run("rc является каталогом", func(t *testing.T) {
		m, home, _ := newTestManager(t, "/bin/zsh", "/usr/bin")
		if err := os.Mkdir(filepath.Join(home, ".zshrc"), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if _, err := m.Install(); err == nil || !strings.Contains(err.Error(), ".zshrc") {
			t.Fatalf("Install = %v", err)
		}
	})
}

func TestDoubleQuoteShell(t *testing.T) {
	got := doubleQuoteShell("a\"b$c\\`d")
	for _, want := range []string{`"a`, `\"`, `\$`, `\\`, "\\`", "d\""} {
		if !strings.Contains(got, want) {
			t.Fatalf("doubleQuoteShell = %q, нет %q", got, want)
		}
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("в строке не должно быть переноса: %q", got)
	}
}
