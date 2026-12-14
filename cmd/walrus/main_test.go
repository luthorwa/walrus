package main

import (
	"os"
	"testing"
)

func TestRunExitCodes(t *testing.T) {
	oldArgs := os.Args
	oldErr := os.Stderr
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open devnull: %v", err)
	}
	t.Cleanup(func() {
		os.Args = oldArgs
		os.Stderr = oldErr
		_ = devNull.Close()
	})
	os.Stderr = devNull

	os.Args = []string{"walrus", "--node", "broken", "list"}
	if code := run(); code != 1 {
		t.Fatalf("run с ошибкой вернул код %d, ожидался 1", code)
	}

	os.Args = []string{"walrus", "--help"}
	if code := run(); code != 0 {
		t.Fatalf("run --help вернул код %d, ожидался 0", code)
	}
}
