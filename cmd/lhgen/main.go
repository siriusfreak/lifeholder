// Command lhgen generates the code of the unit model from its declarations (ADR 0001 §2, §8, §12):
//
//	lhgen unit [-check] [-sdk IMPORT] DIR...
//	lhgen sdk [-check] [-root DIR]
//
// unit reads each DIR's lifeholder.unit.yaml, checks it (plugin.Parse) and writes DIR/unit_gen.go:
// the manifest as the Go value plugin.Manifest, which the unit hands to plugin.Register. -check
// writes nothing and fails when a unit_gen.go differs from what its manifest generates, so the Go
// manifest never drifts from the file (CI runs it; each unit's own test may too).
//
// sdk writes the SDK facade (ADR 0001 §8): for every package of the facade table (sdk.go) the file
// sdk/<pkg>/facade_gen.go of type aliases, constants, error values and function values over the
// internal packages it re-exports, and small generic wrappers for generic functions. -check fails
// when a facade file is out of date.
//
// Further commands register themselves in commands from their own files (docs, D1).
package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

// command is one subcommand: run gets the arguments after its name.
type command struct {
	usage string
	run   func(args []string, stdout, stderr io.Writer) error
}

// commands are the subcommands by name; a file of its own adds one from its init.
var commands = map[string]command{}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "lhgen:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage:\n%s", usage())
	}
	c, ok := commands[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q; usage:\n%s", args[0], usage())
	}
	return c.run(args[1:], stdout, stderr)
}

func usage() string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(commands)) {
		lines = append(lines, "  lhgen "+commands[name].usage)
	}
	return strings.Join(lines, "\n")
}
