// Command lhbuild turns a build profile into the code that links it (ADR 0001 §8, ADR 0010 §1):
//
//	lhbuild [-check] [-root DIR] [-profile FILE] [-main DIR] [-test DIR] [-json FILE]
//
// The profile (lifeholder.units.yaml) lists the country packs and the plugins an image contains;
// the core (package server) is always in. lhbuild reads each unit's lifeholder.unit.yaml, checks it
// (plugin.Parse: the id and kind the profile names, a plugin's register package) and writes
//
//   - MAIN/units.gen.go: the blank imports of the units for the binary's main package (each unit
//     registers itself from its init: pack.Register, plugin.Register);
//   - TEST/units_gen_test.go: the same imports for the tests of package server, so the server's
//     test binary composes exactly the profile the image does (the composition golden);
//   - JSON (build/units.json): id, kind, version, package, web entry and locales of every unit, for
//     the web build and the docs.
//
// -test "" and -json "" leave those out. A distribution writes the tests' imports into a folder of
// its own (-test testdata/server) and puts that file in place of the core's server/units_gen_test.go
// with `go test -overlay`, so the core's server tests compose the distribution's units. -check
// writes nothing and fails when a file differs from what the profile generates (make gen-check).
//
// A unit is named by its id, which resolves inside the module of ROOT (packs/<id>, plugins/<id>),
// or by the import path of its folder (a distribution's plugins, ADR 0010 §1), which resolves
// inside ROOT's module or through `go list`.
//
// A profile may include another one (include: <module path>/<file>, e.g. the official
// lifeholder/lifeholder.units.yaml): a distribution's profile takes the included profile's units
// first, each resolved inside the included module (its folder from `go list -m`), and adds its
// own. A unit the included profile already has is not listed twice; another unit with the same id
// is an error. A plugin from outside the core's module imports, of the core, only sdk/** (its
// tests too): lhbuild refuses the profile otherwise, as archtest does for the core's own plugins.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// ProfileFile is the build profile's file at the root of the repository (ADR 0001 §8).
const ProfileFile = "lifeholder.units.yaml"

// Generated files.
const (
	mainFile = "units.gen.go"
	testFile = "units_gen_test.go"
)

// Profile is a lifeholder.units.yaml.
type Profile struct {
	// Name names the profile ("official"); logged by nothing yet, written to units.json.
	Name string `yaml:"name"`
	// Include is the profile this one extends, as "<module path>/<file>" (a distribution:
	// lifeholder/lifeholder.units.yaml, the official profile); "" includes none.
	Include string `yaml:"include"`
	// Packs are the country packs the image compiles (ADR 0004 §1); which of them run is the
	// installation's choice (LIFEHOLDER_PACKS, the households' countries).
	Packs []string `yaml:"packs"`
	// Plugins are the plugins the image compiles (ADR 0001 §1); LIFEHOLDER_DISABLE and their
	// activation decide which run.
	Plugins []string `yaml:"plugins"`
}

// Unit is one unit of a profile, resolved.
type Unit struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Version string   `json:"version"`
	Package string   `json:"package"`       // the package the binary imports
	Web     string   `json:"web,omitempty"` // the web entry, relative to the unit's folder
	Locales []string `json:"locales"`       // the locales the unit ships (manifest, or locales/*.yaml)
}

// Build is build/units.json.
type Build struct {
	Profile string `json:"profile"`
	// Include is the profile's include ("" none).
	Include string `json:"include,omitempty"`
	Server  string `json:"server"` // the import path of package server
	Units   []Unit `json:"units"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "lhbuild:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lhbuild", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "write nothing; fail when a generated file is out of date")
	root := fs.String("root", ".", "the repository: go.mod and the profile")
	profile := fs.String("profile", ProfileFile, "the build profile, relative to -root")
	mainDir := fs.String("main", "cmd/lifeholder", "the binary's main package, relative to -root")
	testDir := fs.String("test", "server", `package server's folder for the tests' imports, relative to -root ("" leaves them out)`)
	jsonFile := fs.String("json", "build/units.json", `the units' description, relative to -root ("" leaves it out)`)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments %v", fs.Args())
	}
	files, err := Generate(*root, *profile, *mainDir, *testDir, *jsonFile)
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range files {
		p := filepath.Join(*root, f.Path)
		have, _ := os.ReadFile(p)
		if bytes.Equal(have, f.Data) {
			continue
		}
		if *check {
			errs = append(errs, fmt.Errorf("%s is out of date: run go run ./cmd/lhbuild (make gen)", f.Path))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "lhbuild:", f.Path)
	}
	return errors.Join(errs...)
}

