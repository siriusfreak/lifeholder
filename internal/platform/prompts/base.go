package prompts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// Base is the core's prompt of one LLM task: country-neutral, with the slots a pack may fill.
type Base struct {
	// Task names the prompt ("agent.system", "document_extraction"); a pack's fragment file of the
	// task fills its slots.
	Task string
	// Text is the prompt by locale code ("en" required), with {{name}} placeholders for slots and
	// vars.
	Text map[string]string
	// Slots are the neutral texts of the slots a pack may fill, by slot and locale code: what a
	// household without a pack, or whose pack has no fragment for the slot, reads ("" for a locale
	// without one).
	Slots map[string]map[string]string
	// Vars are the placeholders the caller fills on each Render (the household sentence, a date).
	Vars []string
	// Schema is the task's JSON schema with {{slot}} placeholders inside its strings (the
	// descriptions that name a country's terms); RenderSchema fills them with the slots' English
	// texts. "" for a task whose schema names none.
	Schema string
}

var rePlaceholder = regexp.MustCompile(`\{\{([a-z][a-z0-9_.]*)\}\}`)

// Check reports a base without a task or an en text, a placeholder that is neither a slot nor a
// var, and a name that is both.
func (b Base) Check() error {
	var errs []error
	if !reTask.MatchString(b.Task) {
		errs = append(errs, fmt.Errorf("task %q is not a task name", b.Task))
	}
	if err := checkLocales(b.Text); err != nil {
		errs = append(errs, err)
	}
	for _, v := range b.Vars {
		if _, ok := b.Slots[v]; ok {
			errs = append(errs, fmt.Errorf("%s is a slot and a var", v))
		}
	}
	for _, loc := range slices.Sorted(maps.Keys(b.Text)) {
		for _, m := range rePlaceholder.FindAllStringSubmatch(b.Text[loc], -1) {
			if _, slot := b.Slots[m[1]]; !slot && !slices.Contains(b.Vars, m[1]) {
				errs = append(errs, fmt.Errorf("%s text: {{%s}} is neither a slot nor a var", loc, m[1]))
			}
		}
	}
	if b.Schema != "" {
		for _, m := range rePlaceholder.FindAllStringSubmatch(b.Schema, -1) {
			if _, slot := b.Slots[m[1]]; !slot {
				errs = append(errs, fmt.Errorf("schema: {{%s}} is not a slot", m[1]))
			}
		}
		if !json.Valid([]byte(b.Schema)) {
			errs = append(errs, errors.New("schema: not JSON"))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("prompt %s: %w", b.Task, err)
	}
	return nil
}

var registered sync.Map // task → Base

// Register declares b (from the module's package, like a catalogue kind) and returns it: the
// inventory of base prompts the snapshot tests and CheckBook read. It panics on a base Check
// refuses or a task registered twice.
func Register(b Base) Base {
	if err := b.Check(); err != nil {
		panic(err)
	}
	if _, dup := registered.LoadOrStore(b.Task, b); dup {
		panic("prompts.Register: task " + b.Task + " registered twice")
	}
	return b
}

// Bases lists the registered base prompts by task.
func Bases() []Base {
	var out []Base
	registered.Range(func(_, v any) bool {
		out = append(out, v.(Base))
		return true
	})
	slices.SortFunc(out, func(a, b Base) int { return strings.Compare(a.Task, b.Task) })
	return out
}

// Rendered is a prompt as one call sends it.
type Rendered struct {
	Text string
	// Locale is the base text's locale the render picked along the caller's chain.
	Locale string
	// Version is the base's hash for that locale, and the pack's fragments' when the pack has any
	// for the task: "3f2a9c1b", "3f2a9c1b+de.77ab01c2".
	Version string
}

// Context carries the version to the LLM call log of the requests made with the returned context.
func (r Rendered) Context(ctx context.Context) context.Context {
	return llm.WithPromptVersion(ctx, r.Version)
}

// pickLocale is the first locale of loc's chain that m has (en at last).
func pickLocale[V any](m map[string]V, loc i18n.Locale) (string, bool) {
	for _, l := range i18n.Chain(loc) {
		if _, ok := m[string(l)]; ok {
			return string(l), true
		}
	}
	return "", false
}

// pick is m's text along loc's chain, "" for none.
func pick(m map[string]string, loc i18n.Locale) (string, bool) {
	l, ok := pickLocale(m, loc)
	if !ok {
		return "", false
	}
	return m[l], true
}

// Render is b in loc for h: the slots from h's pack where it has a fragment of them, else the
// base's neutral texts; the vars from vars (a missing one is empty). The fragments are read in the
// base text's locale, so a Russian prompt gets the Russian fragment and an English one (any locale
// without a base text) the English.
func (b Base) Render(h Household, loc i18n.Locale, vars map[string]string) Rendered {
	baseLoc, _ := pickLocale(b.Text, loc)
	frags := map[string]map[string]string(nil)
	if h.book != nil {
		frags = h.book.slots[b.Task]
	}
	text := rePlaceholder.ReplaceAllStringFunc(b.Text[baseLoc], func(m string) string {
		name := m[2 : len(m)-2]
		if slices.Contains(b.Vars, name) {
			return vars[name]
		}
		if t, ok := pick(frags[name], i18n.Locale(baseLoc)); ok {
			return t
		}
		t, _ := pick(b.Slots[name], i18n.Locale(baseLoc))
		return t
	})
	return Rendered{Text: text, Locale: baseLoc, Version: b.version(h, baseLoc)}
}

// Slot is the text of b's slot name in loc for h: h's pack's fragment, else the neutral text (the
// parts of a prompt the caller assembles itself, a line per content language).
func (b Base) Slot(h Household, loc i18n.Locale, name string) string {
	baseLoc, _ := pickLocale(b.Text, loc)
	if h.book != nil {
		if t, ok := pick(h.book.slots[b.Task][name], i18n.Locale(baseLoc)); ok {
			return t
		}
	}
	t, _ := pick(b.Slots[name], i18n.Locale(baseLoc))
	return t
}

// RenderSchema is b's Schema for h: each {{slot}} is the slot's English text from h's pack, else
// the neutral one, escaped for a JSON string.
func (b Base) RenderSchema(h Household) json.RawMessage {
	var frags map[string]map[string]string
	if h.book != nil {
		frags = h.book.slots[b.Task]
	}
	return json.RawMessage(rePlaceholder.ReplaceAllStringFunc(b.Schema, func(m string) string {
		name := m[2 : len(m)-2]
		t, ok := pick(frags[name], i18n.EN)
		if !ok {
			t, _ = pick(b.Slots[name], i18n.EN)
		}
		q, _ := json.Marshal(t)
		return string(q[1 : len(q)-1])
	}))
}

// version is the base's hash in loc (its text and its slots' neutral texts there), and the pack's
// fragment hash of the task when the household's pack has fragments of it.
func (b Base) version(h Household, loc string) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\x00%s\x00%s\x00%s\x00", b.Task, loc, b.Text[loc], b.Schema)
	for _, s := range slices.Sorted(maps.Keys(b.Slots)) {
		t, _ := pick(b.Slots[s], i18n.Locale(loc))
		fmt.Fprintf(sum, "%s=%q\x00", s, t)
	}
	v := hex.EncodeToString(sum.Sum(nil))[:8]
	if h.book != nil {
		if fh, ok := h.book.hashes[b.Task]; ok {
			v += "+" + h.book.pack + "." + fh
		}
	}
	return v
}

