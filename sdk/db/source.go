package db

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/pressly/goose/v3"
)

// Source is one migration ledger (ADR 0003 §1): a set of goose SQL files and the table that records
// which of them a database has applied. The core keeps goose_db_version and every historic file;
// a country pack or a plugin brings its own files and its own table, so their versions never
// collide with the core's or with each other's.
type Source struct {
	// Name is "core", "pack.<id>" or "plugin.<id>" (id: lower-case letters and digits, words
	// joined by '-' or '_').
	Name string
	// Table is the ledger table. Empty means the derived name (LedgerTable); a set value must
	// equal it, so two sources can never share a ledger by a typo.
	Table string
	// FS holds the source's *.sql files at its root, named <version>_<what>.sql.
	FS fs.FS
	// After names sources whose ledgers run first. "core" is implicit for every other source; a
	// pack may follow packs, a plugin may follow packs and plugins.
	After []string
	// RequiresCore is the lowest core migration version this source's SQL relies on (0: none).
	// A binary whose core lacks it refuses to migrate instead of failing halfway on a missing
	// column.
	RequiresCore int64
	// Adopt lists versions this source takes over from the core ledger (§4): the file moved here
	// with its version, and a database that applied it as a core migration records it in this
	// ledger instead of running it again. Usually empty.
	Adopt []int64
	// Owns lists the tables this source creates or adopts. The runner does not read it; migtest
	// checks the files against it, and purge drops exactly these.
	Owns []string
}

// CoreSourceName is the name of the core ledger.
const CoreSourceName = "core"

// CoreLedgerTable is the core's ledger table, goose's default and unchanged since the first release.
const CoreLedgerTable = "goose_db_version"

// CoreSource is the core ledger over fsys (migrations.FS in the binary).
func CoreSource(fsys fs.FS) Source {
	return Source{Name: CoreSourceName, Table: CoreLedgerTable, FS: fsys}
}

// The core ledger compiled into this binary (roadmap F10b): the SDK imports nothing of the core,
// so the core's package lifeholder/migrations registers its files when it loads, and what needs
// the core's schema without being the composition root (dbtest's template) finds it here.
var compiledCore struct {
	sync.Mutex
	fsys fs.FS
}

// RegisterCore registers the core ledger's files (lifeholder/migrations does, from its init). It
// panics on a second registration: one binary has one core.
func RegisterCore(fsys fs.FS) {
	compiledCore.Lock()
	defer compiledCore.Unlock()
	if fsys == nil {
		panic("db.RegisterCore: no files")
	}
	if compiledCore.fsys != nil {
		panic("db.RegisterCore: the core ledger is registered twice")
	}
	compiledCore.fsys = fsys
}

// RegisteredCore is the core ledger RegisterCore registered (false: this binary links no core
// ledger, as a plugin's test binary does not).
func RegisteredCore() (Source, bool) {
	compiledCore.Lock()
	defer compiledCore.Unlock()
	if compiledCore.fsys == nil {
		return Source{}, false
	}
	return CoreSource(compiledCore.fsys), true
}

// sourceKinds rank the kinds of source in run order: the core completely first, then the packs,
// then the plugins.
var sourceKinds = map[string]int{CoreSourceName: 0, "pack": 1, "plugin": 2}

