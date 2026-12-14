package termtext

import (
	"bytes"
	"strings"
	"testing"
)

func TestLinkAndColor(t *testing.T) {
	if got := Link("http://127.0.0.1:8080", false); got != "http://127.0.0.1:8080" {
		t.Fatalf("Link disabled = %q", got)
	}
	got := Link("http://127.0.0.1:8080", true)
	if !strings.HasPrefix(got, "\x1b]8;;http://127.0.0.1:8080") || !strings.HasSuffix(got, "\x1b]8;;\x1b\\") {
		t.Fatalf("Link enabled = %q", got)
	}
	var buf bytes.Buffer
	if IsTerminal(&buf) || ColorEnabled(&buf) {
		t.Fatal("bytes.Buffer не терминал")
	}
	t.Setenv("NO_COLOR", "1")
	if ColorEnabled(&buf) {
		t.Fatal("NO_COLOR должен отключать цвет")
	}
}