// CheckBook reports what a pack's book says about b that b does not declare: a fragment of a slot
// b has no neutral text for, and a fragment without a text in one of b's locales (a Russian prompt
// would read the English fragment). Enums are the module's to check (it names its fields).
func CheckBook(book *Book, b Base) error {
	if book == nil {
		return nil
	}
	var errs []error
	for _, slot := range book.Slots(b.Task) {
		if _, ok := b.Slots[slot]; !ok {
			errs = append(errs, fmt.Errorf("pack %s, task %s: slot %q is not one of the base's %v", book.pack, b.Task, slot,
				slices.Sorted(maps.Keys(b.Slots))))
			continue
		}
		for _, loc := range slices.Sorted(maps.Keys(b.Text)) {
			if _, ok := book.slots[b.Task][slot][loc]; !ok {
				errs = append(errs, fmt.Errorf("pack %s, task %s: slot %q has no %s text", book.pack, b.Task, slot, loc))
			}
		}
	}
	return errors.Join(errs...)
}

// LoadBook reads the book of pack id from a pack's data folder (the prompts/ files and
// glossary.yaml), for a module's tests of the pack's fragments: modules never import a pack.
func LoadBook(id string, data fs.FS) (*Book, error) {
	reg := catalog.NewRegistry()
	reg.Declare(FragmentsKind)
	reg.Declare(GlossaryKind)
	var set *catalog.Set
	if _, err := fs.Stat(data, "prompts"); err == nil {
		sub, err := fs.Sub(data, "prompts")
		if err != nil {
			return nil, err
		}
		if set, err = reg.Load(sub, "prompts/"); err != nil {
			return nil, err
		}
	}
	book, err := Compile(id, set)
	if err != nil {
		return nil, err
	}
	if raw, err := fs.ReadFile(data, "glossary.yaml"); err == nil {
		g, err := GlossaryKind.Parse("glossary.yaml", raw)
		if err != nil {
			return nil, err
		}
		book.glossary, book.legal = slices.Clone(g.Entries), g.Language
	}
	return book, nil
}
