package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
)

// Declared is a kind as the registry sees it: Kind[D, P] implements it.
type Declared interface {
	KindID() string
	IsOverridable() bool
	ParseDoc(name string, data []byte) (Doc, error)
}

// Registry holds the declared kinds of a binary.
type Registry struct {
	mu    sync.RWMutex
	kinds map[string]Declared
}

// NewRegistry returns an empty registry (tests; the binary uses Kinds).
func NewRegistry() *Registry { return &Registry{kinds: map[string]Declared{}} }

// Kinds is the binary's registry: the consuming modules declare their kinds into it from their
// package (Declare), so every kind of a linked module is known before a pack is enabled.
var Kinds = NewRegistry()

// Declare registers k with Kinds; see Registry.Declare.
func Declare(k Declared) { Kinds.Declare(k) }

// Declare registers k. It panics on a malformed id or an id declared twice, like
// database/sql.Register: declaring happens when the program starts, where a mistake must stop it.
func (r *Registry) Declare(k Declared) {
	id := k.KindID()
	if !reKind.MatchString(id) {
		panic(fmt.Sprintf("catalog.Declare: kind id %q is not [a-z][a-z0-9_.]{1,60}", id))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.kinds[id]; dup {
		panic("catalog.Declare: kind " + id + " declared twice")
	}
	r.kinds[id] = k
}

// Lookup returns the kind declared under id.
func (r *Registry) Lookup(id string) (Declared, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	k, ok := r.kinds[id]
	return k, ok
}

// IDs lists the declared kinds, sorted.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.kinds))
	for id := range r.kinds {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Loaded is one decoded file.
type Loaded struct {
	// Path is the file's path in its folder ("holidays/DE-BE.yaml").
	Path string
	Doc  Doc
}

// Version is the file's data version.
func (l Loaded) Version() string { return l.Doc.CatalogHeader().Version }

// Set is the decoded catalogue files of one folder (a pack's data), by kind.
type Set struct {
	byKind map[string][]Loaded
}

// Load decodes and validates every *.yaml file of fsys, at any depth, with the kind its catalog
// field names. Every problem is reported, each starting with prefix and the file's path ("pack de:
// data/holidays/DE-BE.yaml: entry \"neujahr\": ..."): a file of an undeclared kind, one that does
// not decode or validate, and a file named .yml or .json (catalogues end in .yaml). Other files
// (a README) are not catalogues and are skipped. prefix may be empty.
func (r *Registry) Load(fsys fs.FS, prefix string) (*Set, error) {
	s := &Set{byKind: map[string][]Loaded{}}
	var errs []error
	fail := func(p string, err error) { errs = append(errs, fmt.Errorf("%s%s: %w", prefix, p, err)) }
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		switch path.Ext(p) {
		case ".yaml":
		case ".yml", ".json":
			fail(p, errors.New("a catalogue file ends in .yaml"))
			return nil
		default:
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			fail(p, err)
			return nil
		}
		id, err := peekKind(data)
		if err != nil {
			fail(p, err)
			return nil
		}
		k, ok := r.Lookup(id)
		if !ok {
			fail(p, fmt.Errorf("no module of this build declares the catalogue kind %q (declared: %s)", id, strings.Join(r.IDs(), ", ")))
			return nil
		}
		doc, err := k.ParseDoc(p, data)
		if err != nil {
			// ParseDoc's error starts with the path already.
			errs = append(errs, fmt.Errorf("%s%w", prefix, err))
			return nil
		}
		s.byKind[id] = append(s.byKind[id], Loaded{Path: p, Doc: doc})
		return nil
	})
	if err != nil {
		errs = append(errs, fmt.Errorf("%s%w", prefix, err))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// Kinds lists the kinds the set has files of, sorted.
func (s *Set) Kinds() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.byKind))
	for id := range s.byKind {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Files lists the set's files of the kind id, by path.
func (s *Set) Files(id string) []Loaded {
	if s == nil {
		return nil
	}
	return slices.Clone(s.byKind[id])
}

// Len is the number of files in the set.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	n := 0
	for _, ls := range s.byKind {
		n += len(ls)
	}
	return n
}

// Merge returns a set with the files of both (a pack with several data folders).
func (s *Set) Merge(o *Set) *Set {
	out := &Set{byKind: map[string][]Loaded{}}
	for _, src := range []*Set{s, o} {
		if src == nil {
			continue
		}
		for id, ls := range src.byKind {
			out.byKind[id] = append(out.byKind[id], ls...)
		}
	}
	return out
}

// Docs returns the set's documents of kind k, by path. A nil set has none.
func Docs[D any, P DocPtr[D]](s *Set, k Kind[D, P]) []*D {
	var out []*D
	for _, l := range s.Files(k.ID) {
		if d, ok := l.Doc.(P); ok {
			out = append(out, (*D)(d))
		}
	}
	return out
}