// File is one generated file, its path relative to the root.
type File struct {
	Path string
	Data []byte
}

// Generate reads the profile under root and returns the files it generates.
func Generate(root, profileFile, mainDir, testDir, jsonFile string) ([]File, error) {
	mod, err := modulePath(root)
	if err != nil {
		return nil, err
	}
	p, units, server, err := load(root, root, mod, profileFile, nil)
	if err != nil {
		return nil, err
	}
	if err := checkPluginImports(root, strings.TrimSuffix(server, "/server"), units); err != nil {
		return nil, fmt.Errorf("%s: %w", profileFile, err)
	}
	files := []File{}
	src, err := goFile("main", profileFile, p, units, "The units of the build profile %q (ADR 0001 §8): each registers itself\n// from its init (pack.Register, plugin.Register); server.Main composes the ones that run.")
	if err != nil {
		return nil, err
	}
	files = append(files, File{Path: path.Join(filepath.ToSlash(mainDir), mainFile), Data: src})
	if testDir != "" {
		src, err := goFile("server", profileFile, p, units, "The units of the build profile %q, linked into the tests of package server as\n// "+mainFile+" links them into the binary: the tests compose what the image composes.")
		if err != nil {
			return nil, err
		}
		files = append(files, File{Path: path.Join(filepath.ToSlash(testDir), testFile), Data: src})
	}
	if jsonFile != "" {
		out, err := json.MarshalIndent(Build{Profile: p.Name, Include: p.Include, Server: server, Units: units}, "", "  ")
		if err != nil {
			return nil, err
		}
		files = append(files, File{Path: filepath.ToSlash(jsonFile), Data: append(out, '\n')})
	}
	return files, nil
}

// load reads the profile file of the module mod in dir and resolves its units, an included
// profile's first; main is the root of the build (where go list runs) and seen the includes on
// the way here. server is the import path of package server: the innermost included module's,
// since that one is the core.
func load(main, dir, mod, file string, seen []string) (Profile, []Unit, string, error) {
	name := mod + "/" + filepath.ToSlash(file)
	if slices.Contains(seen, name) {
		return Profile{}, nil, "", fmt.Errorf("%s includes itself (%s)", name, strings.Join(append(seen, name), " -> "))
	}
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return Profile{}, nil, "", err
	}
	p, err := ParseProfile(b)
	if err != nil {
		return Profile{}, nil, "", fmt.Errorf("%s: %w", file, err)
	}
	server := mod + "/server"
	var units []Unit
	if p.Include != "" {
		incMod, incFile := path.Split(p.Include)
		incMod = strings.TrimSuffix(incMod, "/")
		incDir, err := moduleDir(main, mod, dir, incMod)
		if err != nil {
			return Profile{}, nil, "", fmt.Errorf("%s: include %s: %w", file, p.Include, err)
		}
		_, units, server, err = load(main, incDir, incMod, incFile, append(seen, name))
		if err != nil {
			return Profile{}, nil, "", fmt.Errorf("%s: include %s: %w", file, p.Include, err)
		}
	}
	own, err := Resolve(dir, mod, p)
	if err != nil {
		return Profile{}, nil, "", fmt.Errorf("%s: %w", file, err)
	}
	var errs []error
	for _, u := range own {
		i := slices.IndexFunc(units, func(v Unit) bool { return v.ID == u.ID })
		switch {
		case i < 0:
			units = append(units, u)
		case units[i].Package != u.Package:
			errs = append(errs, fmt.Errorf("%s: unit id %s is %s here and %s in %s", file, u.ID, u.Package, units[i].Package, p.Include))
		}
	}
	return p, units, server, errors.Join(errs...)
}

// moduleDir is the folder of module incMod as the build rooted at main sees it: dir itself when it
// is the module of dir (mod), otherwise `go list -m` (a require, usually with a replace).
func moduleDir(main, mod, dir, incMod string) (string, error) {
	if incMod == mod {
		return dir, nil
	}
	if !cleanImportPath(incMod) {
		return "", errors.New("want <module path>/<file>")
	}
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", incMod)
	cmd.Dir = main
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go list -m %s: %w: %s", incMod, err, strings.TrimSpace(stderr.String()))
	}
	d := strings.TrimSpace(string(out))
	if d == "" {
		return "", fmt.Errorf("go list -m %s: the module has no folder (not downloaded, or not required by %s)", incMod, mod)
	}
	return d, nil
}

