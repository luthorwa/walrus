// Command walrus - CLI-тренажёр сценариев отказа для PostgreSQL DBA.
package main

import (
	"fmt"
	"os"

	"github.com/luthorwa/walrus/cmd/walrus/internal/cli"
)

func main() {
	os.Exit(run())
}

func run() int {
	if err := cli.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "walrus: %v\n", err)
		return 1
	}
	return 0
}
