// Package version хранит метаданные сборки CLI. Значения подставляются через
// -ldflags при сборке релиза; в обычной локальной сборке остаётся "dev".
package version

import "strings"

var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// String возвращает человекочитаемую строку версии.
func String() string {
	v := strings.TrimSpace(Version)
	if v == "" {
		v = "dev"
	}
	parts := []string{v}
	if c := strings.TrimSpace(Commit); c != "" {
		if len(c) > 12 {
			c = c[:12]
		}
		parts = append(parts, "commit "+c)
	}
	if d := strings.TrimSpace(Date); d != "" {
		parts = append(parts, d)
	}
	return strings.Join(parts, " · ")
}

// IsRelease сообщает, что версия похожа на релизную vX.Y.Z (без dev/суффиксов).
func IsRelease() bool {
	tag := ReleaseTag()
	if tag == "" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// ReleaseTag возвращает тег версии для сравнения, например v0.2.0.
// Для dev-сборок возвращает пустую строку.
func ReleaseTag() string {
	v := strings.TrimSpace(Version)
	if v == "" || v == "dev" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v
}
