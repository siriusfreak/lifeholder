package i18n

import (
	"fmt"
	"io/fs"
)

// The units' keyed catalogues (ADR 0009 §2 step 2, as built in I4). Sweep lhcodemod keys moved a
// unit's i18n.Text literals into one catalogue per unit (texts_i18n.go: the en and ru texts stay in
// Go), and every literal became a lookup of its key, so the texts of other locales are files:
// <unit>/locales/<locale>.yaml, embedded and laid over the catalogue when it is registered.
//
//	//go:embed locales
//	var locales embed.FS
//
//	var texts = i18n.Register("notify", i18n.Messages{
//		"deadline": {i18n.RU: "Срок", i18n.EN: "Deadline"},
//	}).WithOverlays(locales, "locales")
//
//	texts.Message("deadline").Pick(i18n.Locale(locale))

// Message is the text of key in every locale the catalogue has, overlays included: the Text the
// literal was before the sweep, plus its translations. A key the catalogue lacks reads as the key
// itself in en (the sweep only writes keys it registered, so this is a typo the tests show).
// The Text is shared: read it, never write to it.
func (c *Catalogue) Message(key string) Text {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if t, ok := c.msgs[key]; ok {
		return t
	}
	return Text{Reference: key}
}

// Sprintf formats every entry of t with the same arguments: a catalogue message with fmt verbs, as
// the literal i18n.Text{i18n.RU: fmt.Sprintf(ru, a...), i18n.EN: fmt.Sprintf(en, a...)} was. A
// translation keeps the verbs of the English text in their order, or names them by index
// (%[2]s).
func (t Text) Sprintf(args ...any) Text {
	out := make(Text, len(t))
	for l, s := range t {
		out[l] = fmt.Sprintf(s, args...)
	}
	return out
}

// WithOverlays lays every <locale>.yaml of dir in fsys over the catalogue (LoadOverlays) and
// returns it. A unit calls it on its package-level catalogue, so the translations are there before
// any other package-level value reads a message; a file that is not a locale, a key the catalogue
// does not have or a malformed file panics, as Register does, and so fails every test of the
// unit.
func (c *Catalogue) WithOverlays(fsys fs.FS, dir string) *Catalogue {
	if err := c.LoadOverlays(fsys, dir); err != nil {
		panic(err)
	}
	return c
}
