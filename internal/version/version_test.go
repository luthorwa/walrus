package version

import (
	"strings"
	"testing"
)

func TestStringAndReleaseTag(t *testing.T) {
	oldV, oldC, oldD := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = oldV, oldC, oldD })

	Version, Commit, Date = "dev", "", ""
	if got := String(); got != "dev" {
		t.Fatalf("String(dev) = %q", got)
	}
	if got := ReleaseTag(); got != "" {
		t.Fatalf("ReleaseTag(dev) = %q, ожидалась пустая строка", got)
	}

	Version, Commit, Date = "v1.2.3", "deadbeefcafebabe", "2026-12-14T00:00:00Z"
	got := String()
	for _, want := range []string{"v1.2.3", "commit deadbeefcafe", "2026-12-14T00:00:00Z"} {
		if !strings.Contains(got, want) {
			t.Fatalf("String() = %q, нет %q", got, want)
		}
	}
	if ReleaseTag() != "v1.2.3" {
		t.Fatalf("ReleaseTag(v1.2.3) = %q", ReleaseTag())
	}

	Version = "1.2.3"
	if ReleaseTag() != "v1.2.3" {
		t.Fatalf("ReleaseTag без v = %q", ReleaseTag())
	}

	Version = ""
	if !strings.HasPrefix(String(), "dev") || ReleaseTag() != "" {
		t.Fatalf("пустая версия: String=%q ReleaseTag=%q", String(), ReleaseTag())
	}
}
