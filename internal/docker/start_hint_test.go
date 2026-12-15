package docker

import (
	"strings"
	"testing"
)

func TestDockerStartHint(t *testing.T) {
	if got := dockerStartHint("darwin"); !strings.Contains(got, "open -a Docker") {
		t.Fatalf("darwin hint = %q", got)
	}
	if got := dockerStartHint("linux"); !strings.Contains(got, "sudo systemctl start docker") {
		t.Fatalf("linux hint = %q", got)
	}
	if got := dockerStartHint("freebsd"); got == "" {
		t.Fatal("для неизвестной ОС подсказка не должна быть пустой")
	}
	if DockerStartHint() == "" {
		t.Fatal("DockerStartHint() пуст")
	}
}
