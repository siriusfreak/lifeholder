package llm

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// LexiconFile is one language's redaction words, <tag>/redact.yaml (ADR 0004 §3; the core's are
// data/lang/<tag>/redact.yaml, which it hands in with RegisterLanguages): the catalogue envelope,
// the language and one entry per class.
type LexiconFile struct {
	catalog.Header `yaml:",inline"`
	// Language is the file's language code; it must be its folder's.
	Language string         `yaml:"language"`
	Entries  []LexiconEntry `yaml:"entries"`
}

// LexiconEntry is a language's words for one class (its key: tax_id, id_document, phone).
type LexiconEntry struct {
	catalog.Entry `yaml:",inline"`
	// Labels are the words that label an identifier of the class (Lexicon.Labels).
	Labels []string `yaml:"labels,omitempty"`
	// NumberWords and Values are id_document's (Lexicon.NumberWords, Lexicon.DocumentValues).
	NumberWords []string `yaml:"number_words,omitempty"`
	Values      []string `yaml:"values,omitempty"`
	// National and Bracket are phone's (Lexicon.PhoneNational, Lexicon.PhoneBracket).
	National []string `yaml:"national,omitempty"`
	Bracket  []string `yaml:"bracket,omitempty"`
}

// CatalogEntries lists the entries' common fields (catalog.Doc).
func (f *LexiconFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

// LexiconKind is the catalogue kind "redaction" (schema 1) of the language files. The core hands
// its files in (RegisterLanguages); packs contribute their words in Go (RegisterPack), so the kind
// is not declared to the pack registry.
var LexiconKind = catalog.Kind[LexiconFile, *LexiconFile]{ID: "redaction", Schema: 1, UniqueKeys: true,
	Check: (*LexiconFile).check}

func (f *LexiconFile) check() error {
	var errs []error
	if !reLangTag.MatchString(f.Language) {
		errs = append(errs, fmt.Errorf("language %q is not a language code", f.Language))
	}
	for _, e := range f.Entries {
		c := Class(e.Key)
		if !c.Valid() {
			errs = append(errs, fmt.Errorf("entry %q: not a class (%v)", e.Key, Classes))
			continue
		}
		if c != ClassIDDocument && (len(e.NumberWords) > 0 || len(e.Values) > 0) {
			errs = append(errs, fmt.Errorf("entry %q: number_words and values are id_document's", e.Key))
		}
		if c != ClassPhone && (len(e.National) > 0 || len(e.Bracket) > 0) {
			errs = append(errs, fmt.Errorf("entry %q: national and bracket are phone's", e.Key))
		}
	}
	if err := f.Lexicon().Check(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Lexicon is the file's words.
func (f *LexiconFile) Lexicon() Lexicon {
	lx := Lexicon{Labels: map[Class][]string{}}
	for _, e := range f.Entries {
		c := Class(e.Key)
		if len(e.Labels) > 0 {
			lx.Labels[c] = append(lx.Labels[c], e.Labels...)
		}
		lx.NumberWords = append(lx.NumberWords, e.NumberWords...)
		lx.DocumentValues = append(lx.DocumentValues, e.Values...)
		lx.PhoneNational = append(lx.PhoneNational, e.National...)
		lx.PhoneBracket = append(lx.PhoneBracket, e.Bracket...)
	}
	return lx
}

// LoadLanguages reads every <tag>/redact.yaml of fsys: each file's lexicon by its language. dir
// names fsys in errors ("data/lang").
func LoadLanguages(fsys fs.FS, dir string) (map[string]Lexicon, error) {
	files, err := fs.Glob(fsys, "*/redact.yaml")
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	out := map[string]Lexicon{}
	var errs []error
	for _, p := range files {
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		name := path.Join(dir, p)
		f, err := LexiconKind.Parse(name, data)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if tag := path.Dir(p); f.Language != tag {
			errs = append(errs, fmt.Errorf("%s: language %q in the folder of %q", name, f.Language, tag))
			continue
		}
		out[f.Language] = f.Lexicon()
	}
	return out, errors.Join(errs...)
}

// RegisterLanguages registers the words of every <tag>/redact.yaml of fsys (LoadLanguages, then
// RegisterLanguage in the tags' order). The core hands in its language data this way when its
// package lifeholder/data/lang loads (roadmap F10b: the SDK reads no file of the core); a broken
// file is an error naming the file and the entry, and nothing of fsys is registered then.
func RegisterLanguages(fsys fs.FS, dir string) error {
	langs, err := LoadLanguages(fsys, dir)
	if err != nil {
		return err
	}
	for _, tag := range slices.Sorted(maps.Keys(langs)) {
		RegisterLanguage(tag, langs[tag])
	}
	return nil
}
