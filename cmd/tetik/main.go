// Command tetik is the single distributable entry point for Tetik2.
// Until approved modules are implemented it contains no trading paths.
package main

import (
	"fmt"
	"io"
	"os"
)

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(stdout, "tetik (Go foundation only; trading disabled)")
		fmt.Fprintln(stdout, "Planned modes: core, shadow, watchdog, cli, radar, radar-exec, dataset, archive")
		return 0
	}
	switch args[0] {
	case "core", "shadow", "watchdog", "cli", "radar", "radar-exec", "dataset", "archive":
		fmt.Fprintf(stderr, "tetik %s: not implemented in Go; refusing to start\n", args[0])
	default:
		fmt.Fprintf(stderr, "tetik: unknown command %q\n", args[0])
	}
	return 2
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
