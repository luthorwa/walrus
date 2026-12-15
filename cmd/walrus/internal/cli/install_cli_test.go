package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luthorwa/walrus/internal/selfinstall"
	"github.com/luthorwa/walrus/internal/version"
)

func testInstaller(t *testing.T) (*selfinstall.Manager, string, string) {
	t.Helper()
	home := t.TempDir()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "walrus-download")
	if err := os.WriteFile(src, []byte("binary"), 0o755); err != nil {
		t.Fatalf("write source: %v", err)
	}
	m := &selfinstall.Manager{
		HomeDir:    func() (string, error) { return home, nil },
		Executable: func() (string, error) { return src, nil },
		Shell:      "/bin/zsh",
		PathEnv:    "/usr/bin:/bin",
	}
	return m, home, src
}

func TestInstallCommand(t *testing.T) {
	m, home, _ := testInstaller(t)
	var out bytes.Buffer
	opts := &rootOptions{out: &out, errOut: &out, installer: m}
	cmd := newInstallCommand(opts)
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("install: %v", err)
	}
	target := filepath.Join(home, ".local", "bin", "walrus")
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("бинарник не установлен: %v", err)
	}
	rc := filepath.Join(home, ".zshrc")
	if _, err := os.Stat(rc); err != nil {
		t.Fatalf("rc не обновлён: %v", err)
	}
	if !strings.Contains(out.String(), "Walrus установлен: "+target) ||
		!strings.Contains(out.String(), "PATH добавлен") ||
		!strings.Contains(out.String(), "source "+rc) {
		t.Fatalf("вывод install:\n%s", out.String())
	}
}

func TestInstallCommandAlreadyInPath(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	src := filepath.Join(t.TempDir(), "walrus-download")
	if err := os.WriteFile(src, []byte("binary"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	m := &selfinstall.Manager{
		HomeDir:    func() (string, error) { return home, nil },
		Executable: func() (string, error) { return src, nil },
		Shell:      "/bin/bash",
		PathEnv:    "/usr/bin:" + binDir,
	}
	var out bytes.Buffer
	cmd := newInstallCommand(&rootOptions{installer: m})
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(out.String(), "уже находится в PATH") {
		t.Fatalf("вывод install:\n%s", out.String())
	}
}

func TestAutoInstallOnlyForReleaseBuild(t *testing.T) {
	oldVersion := version.Version
	t.Cleanup(func() { version.Version = oldVersion })

	m, home, _ := testInstaller(t)
	opts := &rootOptions{installer: m}
	var out bytes.Buffer
	version.Version = "dev"
	autoInstallInPath(&out, opts)
	if out.Len() != 0 {
		t.Fatalf("dev-сборка не должна auto-install: %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "walrus")); !os.IsNotExist(err) {
		t.Fatalf("dev-сборка не должна копировать бинарник: %v", err)
	}

	version.Version = "v1.2.3"
	autoInstallInPath(&out, opts)
	if !strings.Contains(out.String(), "PATH добавлен") {
		t.Fatalf("release-сборка должна auto-install:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "walrus")); err != nil {
		t.Fatalf("бинарник не установлен: %v", err)
	}
}

func TestReadonlyBlocksInstall(t *testing.T) {
	t.Setenv(readonlyEnv, "1")
	cmd := newInstallCommand(&rootOptions{out: &bytes.Buffer{}})
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "диагностической вкладке") {
		t.Fatalf("install в readonly = %v", err)
	}
}
