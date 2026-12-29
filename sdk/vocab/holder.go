package vocab

import (
	"fmt"
	"regexp"
	"slices"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Consumer is a unit whose writes check the vocabulary. The composition root hands it the
// registry once every unit's declarations are collected (before anything serves).
type Consumer interface {
	UseVocabulary(r *Registry)
}

// Holder is a module's handle on the vocabulary: the module's own sets and keys until the
// composition's registry arrives (UseVocabulary), then that one. A module embeds or holds one and
// checks its writes through it, so it behaves as before when nothing wires a registry.
type Holder struct {
	own *Registry
	reg atomic.Pointer[Registry]
}

// NewHolder builds the handle of unit over its own declarations. They are static (the module's
// sets and today's values), so an invalid one is a bug that panics, caught by the module's tests.
func NewHolder(unit string, sets []Set, entries []Entry) *Holder {
	own, err := New(nil, Declared{Unit: unit, Sets: sets, Entries: entries})
	if err != nil {
		panic(err)
	}
	return &Holder{own: own}
}

// UseVocabulary implements Consumer.
func (h *Holder) UseVocabulary(r *Registry) {
	if r != nil {
		h.reg.Store(r)
	}
}

// Registry is the registry in effect: the composition's, else the module's own.
func (h *Holder) Registry() *Registry {
	if h == nil {
		return nil
	}
	if r := h.reg.Load(); r != nil {
		return r
	}
	return h.own
}

// Check is Registry().Check.
func (h *Holder) Check(set, key string) error { return h.Registry().Check(set, key) }

// Known is Registry().Known.
func (h *Holder) Known(set, key string) bool { return h.Registry().Known(set, key) }

// CheckKind is Registry().CheckKind.
func (h *Holder) CheckKind(kind string) error { return h.Registry().CheckKind(kind) }

// CheckVisibility is Registry().CheckVisibility.
func (h *Holder) CheckVisibility(kind string, v scope.Visibility) error {
	return h.Registry().CheckVisibility(kind, v)
}

// Values is a convenience for a module's Vocabulary: one entry per key of set.
func Values(set string, keys ...string) []Entry {
	out := make([]Entry, len(keys))
	for i, k := range keys {
		out[i] = Entry{Set: set, Key: k}
	}
	return out
}

// mailKindRE is what the database's chunks_mail_private matches: the kinds of mail-derived records.
var mailKindRE = regexp.MustCompile(`^(email|mail)`)

// CheckMailKinds refuses a mail record kind (module.MailScope.SubjectKinds) that does not start with
// "mail" or "email": the database keeps mail-derived chunks private by that prefix
// (chunks_mail_private), so a unit's mail kind named otherwise would escape it (ADR 0002 §5a).
func CheckMailKinds(kinds []string) error {
	var bad []string
	for _, k := range kinds {
		if !mailKindRE.MatchString(k) {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fmt.Errorf("%w: mail record kinds must start with mail or email (chunks_mail_private): %q", ErrInvalid, bad)
	}
	return nil
}