// checkPluginImports holds the plugins from outside the core's module core (a distribution's own,
// ADR 0010 §1) to the rule the core's archtest holds its own plugins to (ADR 0001 §8): of the core
// they import only sdk/**, tests included. Go refuses an import of the core's internal/** across
// modules by itself, but not of package server, a pack, another plugin or the generated API code,
// so nothing else would stop a distribution's plugin from reaching past the published ports.
func checkPluginImports(root, core string, units []Unit) error {
	var patterns []string
	for _, u := range units {
		if u.Kind == string(plugin.KindPlugin) && !strings.HasPrefix(u.Package, core+"/") {
			patterns = append(patterns, strings.TrimSuffix(u.Package, "/register")+"/...")
		}
	}
	if len(patterns) == 0 {
		return nil
	}
	const format = "{{.ImportPath}}{{range .Imports}} {{.}}{{end}}{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}"
	cmd := exec.Command("go", append([]string{"list", "-f", format}, patterns...)...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list %s: %w: %s", strings.Join(patterns, " "), err, strings.TrimSpace(stderr.String()))
	}
	inside := func(p, prefix string) bool { return p == prefix || strings.HasPrefix(p, prefix+"/") }
	var errs []error
	seen := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		for _, imp := range f[1:] {
			if !inside(imp, core) || inside(imp, core+"/sdk") || seen[f[0]+" "+imp] {
				continue
			}
			seen[f[0]+" "+imp] = true
			errs = append(errs, fmt.Errorf("%s imports %s: a plugin imports, of the core, only %s/sdk/** (ADR 0001 §8)", f[0], imp, core))
		}
	}
	return errors.Join(errs...)
}

var reID = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// ParseProfile reads a profile strictly (an unknown field is an error).
func ParseProfile(b []byte) (Profile, error) {
	var p Profile
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return Profile{}, err
	}
	if !reID.MatchString(p.Name) {
		return Profile{}, fmt.Errorf("name %q: want %s", p.Name, reID)
	}
	if p.Include != "" && (!cleanImportPath(p.Include) || !strings.Contains(p.Include, "/") || path.Ext(p.Include) != ".yaml") {
		return Profile{}, fmt.Errorf("include %q: want <module path>/<file>.yaml", p.Include)
	}
	seen := map[string]bool{}
	for _, e := range slices.Concat(p.Packs, p.Plugins) {
		if e == "" || seen[e] {
			return Profile{}, fmt.Errorf("unit %q is empty or named twice", e)
		}
		seen[e] = true
	}
	return p, nil
}

// Resolve finds every unit of p: its folder, manifest and the package the binary imports.
func Resolve(root, mod string, p Profile) ([]Unit, error) {
	var units []Unit
	ids := map[string]bool{}
	var errs []error
	add := func(entry string, kind plugin.Kind, local string) {
		u, err := resolve(root, mod, entry, kind, local)
		if err != nil {
			errs = append(errs, err)
			return
		}
		if ids[u.ID] {
			errs = append(errs, fmt.Errorf("unit id %s is named twice", u.ID))
			return
		}
		ids[u.ID] = true
		units = append(units, u)
	}
	for _, e := range p.Packs {
		add(e, plugin.KindPack, "packs")
	}
	for _, e := range p.Plugins {
		add(e, plugin.KindPlugin, "plugins")
	}
	return units, errors.Join(errs...)
}

