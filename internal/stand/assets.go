package stand

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	walrus "github.com/luthorwa/walrus"
)

// embeddedHash считает хеш встроенных ассетов. Каталог разворачивания
// привязан к хешу, поэтому после обновления бинарника стенд получает свежие
// compose-файлы и сценарии без ручной чистки.
func embeddedHash() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(walrus.Assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := walrus.Assets.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := io.WriteString(h, path+"\x00"); err != nil {
			return err
		}
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		if _, err := io.WriteString(h, "\x00"); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("хеш встроенных ассетов: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractEmbedded разворачивает встроенные deploy-ассеты в
// ~/.walrus/stand/<hash> и возвращает путь к каталогу проекта.
func extractEmbedded(homeDir func() (string, error)) (string, error) {
	hash, err := embeddedHash()
	if err != nil {
		return "", err
	}
	home, err := homeDir()
	if err != nil {
		return "", fmt.Errorf("не удалось определить домашний каталог: %w", err)
	}
	parent := filepath.Join(home, ".walrus", "stand")
	dir := filepath.Join(parent, hash[:16])
	ready := filepath.Join(dir, ".ready")
	if _, err := os.Stat(ready); err == nil {
		pruneStaleStandDirs(dir)
		return dir, nil
	}

	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("создание каталога стенда %q: %w", parent, err)
	}
	tmp, err := os.MkdirTemp(parent, ".extract-*")
	if err != nil {
		return "", fmt.Errorf("временный каталог стенда: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	err = fs.WalkDir(walrus.Assets, ".", func(path string, d fs.DirEntry, err error) error {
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
		src, err := walrus.Assets.Open(path)
		if err != nil {
			return err
		}
		defer src.Close()
		mode := os.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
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
		return "", fmt.Errorf("разворачивание встроенных ассетов: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".ready"), []byte(hash), 0o600); err != nil {
		return "", fmt.Errorf("маркер ассетов: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		// Другой процесс мог успеть развернуть тот же каталог параллельно.
		if _, statErr := os.Stat(ready); statErr != nil {
			return "", fmt.Errorf("перемещение каталога ассетов %q: %w", dir, err)
		}
	}
	pruneStaleStandDirs(dir)
	return dir, nil
}

// pruneStaleStandDirs удаляет каталоги прошлых версий встроенных ассетов.
// Имя каталога — хеш ассетов, поэтому после каждого обновления бинарника
// рядом появляется ещё одна копия compose-файлов, схемы и исходников
// (несколько мегабайт). Без чистки они копились бы с каждым релизом.
//
// Удаляем только каталоги с маркером .ready и именем из 16 hex-символов:
// временные каталоги разворачивания (.extract-*) может держать другой процесс,
// и трогать их нельзя.
func pruneStaleStandDirs(dir string) {
	parent := filepath.Dir(dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	keep := filepath.Base(dir)
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || name == keep || !isStandDirName(name) {
			continue
		}
		candidate := filepath.Join(parent, name)
		if _, err := os.Stat(filepath.Join(candidate, ".ready")); err != nil {
			continue
		}
		_ = os.RemoveAll(candidate)
	}
}

// isStandDirName проверяет, что имя похоже на hash[:16] из extractEmbedded.
func isStandDirName(name string) bool {
	if len(name) != 16 {
		return false
	}
	for _, r := range name {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func hasComposeFile(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "docker-compose.yml"))
	return err == nil && !st.IsDir()
}
