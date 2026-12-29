// Command lhcodemod holds the mechanical rewrites of R2's sweeps (roadmap §0.1 rule 8): a work
// package writes the tool, the integrator runs it over the packages no open work package owns.
//
//	lhcodemod i18n [-n] [-diff] [-tags TAGS] [-dir DIR] [PACKAGES]
//	lhcodemod texts [-o FILE] [ROOT]
//	lhcodemod keys [-n] [-sprintf] DIR...
//	lhcodemod imports [-n] -map OLD=NEW [-map ...] [ROOT...]
//	lhcodemod movedecls [-n] -from PKG -to DIR -names A,B,... [-self PATH,...] [-copy A,...] [-map OLD=NEW ...]
//
// i18n (sweep S1, ADR 0009 §2 step 1) turns the binary language helpers of the server into
// i18n.Text and i18n.Variants:
//
//   - pick helpers, func pick(locale, ru, en string) string { if locale != "ru" { return en }; return ru }
//     (any names, either comparison): every call becomes i18n.Text{i18n.RU: ru, i18n.EN: en}.Pick(i18n.Locale(locale)),
//     and the helper goes once nothing else uses it;
//   - struct types of exactly two fields ru and en of one type T: the type becomes an alias of
//     i18n.Variants[T] (i18n.Text for string), literals key their values with i18n.RU and i18n.EN, a
//     field read x.ru becomes x[i18n.RU], and the selection "v := x.ru; if loc != "ru" { v = x.en }"
//     becomes v := x.Pick(i18n.Locale(loc));
//   - map[bool]string{true: en, false: ru}[locale != "ru"] becomes an i18n.Text pick.
//
// Every rewrite keeps what the code answers: Text.Pick answers ru for "ru" and en for any other
// locale, as the helpers did, and arguments are evaluated in their old order. A rewrite the tool
// cannot prove safe is left alone and reported: a struct field that is written, read through a
// pointer or handed to an interface (fmt, json), a helper whose locale argument has side effects
// next to arguments with calls. In the header of an if, for or switch statement the new literal goes
// in parentheses, which the composite literal ambiguity of the spec needs. Before writing, every
// loaded package (tests included) is type-checked with the rewrite, so a package that only uses a
// converted type is checked too; a rewrite that does not compile is dropped and reported, so the
// tree is never left broken. Output is gofmt-formatted, and a second run changes nothing.
//
// -n reports without writing, -diff prints the changes as a unified diff (with -n: instead of
// writing). Run it once per build tag set (private files: -tags private); PACKAGES default to ./....
//
// keys (ADR 0009 §2 step 2, the keyed-catalogue sweep of I4) moves each package's i18n.Text
// literals into its keyed catalogue texts_i18n.go, so their other locales are overlay files
// (locales/<locale>.yaml): see keys.go.
//
// imports (sweep S7b, roadmap F10b) moves Go packages: every import of OLD or below it becomes NEW
// (imports.go). movedecls (the same sweep) moves named declarations of a package, with all they
// reference, into another folder (movedecls.go): a module's kit into sdk/ports/<m>.
//
// texts writes the server texts inventory: every text of the shapes above and every i18n literal,
// per package, by its Russian, English and other entries. cmd/lhcodemod's TestServerTextsGolden
// compares it with testdata/server_texts.golden.json, so a sweep that changes a text shows it.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "lhcodemod:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: lhcodemod i18n|keys|imports|movedecls|texts [flags] [args]")
	}
	switch args[0] {
	case "i18n":
		fs := flag.NewFlagSet("i18n", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dry := fs.Bool("n", false, "report only; write nothing")
		diff := fs.Bool("diff", false, "print the changes as a unified diff")
		tags := fs.String("tags", "", "build tags (comma-separated)")
		dir := fs.String("dir", ".", "directory the package patterns are relative to")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		patterns := fs.Args()
		if len(patterns) == 0 {
			patterns = []string{"./..."}
		}
		res, err := Rewrite(Options{Dir: *dir, Tags: *tags, Patterns: patterns})
		if err != nil {
			return err
		}
		res.Report(stdout)
		if *diff {
			if err := res.Diff(stdout); err != nil {
				return err
			}
		}
		if *dry {
			return nil
		}
		return res.Write()
	case "keys":
		fs := flag.NewFlagSet("keys", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dry := fs.Bool("n", false, "report only; write nothing")
		sprintf := fs.Bool("sprintf", false, "also move fmt.Sprintf texts with the same arguments in every locale")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return fmt.Errorf("keys: name the package directories")
		}
		res, err := Keys(KeysOptions{Sprintf: *sprintf, DryRun: *dry}, fs.Args())
		if err != nil {
			return err
		}
		res.Report(stdout)
		if *dry {
			return nil
		}
		return res.Write()
	case "imports":
		fs := flag.NewFlagSet("imports", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dry := fs.Bool("n", false, "report only; write nothing")
		var moves importMapFlag
		fs.Var(&moves, "map", "OLD=NEW: imports of OLD and OLD/... move to NEW (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if len(moves) == 0 {
			return fmt.Errorf("imports: name at least one -map OLD=NEW")
		}
		roots := fs.Args()
		if len(roots) == 0 {
			roots = []string{"."}
		}
		res, err := RewriteImports(roots, moves)
		if err != nil {
			return err
		}
		res.Report(stdout)
		if *dry {
			return nil
		}
		return res.Write()
	case "movedecls":
		fs := flag.NewFlagSet("movedecls", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dry := fs.Bool("n", false, "report only; write nothing")
		from := fs.String("from", "", "import path of the source package")
		to := fs.String("to", "", "destination folder")
		names := fs.String("names", "", "comma-separated objects to move")
		self := fs.String("self", "", "comma-separated import paths that alias the destination")
		copies := fs.String("copy", "", "comma-separated objects of the closure the source keeps a copy of")
		var moves importMapFlag
		fs.Var(&moves, "map", "OLD=NEW: the moved code imports NEW for OLD (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *from == "" || *to == "" || *names == "" {
			return fmt.Errorf("movedecls: -from, -to and -names are required")
		}
		var selfs []string
		if *self != "" {
			selfs = strings.Split(*self, ",")
		}
		var copied []string
		if *copies != "" {
			copied = strings.Split(*copies, ",")
		}
		res, err := MoveDecls(MoveOptions{Dir: ".", From: *from, To: *to, Names: strings.Split(*names, ","), Self: selfs,
			Rewrite: moves, Copy: copied})
		if err != nil {
			return err
		}
		res.Report(stdout)
		if *dry {
			return nil
		}
		return res.Apply(*to)
	case "texts":
		fs := flag.NewFlagSet("texts", flag.ContinueOnError)
		fs.SetOutput(stderr)
		out := fs.String("o", "", "write the inventory to this file (default: stdout)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		root := "."
		if fs.NArg() > 0 {
			root = fs.Arg(0)
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return err
		}
		inv, err := Inventory(abs)
		if err != nil {
			return err
		}
		data := inv.JSON()
		if *out == "" {
			_, err = stdout.Write(data)
			return err
		}
		return os.WriteFile(*out, data, 0o644)
	}
	return fmt.Errorf("unknown command %q (i18n, keys, imports, movedecls, texts)", strings.Join(args[:1], ""))
}
