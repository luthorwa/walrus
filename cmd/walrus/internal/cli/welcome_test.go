package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrintWelcome(t *testing.T) {
	var buf bytes.Buffer
	printWelcome(&buf, false)
	got := buf.String()
	for _, want := range []string{
		`\ \        / /  | |`,
		"Добро пожаловать в Walrus — тренажёр PostgreSQL.",
		"http://127.0.0.1:8080",
		"walrus list",
		"walrus run <id|title|random>",
		"hint",
		"done",
		"giveup",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("в приветствии нет %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "PostgreSQL и Patroni") {
		t.Fatal("в приветствии не должно быть «и Patroni»")
	}
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("без цвета не должно быть ANSI-кодов:\n%q", got)
	}

	buf.Reset()
	printWelcome(&buf, true)
	if !strings.Contains(buf.String(), brandBlue) || !strings.Contains(buf.String(), "\x1b[0m") {
		t.Fatalf("с цветом ожидались ANSI-коды бренда:\n%q", buf.String())
	}
	if !strings.Contains(buf.String(), "\x1b]8;;http://127.0.0.1:8080\x1b\\") {
		t.Fatalf("с цветом ожидалась OSC 8-ссылка на веб-версию:\n%q", buf.String())
	}
}

func TestUseColorDisabledByEnvAndNonTTY(t *testing.T) {
	var buf bytes.Buffer
	if useColor(&buf) {
		t.Fatal("bytes.Buffer не терминал")
	}
	t.Setenv("NO_COLOR", "1")
	if useColor(&buf) {
		t.Fatal("NO_COLOR должен отключать цвет")
	}
}
