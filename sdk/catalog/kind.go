package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v3"
)

// Doc is a decoded catalogue file: its envelope and its entries' common fields. A document type
// embeds Header (which gives it CatalogHeader) and lists its entries' Entry fields
// (CatalogEntries, usually EntriesOf(d.Entries)).
type Doc interface {
	CatalogHeader() *Header
	CatalogEntries() []*Entry
}

// DocPtr is the pointer type of a document type D.
type DocPtr[D any] interface {
	*D
	Doc
}

// EntryPtr is the pointer type of an entry type E, which embeds Entry.
type EntryPtr[E any] interface {
	*E
	CatalogEntry() *Entry
}

// EntriesOf lists the common fields of entries, for a document's CatalogEntries.
func EntriesOf[E any, P EntryPtr[E]](entries []E) []*Entry {
	out := make([]*Entry, len(entries))
	for i := range entries {
		out[i] = P(&entries[i]).CatalogEntry()
	}
	return out
}

// File is the document of a kind whose files carry nothing but the envelope and the entries.
type File[E any, P EntryPtr[E]] struct {
	Header  `yaml:",inline"`
	Entries []E `json:"entries" yaml:"entries"`
}

// CatalogEntries lists the entries' common fields.
func (f *File[E, P]) CatalogEntries() []*Entry { return EntriesOf[E, P](f.Entries) }

// Kind declares a catalogue kind: the module that reads it declares it with its document type
// (ADR 0004 §3, "decoded into a Go type the consuming core module declares") and registers it with
// Declare, so that a pack's files of the kind are loaded and validated when the pack is enabled.
type Kind[D any, P DocPtr[D]] struct {
	// ID is the value of the files' catalog field: ^[a-z][a-z0-9_.]{1,60}$.
	ID string
	// Schema is the schema version this binary reads; a file of another version is refused.
	Schema int
	// RequireSource asks every entry for a source, its own or the file's (legal tables).
	RequireSource bool
	// UniqueKeys refuses a key that appears twice even with validity ranges that do not overlap.
	UniqueKeys bool
	// Overridable lets members add, patch or hide entries (catalog_overrides): only for kinds
	// people already customise (merchants, institutions, senders, keyword rules), never for law.
	Overridable bool
	// Check is the kind's own validation of a decoded file, after the common checks; nil: none.
	// Its errors should name the entry.
	Check func(d *D) error
}

// KindID returns the kind's id.
func (k Kind[D, P]) KindID() string { return k.ID }

// IsOverridable reports whether members may override the kind's entries.
func (k Kind[D, P]) IsOverridable() bool { return k.Overridable }

// Parse decodes and validates one file of the kind; name is the file's name, which every error
// starts with. Unknown fields, a second document in the file, another kind or schema, and every
// rule of the common checks (ADR 0004 §9) are errors.
func (k Kind[D, P]) Parse(name string, data []byte) (*D, error) {
	d := new(D)
	if err := decodeStrict(data, d); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := k.validate(d); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return d, nil
}

// ParseDoc is Parse with the document as a Doc (the registry's view of a kind).
func (k Kind[D, P]) ParseDoc(name string, data []byte) (Doc, error) {
	d, err := k.Parse(name, data)
	if err != nil {
		return nil, err
	}
	return P(d), nil
}

// Validate runs the kind's checks on a document built in code (tests, a pack that computes one).
func (k Kind[D, P]) Validate(d *D) error { return k.validate(d) }

func (k Kind[D, P]) validate(d *D) error {
	doc := P(d)
	h := doc.CatalogHeader()
	var errs []error
	if h.Catalog != k.ID {
		errs = append(errs, fmt.Errorf("catalog is %q, want %s", h.Catalog, k.ID))
	}
	if h.Schema != k.Schema {
		errs = append(errs, fmt.Errorf("schema %d is not supported (%d)", h.Schema, k.Schema))
	}
	if _, err := ParseDay(h.Version); err != nil {
		errs = append(errs, fmt.Errorf("version: %w", err))
	}
	if h.Source != nil {
		if err := h.Source.Check(); err != nil {
			errs = append(errs, fmt.Errorf("source: %w", err))
		}
	}
	seen := map[string][]span{}
	for i, e := range doc.CatalogEntries() {
		label := e.Key
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		if err := checkEntry(e, h, k.RequireSource); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", label, err))
			continue
		}
		s := spanOf(e)
		for _, prev := range seen[e.Key] {
			if k.UniqueKeys {
				errs = append(errs, fmt.Errorf("entry %q: duplicate key", label))
				break
			}
			if prev.overlaps(s) {
				errs = append(errs, fmt.Errorf("entry %q: duplicate key with an overlapping validity (valid_from/valid_to)", label))
				break
			}
		}
		seen[e.Key] = append(seen[e.Key], s)
	}
	if len(errs) == 0 && k.Check != nil {
		if err := k.Check(d); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// decodeStrict decodes exactly one YAML document into out, refusing unknown fields and duplicate
// keys. JSON is YAML, so a JSON file decodes the same way.
func decodeStrict(data []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("the file is empty")
		}
		return err
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return errors.New("a second document after the catalogue")
	}
	return nil
}

// peekKind reads the catalog field of a file without decoding the rest.
func peekKind(data []byte) (string, error) {
	var h struct {
		Catalog string `yaml:"catalog"`
	}
	if err := yaml.Unmarshal(data, &h); err != nil {
		return "", err
	}
	if h.Catalog == "" {
		return "", errors.New("no catalog field")
	}
	return h.Catalog, nil
}
