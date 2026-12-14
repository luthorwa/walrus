// Command walrus - CLI-тренажёр сценариев отказа для PostgreSQL DBA.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/luthorwa/walrus/cmd/walrus/internal/cli"
)

func main() {
	os.Exit(run())
}

func run() int {
	err := cli.Execute()
	if err == nil {
		return 0
	}
	if !cli.IsSilent(err) {
		fmt.Fprintf(os.Stderr, "walrus: %v\n", err)
	}
	var exitErr interface{ ExitCode() int }
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}