var sourceID = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[-_][a-z0-9]+)*$`)

// sourceKind returns the kind of a source name ("core", "pack", "plugin") and its id.
func sourceKind(name string) (kind, id string, err error) {
	if name == CoreSourceName {
		return CoreSourceName, "", nil
	}
	kind, id, ok := strings.Cut(name, ".")
	if _, known := sourceKinds[kind]; !ok || !known || kind == CoreSourceName || !sourceID.MatchString(id) {
		return "", "", fmt.Errorf("source name %q: want core, pack.<id> or plugin.<id> (id: a-z, 0-9, words joined by - or _)", name)
	}
	return kind, id, nil
}

// LedgerTable returns the ledger table of a source name: goose_db_version for the core,
// goose_<kind>_<id>_version otherwise ("pack.de" → goose_pack_de_version, "plugin.equate-plus" →
// goose_plugin_equate_plus_version).
func LedgerTable(name string) (string, error) {
	kind, id, err := sourceKind(name)
	if err != nil {
		return "", err
	}
	if kind == CoreSourceName {
		return CoreLedgerTable, nil
	}
	t := "goose_" + kind + "_" + strings.ReplaceAll(id, "-", "_") + "_version"
	if len(t) > 63 {
		return "", fmt.Errorf("source name %q: ledger table %s is longer than Postgres' 63-byte identifiers", name, t)
	}
	return t, nil
}

// IsLedgerTable reports whether a table name is migration bookkeeping of some source: the core's
// goose_db_version or a goose_<kind>_<id>_version. The bookkeeping grants and the schema check
// treat every such table alike.
func IsLedgerTable(name string) bool {
	if name == CoreLedgerTable {
		return true
	}
	mid, ok := strings.CutPrefix(name, "goose_")
	if !ok {
		return false
	}
	mid, ok = strings.CutSuffix(mid, "_version")
	return ok && mid != ""
}

// Versions returns the migration versions of fsys and their file names, the way goose collects
// them: *.sql at the root whose name starts with a positive number and an underscore; other files
// are ignored.
func Versions(fsys fs.FS) (map[int64]string, error) {
	out := map[int64]string{}
	if fsys == nil {
		return out, nil
	}
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		v, err := goose.NumericComponent(path.Base(n))
		if err != nil {
			continue
		}
		if prev, dup := out[v]; dup {
			return nil, fmt.Errorf("%s and %s share version %d", prev, n, v)
		}
		out[v] = n
	}
	return out, nil
}

// newest returns the highest version of vs, 0 for none.
func newest(vs map[int64]string) int64 {
	if len(vs) == 0 {
		return 0
	}
	return slices.Max(slices.Collect(maps.Keys(vs)))
}

// OrderSources checks a set of sources and returns them in run order (ADR 0003 §2): the core
// first, then the packs topologically by After and then by name, then the plugins the same way.
// It fails, before anything touches a database, on a missing or second core, an unknown or
// misnamed source, a ledger table that is not the derived one, an After that names a source not
// in the set or one that runs later, a cycle, a RequiresCore this binary's core does not have,
// and an Adopt version that is not this source's file or is still the core's.
func OrderSources(sources []Source) ([]Source, error) {
	var errs []error
	byName := map[string]*Source{}
	tables := map[string]string{}
	set := make([]Source, len(sources))
	copy(set, sources)
	for i := range set {
		s := &set[i]
		want, err := LedgerTable(s.Name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := byName[s.Name]; dup {
			errs = append(errs, fmt.Errorf("source %s is listed twice", s.Name))
			continue
		}
		byName[s.Name] = s
		switch {
		case s.Table == "":
			s.Table = want
		case s.Table != want:
			errs = append(errs, fmt.Errorf("source %s: ledger table %q, want %q", s.Name, s.Table, want))
		}
		if other, dup := tables[s.Table]; dup {
			errs = append(errs, fmt.Errorf("sources %s and %s share the ledger table %s", other, s.Name, s.Table))
		}
		tables[s.Table] = s.Name
		if s.FS == nil {
			errs = append(errs, fmt.Errorf("source %s has no files (FS is nil)", s.Name))
		}
	}
	core, ok := byName[CoreSourceName]
	if !ok {
		errs = append(errs, errors.New("no core source: every migration run starts with the core ledger"))
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(core.After) > 0 || core.RequiresCore != 0 || len(core.Adopt) > 0 {
		errs = append(errs, errors.New("source core: After, RequiresCore and Adopt are for packs and plugins"))
	}
	coreVersions, err := Versions(core.FS)
	if err != nil {
		return nil, fmt.Errorf("source core: %w", err)
	}

	rank := func(name string) int { k, _, _ := sourceKind(name); return sourceKinds[k] }
	for i := range set {
		s := &set[i]
		if s.Name == CoreSourceName {
			continue
		}
		for _, a := range s.After {
			switch dep, ok := byName[a]; {
			case a == CoreSourceName:
			case a == s.Name:
				errs = append(errs, fmt.Errorf("source %s: After names itself", s.Name))
			case !ok:
				errs = append(errs, fmt.Errorf("source %s needs %s, which is not in this run (not compiled in or not enabled)", s.Name, a))
			case rank(dep.Name) > rank(s.Name):
				errs = append(errs, fmt.Errorf("source %s: After names %s, but packs run before plugins", s.Name, a))
			}
		}
		versions, err := Versions(s.FS)
		if err != nil {
			errs = append(errs, fmt.Errorf("source %s: %w", s.Name, err))
			continue
		}
		if v := s.RequiresCore; v != 0 {
			if _, ok := coreVersions[v]; !ok {
				if w := newest(coreVersions); v > w {
					errs = append(errs, fmt.Errorf("%s needs core migration %d; this binary has %d", s.Name, v, w))
				} else {
					errs = append(errs, fmt.Errorf("%s needs core migration %d, which this binary's core ledger does not have (newest %d)", s.Name, v, w))
				}
			}
		}
		seen := map[int64]bool{}
		for _, v := range s.Adopt {
			switch {
			case seen[v]:
				errs = append(errs, fmt.Errorf("source %s adopts %d twice", s.Name, v))
			case versions[v] == "":
				errs = append(errs, fmt.Errorf("source %s adopts %d but has no file with that version (the file moves with its version)", s.Name, v))
			case coreVersions[v] != "":
				errs = append(errs, fmt.Errorf("source %s adopts %d, but the core still has %s: move the file, do not copy it", s.Name, v, coreVersions[v]))
			}
			seen[v] = true
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	// Kahn's algorithm per kind, always taking the smallest ready name, so the order is a pure
	// function of the set.
	out := []Source{*core}
	for _, kind := range []int{1, 2} {
		pending := map[string]*Source{}
		for i := range set {
			if s := &set[i]; rank(s.Name) == kind {
				pending[s.Name] = s
			}
		}
		for len(pending) > 0 {
			var ready []string
			for name, s := range pending {
				if !slices.ContainsFunc(s.After, func(a string) bool { _, waiting := pending[a]; return waiting }) {
					ready = append(ready, name)
				}
			}
			if len(ready) == 0 {
				names := slices.Sorted(maps.Keys(pending))
				return nil, fmt.Errorf("sources %s: their After lists form a cycle", strings.Join(names, ", "))
			}
			next := slices.MinFunc(ready, cmp.Compare[string])
			out = append(out, *pending[next])
			delete(pending, next)
		}
	}
	return out, nil
}
