package cli

import (
	"fmt"
	"io"

	"github.com/luthorwa/walrus/internal/termtext"
)

const bannerArt = "" +
	"     __          __   _                \n" +
	"     \\ \\        / /  | |               \n" +
	"      \\ \\  /\\  / /_ _| |_ __ _   _ ___ \n" +
	"       \\ \\/  \\/ / _` | | '__| | | / __|\n" +
	"        \\  /\\  / (_| | | |  | |_| \\__ \\\n" +
	"         \\/  \\/ \\__,_|_|_|   \\__,_|___/\n"

// Точный primary-цвет бренда (#184A7D) в ANSI truecolor.
const brandBlue = "\x1b[38;2;24;74;125m"

const welcomeBeforeURL = `
Добро пожаловать в Walrus — тренажёр PostgreSQL.

Сейчас подготовим учебный кластер:
  3 узла PostgreSQL/Patroni, etcd, HAProxy и PgBouncer.

Как работать:
  - в браузере: `

const welcomeAfterURL = ` — каталог сценариев, терминал и диагностика;
  - в терминале: walrus list и walrus run <id|title|random>.

Внутри сценария:
  hint   — подсказка
  done   — проверить решение
  giveup — сдаться и получить разбор

Совет: не спешите сдаваться — сначала посмотрите, что происходит на узлах
(walrus connect pg1 / patroni / etcd) или в веб-терминале.

`

func useColor(w io.Writer) bool {
	return termtext.ColorEnabled(w)
}

func printWelcome(w io.Writer, color bool) {
	art := bannerArt
	if color {
		art = brandBlue + art + "\x1b[0m"
	}
	fmt.Fprint(w, art)
	fmt.Fprint(w, welcomeBeforeURL)
	fmt.Fprint(w, termtext.Link("http://127.0.0.1:8080", color))
	fmt.Fprint(w, welcomeAfterURL)
}
