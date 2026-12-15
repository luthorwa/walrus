package stand

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/luthorwa/walrus/internal/version"
)

// appliedMarker — файл рядом с docker-compose.yml с отпечатком последнего
// успешно поднятого комплекта (версия бинарника + содержимое compose).
//
// Он нужен, чтобы отличить «стенд уже поднят этой же версией» от «бинарник
// обновили, а контейнеры и образы остались от прошлой версии». Теги образов
// при этом не меняются (:latest, :16), поэтому по одному наличию образа
// обновление не увидеть, а compose мог поменяться вместе с версией.
const appliedMarker = ".walrus-started"

// projectFingerprint — хеш версии бинарника и файла docker-compose.yml.
// Пустая строка, если compose не читается: тогда start работает по-старому,
// без опознания обновления.
func projectFingerprint(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "docker-compose.yml"))
	if err != nil {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "version=%s\x00", version.Version)
	if _, err := h.Write(data); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// readAppliedFingerprint возвращает отпечаток последнего успешного запуска
// (пустая строка, если маркера ещё нет).
func readAppliedFingerprint(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, appliedMarker))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// markApplied запоминает, что образы для этого каталога уже получены текущей
// версией с текущим compose. Ошибка записи некритична: в худшем случае
// следующий start лишний раз проверит образы через pull.
func markApplied(dir string) error {
	fp := projectFingerprint(dir)
	if fp == "" {
		return nil
	}
	return os.WriteFile(filepath.Join(dir, appliedMarker), []byte(fp+"\n"), 0o644)
}
