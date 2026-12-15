package stand

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	walrus "github.com/luthorwa/walrus"
)

// embeddedScenariosSub - корень встроенного каталога сценариев.
const embeddedScenariosSub = "scenarios"

// embeddedScenariosHash считает хеш только встроенных сценариев, а не всех
// ассетов: правки Go-кода не должны пересоздавать копию сценариев.
func embeddedScenariosHash() (string, error) {
	sub, err := fs.Sub(walrus.Assets, embeddedScenariosSub)
	if err != nil {
		return "", fmt.Errorf("встроенные сценарии: %w", err)
	}
	h := sha256.New()
	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := sub.Open(path)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(h, path+"\x00"); err != nil {
			_ = f.Close()
			return err
		}
		if _, err := io.Copy(h, f); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		_, err = io.WriteString(h, "\x00")
		return err
	})
	if err != nil {
		return "", fmt.Errorf("хеш встроенных сценариев: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// EmbeddedScenariosDir разворачивает встроенные сценарии в
// ~/.walrus/scenarios/<hash> и возвращает путь к каталогу. Каталог привязан
// к хешу содержимого, поэтому после обновления бинарника пользователь
// автоматически получает сценарии той же версии, что и CLI.
func EmbeddedScenariosDir() (string, error) {
	return embeddedScenariosDir(os.UserHomeDir)
}

func embeddedScenariosDir(homeDir func() (string, error)) (string, error) {
	hash, err := embeddedScenariosHash()
	if err != nil {
		return "", err
	}
	home, err := homeDir()
	if err != nil {
		return "", fmt.Errorf("не удалось определить домашний каталог: %w", err)
	}
	parent := filepath.Join(home, ".walrus", "scenarios")
	dir := filepath.Join(parent, hash[:16])
	ready := filepath.Join(dir, ".ready")
	if _, err := os.Stat(ready); err == nil {
		return dir, nil
	}

	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("создание каталога сценариев %q: %w", parent, err)
	}
	tmp, err := os.MkdirTemp(parent, ".extract-*")
	if err != nil {
		return "", fmt.Errorf("временный каталог сценариев: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	sub, err := fs.Sub(walrus.Assets, embeddedScenariosSub)
	if err != nil {
		return "", fmt.Errorf("встроенные сценарии: %w", err)
	}
	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		target := filepath.Join(tmp, filepath.FromSlash(path))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		src, err := sub.Open(path)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, src); err != nil {
			_ = dst.Close()
			return err
		}
		return dst.Close()
	})
	if err != nil {
		return "", fmt.Errorf("разворачивание встроенных сценариев: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".ready"), []byte(hash), 0o600); err != nil {
		return "", fmt.Errorf("маркер сценариев: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		// Другой процесс мог успеть развернуть тот же каталог параллельно.
		if _, statErr := os.Stat(ready); statErr == nil {
			return dir, nil
		}
		return "", fmt.Errorf("перемещение каталога сценариев %q: %w", dir, err)
	}
	return dir, nil
}