// resolve is one entry: an id (local/<id> in the module) or the import path of the unit's folder.
func resolve(root, mod, entry string, kind plugin.Kind, local string) (Unit, error) {
	importPath := entry
	if reID.MatchString(entry) {
		importPath = mod + "/" + local + "/" + entry
	} else if !cleanImportPath(entry) {
		// "." and ".." would let a path inside the module name a folder outside it (filepath.Join
		// cleans them away), and the go tool refuses such an import anyway.
		return Unit{}, fmt.Errorf("%s: neither an id (%s) nor a clean import path", entry, reID)
	}
	dir, err := packageDir(root, mod, importPath)
	if err != nil {
		return Unit{}, fmt.Errorf("%s: %w", entry, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, plugin.FileName))
	if err != nil {
		return Unit{}, fmt.Errorf("%s: %w", entry, err)
	}
	m, err := plugin.Parse(b)
	if err != nil {
		return Unit{}, fmt.Errorf("%s: %w", entry, err)
	}
	if m.Kind != kind {
		return Unit{}, fmt.Errorf("%s: kind %s listed under %ss", entry, m.Kind, kind)
	}
	if reID.MatchString(entry) && m.ID != entry {
		return Unit{}, fmt.Errorf("%s: the manifest's id is %s", entry, m.ID)
	}
	u := Unit{ID: m.ID, Kind: string(m.Kind), Version: m.Version, Package: importPath, Locales: m.Locales}
	if kind == plugin.KindPlugin {
		// A plugin registers from its register package (plugin.Register in init), which only the
		// binary imports; its own package is what other code of the plugin imports.
		u.Package = importPath + "/register"
		if !hasGo(filepath.Join(dir, "register")) {
			return Unit{}, fmt.Errorf("%s: no register package in %s", entry, filepath.Join(dir, "register"))
		}
	} else if !hasGo(dir) {
		return Unit{}, fmt.Errorf("%s: no Go package in %s", entry, dir)
	}
	u.Web = m.Web
	if u.Web != "" {
		// The web build will read this path (build/units.json): it stays inside the unit's folder.
		if w := filepath.FromSlash(u.Web); !filepath.IsLocal(w) || path.Clean(u.Web) != u.Web || !fileExists(filepath.Join(dir, w)) {
			return Unit{}, fmt.Errorf("%s: web %q is not a file inside the unit's folder", entry, u.Web)
		}
	} else {
		if _, err := os.Stat(filepath.Join(dir, "web", "index.ts")); err == nil {
			u.Web = "web/index.ts"
		}
	}
	if len(u.Locales) == 0 {
		ls, _ := filepath.Glob(filepath.Join(dir, "locales", "*.yaml"))
		for _, l := range ls {
			u.Locales = append(u.Locales, strings.TrimSuffix(filepath.Base(l), ".yaml"))
		}
	}
	if u.Locales == nil {
		u.Locales = []string{}
	}
	slices.Sort(u.Locales)
	return u, nil
}

// packageDir is the folder of importPath: inside root's module by its path, otherwise go list's.
func packageDir(root, mod, importPath string) (string, error) {
	if rest, ok := strings.CutPrefix(importPath, mod+"/"); ok {
		return filepath.Join(root, filepath.FromSlash(rest)), nil
	}
	cmd := exec.Command("go", "list", "-f", "{{.Dir}}", importPath)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go list %s: %w", importPath, err)
	}
	d := strings.TrimSpace(string(out))
	if d == "" {
		return "", fmt.Errorf("go list %s: no folder", importPath)
	}
	return d, nil
}

// cleanImportPath reports whether p is a slash-separated import path without empty, "." or ".."
// elements. A leading dash is refused too: p goes to go list as an argument, where it would be
// read as a flag (-modfile=..., -exec=...); no module path starts with one.
func cleanImportPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, "\\ ") {
		return false
	}
	for el := range strings.SplitSeq(p, "/") {
		if el == "" || el == "." || el == ".." {
			return false
		}
	}
	return true
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func hasGo(dir string) bool {
	fs, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	return slices.ContainsFunc(fs, func(f string) bool { return !strings.HasSuffix(f, "_test.go") })
}

// modulePath is the module line of root's go.mod.
func modulePath(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(p), `"`), nil
		}
	}
	return "", errors.New("go.mod has no module line")
}

// goFile is a Go file of package pkg with the units' blank imports, packs first.
func goFile(pkg, profileFile string, p Profile, units []Unit, doc string) ([]byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by lhbuild from %s. DO NOT EDIT.\n\npackage %s\n\n", path.Base(filepath.ToSlash(profileFile)), pkg)
	fmt.Fprintf(&b, "// "+doc+"\nimport (\n", p.Name)
	for i, kind := range []string{string(plugin.KindPack), string(plugin.KindPlugin)} {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "\t// %ss\n", kind)
		for _, u := range units {
			if u.Kind == kind {
				fmt.Fprintf(&b, "\t_ %q\n", u.Package)
			}
		}
	}
	b.WriteString(")\n")
	return format.Source(b.Bytes())
}
