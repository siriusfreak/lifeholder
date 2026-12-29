package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// docsDir is where the generated reference lives, relative to the module root.
const docsDir = "docs/units/reference"

// runDocs is `lhgen docs`: it writes the unit reference (ADR 0001 §12) under docs/units/reference,
// or with -check reports the files that differ from what it would write and fails.
func runDocs(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lhgen docs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "module root (default: the directory of the nearest go.mod)")
	check := fs.Bool("check", false, "write nothing; fail when the committed reference is stale")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: lhgen docs [-root dir] [-check]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dir := *root
	if dir == "" {
		var err error
		if dir, err = moduleRoot(); err != nil {
			fmt.Fprintln(stderr, "lhgen docs:", err)
			return 1
		}
	}
	files, err := generateDocs(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lhgen docs:", err)
		return 1
	}
	out := filepath.Join(dir, docsDir)
	if *check {
		stale, err := staleDocs(out, files)
		if err != nil {
			fmt.Fprintln(stderr, "lhgen docs:", err)
			return 1
		}
		if len(stale) > 0 {
			fmt.Fprintf(stderr, "lhgen docs: %s is stale (%s); run go run ./cmd/lhgen docs\n", docsDir, strings.Join(stale, ", "))
			return 1
		}
		return 0
	}
	if err := writeDocs(out, files); err != nil {
		fmt.Fprintln(stderr, "lhgen docs:", err)
		return 1
	}
	fmt.Fprintf(stdout, "lhgen docs: wrote %d files to %s\n", len(files), docsDir)
	return 0
}

// generateDocs builds the reference of the module at root.
func generateDocs(root string) (map[string]string, error) {
	l, err := load(root)
	if err != nil {
		return nil, err
	}
	m, err := l.extract()
	if err != nil {
		return nil, err
	}
	return render(m), nil
}

// staleDocs lists the files of dir that differ from files, are missing, or are left over.
func staleDocs(dir string, files map[string]string) ([]string, error) {
	var stale []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) || (err == nil && !bytes.Equal(b, []byte(files[name]))) {
			stale = append(stale, name)
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	extra, err := leftovers(dir, files)
	if err != nil {
		return nil, err
	}
	return append(stale, extra...), nil
}

// leftovers lists the Markdown files of dir the generator does not write.
func leftovers(dir string, files map[string]string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if _, ok := files[e.Name()]; !ok && !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// writeDocs writes files into dir and removes the Markdown files it no longer writes.
func writeDocs(dir string, files map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	extra, err := leftovers(dir, files)
	if err != nil {
		return err
	}
	for _, name := range extra {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// moduleRoot is the directory of the nearest go.mod above the working directory.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod above the working directory")
		}
		dir = parent
	}
}
