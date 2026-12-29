package main

import (
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// imports (sweep S7b, roadmap F10/F10b) moves Go packages: every import of a mapped path, or of a
// package below it, is rewritten to the new path, in every .go file under the roots (testdata
// included, vendor, node_modules and dot folders left out). Only the import path changes: an
// explicit name stays, the file is gofmt-formatted (which sorts the import block again), and a
// second run changes nothing. A file that does not parse is reported and left alone.
//
//	lhcodemod imports [-n] -map OLD=NEW [-map OLD=NEW ...] [ROOT...]
//
// F10b ran it with -map lifeholder/gen/go/lifeholder/<p>/v1=lifeholder/sdk/gen/go/lifeholder/<p>/v1
// for common, agent and actions, after buf.gen.sdk.yaml had written those packages into sdk/gen/go.

// ImportMap is one moved package: imports of Old and of Old/... become New and New/....
type ImportMap struct{ Old, New string }

// ImportsResult are the files a run changes, by path, with their new content.
type ImportsResult struct {
	Changed map[string][]byte
	Counts  map[string]int // rewritten imports per file
	Skipped []string       // files that did not parse
}

// RewriteImports rewrites the imports of every .go file under roots.
func RewriteImports(roots []string, moves []ImportMap) (*ImportsResult, error) {
	res := &ImportsResult{Changed: map[string][]byte{}, Counts: map[string]int{}}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				n := d.Name()
				if path != root && (strings.HasPrefix(n, ".") || n == "vendor" || n == "node_modules") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out, n, err := rewriteFileImports(path, src, moves)
			if err != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", path, err))
				return nil
			}
			if n > 0 {
				res.Changed[path], res.Counts[path] = out, n
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

// mapImport is the new path of p (false: no map applies; the longest Old wins).
func mapImport(p string, moves []ImportMap) (string, bool) {
	best := -1
	for i, m := range moves {
		if (p == m.Old || strings.HasPrefix(p, m.Old+"/")) && (best < 0 || len(m.Old) > len(moves[best].Old)) {
			best = i
		}
	}
	if best < 0 {
		return "", false
	}
	return moves[best].New + strings.TrimPrefix(p, moves[best].Old), true
}

// rewriteFileImports rewrites one file's import paths in place (byte offsets of the path literals,
// so comments and layout stay), then formats it.
func rewriteFileImports(path string, src []byte, moves []ImportMap) ([]byte, int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return nil, 0, err
	}
	type edit struct {
		from, to int
		text     string
	}
	var edits []edit
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, 0, err
		}
		np, ok := mapImport(p, moves)
		if !ok {
			continue
		}
		edits = append(edits, edit{fset.Position(spec.Path.Pos()).Offset, fset.Position(spec.Path.End()).Offset, strconv.Quote(np)})
	}
	if len(edits) == 0 {
		return nil, 0, nil
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].from > edits[j].from })
	out := slices.Clone(src)
	for _, e := range edits {
		out = slices.Concat(out[:e.from], []byte(e.text), out[e.to:])
	}
	formatted, err := format.Source(out)
	if err != nil {
		return nil, 0, fmt.Errorf("the rewritten file does not format: %w", err)
	}
	return formatted, len(edits), nil
}

// Report prints what a run changes.
func (r *ImportsResult) Report(w io.Writer) {
	total := 0
	for _, p := range slices.Sorted(maps.Keys(r.Counts)) {
		total += r.Counts[p]
	}
	fmt.Fprintf(w, "lhcodemod imports: %d imports in %d files\n", total, len(r.Changed))
	for _, s := range r.Skipped {
		fmt.Fprintln(w, "  skipped (does not parse):", s)
	}
}

// Write writes the changed files.
func (r *ImportsResult) Write() error {
	for _, p := range slices.Sorted(maps.Keys(r.Changed)) {
		if err := os.WriteFile(p, r.Changed[p], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// importMapFlag is the repeatable -map OLD=NEW.
type importMapFlag []ImportMap

func (f *importMapFlag) String() string { return fmt.Sprint(*f) }

func (f *importMapFlag) Set(s string) error {
	old, nw, ok := strings.Cut(s, "=")
	if !ok || old == "" || nw == "" || strings.HasSuffix(old, "/") || strings.HasSuffix(nw, "/") {
		return fmt.Errorf("-map %q: want OLD=NEW, two import paths", s)
	}
	*f = append(*f, ImportMap{Old: old, New: nw})
	return nil
}
