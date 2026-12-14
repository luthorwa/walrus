// Package termtext содержит маленькие помощники для терминального вывода:
// определение TTY, цвета и OSC 8-ссылки.
package termtext

import (
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// IsTerminal сообщает, что writer — интерактивный терминал.
func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// ColorEnabled включает цвет только в TTY и не при NO_COLOR.
func ColorEnabled(w io.Writer) bool {
	if strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		return false
	}
	return IsTerminal(w)
}

// Link оборачивает URL в OSC 8-гиперссылку, если терминал поддерживает
// интерактивный вывод; иначе возвращает обычный URL.
func Link(url string, enabled bool) string {
	if !enabled {
		return url
	}
	return "\x1b]8;;" + url + "\x1b\\" + url + "\x1b]8;;\x1b\\"
}
