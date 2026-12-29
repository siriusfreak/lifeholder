package prompts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// FragmentFile is a pack's fragments of one task (packs/<id>/data/prompts/<task>.yaml).
type FragmentFile struct {
	catalog.Header `yaml:",inline"`
	// Task is the base prompt the fragments fill ("agent.system", "document_extraction").
	Task    string     `yaml:"task"`
	Entries []Fragment `yaml:"entries"`
}

// CatalogEntries lists the entries' common fields (catalog.Doc).
func (f *FragmentFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

// Fragment is one entry: a slot's text per locale (its key is the slot), or the values of one of the
// task's schema enums (its key is "enum." and the field: "enum.tax_relevance.category").
type Fragment struct {
	catalog.Entry `yaml:",inline"`
	// Text is the slot's text by locale code; en is required (every chain ends in it).
	Text map[string]string `yaml:"text,omitempty"`
	// Values are the enum's values, in the order the schema lists them.
	Values []string `yaml:"values,omitempty"`
}

// EnumPrefix starts the key of an enum entry.
const EnumPrefix = "enum."

// FragmentsKind is the catalogue kind "prompts" (schema 1): keys are unique in a file.
var FragmentsKind = catalog.Kind[FragmentFile, *FragmentFile]{ID: "prompts", Schema: 1, UniqueKeys: true,
	Check: (*FragmentFile).check}

var (
	reTask  = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	reValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,59}$`)
)

func (f *FragmentFile) check() error {
	var errs []error
	if !reTask.MatchString(f.Task) || len(f.Task) > 60 {
		errs = append(errs, fmt.Errorf("task %q is not a task name", f.Task))
	}
	for _, e := range f.Entries {
		switch enum := strings.HasPrefix(e.Key, EnumPrefix); {
		case enum && (len(e.Values) == 0 || e.Text != nil):
			errs = append(errs, fmt.Errorf("entry %q: an enum has values and no text", e.Key))
		case !enum && (e.Text == nil || e.Values != nil):
			errs = append(errs, fmt.Errorf("entry %q: a slot has a text and no values", e.Key))
		case enum:
			for i, v := range e.Values {
				if !reValue.MatchString(v) || slices.Contains(e.Values[:i], v) {
					errs = append(errs, fmt.Errorf("entry %q: value %q is malformed or repeated", e.Key, v))
				}
			}
		default:
			if err := checkLocales(e.Text); err != nil {
				errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
			}
		}
	}
	return errors.Join(errs...)
}

// checkLocales reports a text map without en or with a key that is not a canonical locale.
func checkLocales(m map[string]string) error {
	if _, ok := m[string(i18n.Reference)]; !ok {
		return fmt.Errorf("no %s text", i18n.Reference)
	}
	for k := range m {
		if l, err := i18n.Parse(k); err != nil || string(l) != k {
			return fmt.Errorf("%q is not a canonical locale", k)
		}
	}
	return nil
}

// GlossaryFile is a pack's glossary (packs/<id>/data/glossary.yaml): the legal terms that stay in
// the pack's legal language in every UI locale, each explained per locale.
type GlossaryFile struct {
	catalog.Header `yaml:",inline"`
	// Language is the terms' language: the pack's legal language (pack.Manifest.LegalTerms).
	Language string `yaml:"language"`
	Entries  []Term `yaml:"entries"`
}

// CatalogEntries lists the entries' common fields (catalog.Doc).
func (f *GlossaryFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

// Term is one glossary entry.
type Term struct {
	catalog.Entry `yaml:",inline"`
	// Term is the term as it stays, in the glossary's language ("Anlage N", "§35a EStG").
	Term string `yaml:"term"`
	// Explain explains it by locale code; en is required.
	Explain map[string]string `yaml:"explain"`
}

// GlossaryKind is the catalogue kind "glossary" (schema 1): keys are unique, every term is unique.
var GlossaryKind = catalog.Kind[GlossaryFile, *GlossaryFile]{ID: "glossary", Schema: 1, UniqueKeys: true,
	Check: (*GlossaryFile).check}

func (f *GlossaryFile) check() error {
	var errs []error
	if l, err := i18n.ParseLanguage(f.Language); err != nil || string(l) != f.Language {
		errs = append(errs, fmt.Errorf("language %q is not a language code", f.Language))
	}
	seen := map[string]bool{}
	for _, e := range f.Entries {
		t := strings.TrimSpace(e.Term)
		switch {
		case t == "" || t != e.Term || len(t) > 120:
			errs = append(errs, fmt.Errorf("entry %q: the term is empty, padded or longer than 120 bytes", e.Key))
		case seen[strings.ToLower(t)]:
			errs = append(errs, fmt.Errorf("entry %q: the term %q is in the glossary twice", e.Key, t))
		}
		seen[strings.ToLower(t)] = true
		if err := checkLocales(e.Explain); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func init() {
	catalog.Declare(FragmentsKind)
	catalog.Declare(GlossaryKind)
}

// Book is one pack's fragments and glossary, compiled (Compile, Of).
type Book struct {
	pack     string
	slots    map[string]map[string]map[string]string // task → slot → locale → text
	enums    map[string]map[string][]string          // task → field → values
	hashes   map[string]string                       // task → hash of its fragments
	glossary []Term
	legal    string
}

// Pack is the book's pack id.
func (b *Book) Pack() string {
	if b == nil {
		return ""
	}
	return b.pack
}

// Tasks lists the tasks the book has fragments of, sorted.
func (b *Book) Tasks() []string {
	if b == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(b.hashes))
}

// Slots lists a task's slots, sorted.
func (b *Book) Slots(task string) []string {
	if b == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(b.slots[task]))
}

// Enums lists a task's enum fields, sorted.
func (b *Book) Enums(task string) []string {
	if b == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(b.enums[task]))
}

// Locales lists the locales of a task's slot, sorted.
func (b *Book) Locales(task, slot string) []string {
	if b == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(b.slots[task][slot]))
}

// Glossary is the pack's glossary, in the file's order, and the terms' language.
func (b *Book) Glossary() ([]Term, string) {
	if b == nil {
		return nil, ""
	}
	return slices.Clone(b.glossary), b.legal
}

// Compile builds the book of pack id from its catalogue files: one fragment file per task, at
// most one glossary.
func Compile(id string, set *catalog.Set) (*Book, error) {
	b := &Book{pack: id, slots: map[string]map[string]map[string]string{}, enums: map[string]map[string][]string{},
		hashes: map[string]string{}}
	var errs []error
	for _, l := range set.Files(FragmentsKind.ID) {
		f := l.Doc.(*FragmentFile)
		if _, dup := b.hashes[f.Task]; dup {
			errs = append(errs, fmt.Errorf("%s: a second file of task %s", l.Path, f.Task))
			continue
		}
		h := sha256.New()
		fmt.Fprintf(h, "%s\x00", f.Task)
		b.slots[f.Task], b.enums[f.Task] = map[string]map[string]string{}, map[string][]string{}
		for _, e := range f.Entries {
			if field, ok := strings.CutPrefix(e.Key, EnumPrefix); ok {
				b.enums[f.Task][field] = slices.Clone(e.Values)
				fmt.Fprintf(h, "enum %s %q\x00", field, e.Values)
				continue
			}
			b.slots[f.Task][e.Key] = maps.Clone(e.Text)
			for _, loc := range slices.Sorted(maps.Keys(e.Text)) {
				fmt.Fprintf(h, "slot %s %s %q\x00", e.Key, loc, e.Text[loc])
			}
		}
		b.hashes[f.Task] = hex.EncodeToString(h.Sum(nil))[:8]
	}
	glossaries := set.Files(GlossaryKind.ID)
	if len(glossaries) > 1 {
		errs = append(errs, fmt.Errorf("%d glossaries (%s, %s, ...): a pack has one", len(glossaries), glossaries[0].Path, glossaries[1].Path))
	}
	if len(glossaries) > 0 {
		g := glossaries[0].Doc.(*GlossaryFile)
		b.glossary, b.legal = slices.Clone(g.Entries), g.Language
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("pack %s: %w", id, err)
	}
	return b, nil
}

// books caches each enabled pack's book.
var books sync.Map // *pack.Enabled → *Book

// Of is the book of an enabled pack (compiled once); nil for nil, and for a pack whose files do not
// compile (Check reports it at the start).
func Of(p *pack.Enabled) *Book {
	if p == nil {
		return nil
	}
	if b, ok := books.Load(p); ok {
		return b.(*Book)
	}
	b, err := Compile(p.ID(), p.Catalogs())
	if err != nil {
		b = nil
	}
	actual, _ := books.LoadOrStore(p, b)
	return actual.(*Book)
}

// Check compiles the books of the enabled packs, so that a pack with two files of one task, or two
// glossaries, stops the start naming them (the catalogue loader validated each file already), and
// checks each book against its pack and the base prompts this binary registered: a glossary in
// another language than the pack's legal terms (pack.Manifest.LegalTerms), and a fragment of a
// slot its base does not have or without a text in one of the base's locales (CheckBook), which
// no prompt would read or would read in the wrong language, stop the start too. A fragment file of
// a task no linked module registers is left alone: that module is not in this build.
func Check(set *pack.Set) error {
	var errs []error
	for _, p := range set.Packs() {
		b, err := Compile(p.ID(), p.Catalogs())
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := checkBook(b, p.Manifest().LegalTerms); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// checkBook checks b's glossary language against legal, the pack's legal-terms language, and b
// against every registered base it has fragments of (CheckBook).
func checkBook(b *Book, legal string) error {
	var errs []error
	if b.legal != "" && b.legal != legal {
		errs = append(errs, fmt.Errorf("pack %s: the glossary is in %q, the pack's legal terms in %q", b.pack, b.legal, legal))
	}
	for _, task := range b.Tasks() {
		if v, ok := registered.Load(task); ok {
			if err := CheckBook(b, v.(Base)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
