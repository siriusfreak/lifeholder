package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
)

// An edit replaces the bytes [start, end) of a file with its parts: literal text, or a range of
// the original file, itself rendered with the edits inside it. So a rewrite moves its operands
// verbatim, comments and all, and a rewrite inside an operand (a pick call in a pick call's
// argument) still applies.
type edit struct {
	start, end int
	parts      []part
	unit       string
}

type part struct {
	text       string
	start, end int
	isRange    bool
}

func text(s string) part            { return part{text: s} }
func span(start, end int) part      { return part{start: start, end: end, isRange: true} }
func (e edit) key() string          { return fmt.Sprintf("%d:%d:%s", e.start, e.end, e.describe()) }
func (e edit) contains(o edit) bool { return e.start <= o.start && o.end <= e.end }

func (e edit) describe() string {
	var b strings.Builder
	for _, p := range e.parts {
		if p.isRange {
			fmt.Fprintf(&b, "[%d,%d)", p.start, p.end)
		} else {
			b.WriteString(strconv.Quote(p.text))
		}
	}
	return b.String()
}

// importToken stands for the file's name of the i18n package in an edit's text; render replaces
// it once it knows the name.
const importToken = "\x00i18n\x00"

// sortEdits orders edits by start, an insertion before a replacement at the same place and an
// outer edit before the ones inside it, and reports a pair that overlaps without nesting.
func sortEdits(edits []edit) error {
	slices.SortStableFunc(edits, func(a, b edit) int {
		if a.start != b.start {
			return a.start - b.start
		}
		switch {
		case a.start == a.end && b.start != b.end:
			return -1
		case b.start == b.end && a.start != a.end:
			return 1
		}
		return b.end - a.end
	})
	var stack []edit
	for _, e := range edits {
		for len(stack) > 0 && stack[len(stack)-1].end <= e.start {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			if top := stack[len(stack)-1]; !top.contains(e) {
				return fmt.Errorf("edits overlap: [%d,%d) of %s and [%d,%d) of %s", top.start, top.end, top.unit, e.start, e.end, e.unit)
			}
		}
		if e.end > e.start {
			stack = append(stack, e)
		}
	}
	return nil
}

// render writes src[start:end) with the edits (sorted) that lie inside it; an edit inside another
// is rendered when the outer one moves the range that holds it.
func render(src []byte, edits []edit, start, end int) string {
	var b strings.Builder
	pos := start
	for _, e := range edits {
		if e.start < pos || e.end > end {
			continue
		}
		b.Write(src[pos:e.start])
		for _, p := range e.parts {
			if p.isRange {
				b.WriteString(render(src, edits, p.start, p.end))
			} else {
				b.WriteString(p.text)
			}
		}
		pos = e.end
	}
	b.Write(src[pos:end])
	return b.String()
}

// rewriteFile applies edits to src, imports the i18n package under a free name when an edit
// names it, and formats the result as gofmt does.
func rewriteFile(filename string, src []byte, edits []edit, i18nPath string) ([]byte, error) {
	if err := sortEdits(edits); err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	out := render(src, edits, 0, len(src))
	if strings.Contains(out, importToken) {
		name, err := importName(filename, src, i18nPath)
		if err != nil {
			return nil, err
		}
		out = strings.ReplaceAll(out, importToken, name)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filename, out, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("%s: the rewrite does not parse: %w", filename, err)
		}
		if name == "i18n" {
			astutil.AddImport(fset, f, i18nPath)
		} else {
			astutil.AddNamedImport(fset, f, name, i18nPath)
		}
		var buf bytes.Buffer
		if err := format.Node(&buf, fset, f); err != nil {
			return nil, fmt.Errorf("%s: %w", filename, err)
		}
		out = ownGroup(buf.String(), i18nPath)
	}
	formatted, err := format.Source([]byte(out))
	if err != nil {
		return nil, fmt.Errorf("%s: the rewrite does not format: %w", filename, err)
	}
	return formatted, nil
}

// ownGroup moves the i18n import into a group of its own at the end of the import block when no
// other import of the module is there for it to join (the standard library, other modules and the
// module's own packages stand in separate groups).
func ownGroup(src, i18nPath string) string {
	mod := strings.TrimSuffix(i18nPath, "/sdk/i18n")
	start := strings.Index(src, "\nimport (\n")
	if start < 0 {
		return src
	}
	end := strings.Index(src[start:], "\n)\n")
	if end < 0 {
		return src
	}
	end += start
	lines := strings.Split(src[start+len("\nimport (\n"):end], "\n")
	at, others := -1, false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasSuffix(t, strconv.Quote(i18nPath)) {
			at = i
		} else if strings.Contains(t, `"`+mod+"/") {
			others = true
		}
	}
	if at < 0 || others {
		return src
	}
	line := lines[at]
	lines = append(lines[:at], lines[at+1:]...)
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = append(lines, "", line)
	return src[:start] + "\nimport (\n" + strings.Join(lines, "\n") + src[end:]
}

// importName is the name the file knows the i18n package by: its import's name, else "i18n"
// unless the file declares or imports something else by that name, then "lhi18n".
func importName(filename string, src []byte, i18nPath string) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return "", err
	}
	taken := false
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		name := ""
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if path == i18nPath {
			if name == "" {
				return "i18n", nil
			}
			if name != "_" && name != "." {
				return name, nil
			}
		}
		if name == "i18n" || (name == "" && strings.HasSuffix(path, "/i18n") && path != i18nPath) {
			taken = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "i18n" && id.Obj != nil {
			taken = true
		}
		return !taken
	})
	if taken {
		return "lhi18n", nil
	}
	return "i18n", nil
}
