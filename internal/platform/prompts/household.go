package prompts

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Household is what a prompt may say about the caller's household and the fragments it reads.
type Household struct {
	// Country is the household's ISO 3166-1 alpha-2 code; "" when not known.
	Country string
	// Languages are its content languages (ADR 0009 §1), language codes, most important first;
	// never empty.
	Languages []string
	book      *Book
}

// NewHousehold is a household of country with the content languages langs (normalised, the
// default ones when none is left) and the fragments of book (nil: country-neutral).
func NewHousehold(country string, langs []string, book *Book) Household {
	return Household{Country: country, Languages: index.NormalizeLanguages(langs), book: book}
}

// Default is the household a call reads without a resolver: no country, no pack, the content
// languages every household had before it could set its own (German, English, Russian).
func Default() Household { return NewHousehold("", nil, nil) }

// Pack is the id of the household's pack, "" for none.
func (h Household) Pack() string { return h.book.Pack() }

// Book is the household's pack fragments; nil for none.
func (h Household) Book() *Book { return h.book }

// Enum is the values of a task's schema enum the household's pack lists, else neutral (a copy).
func (h Household) Enum(task, field string, neutral []string) []string {
	if h.book != nil {
		if v, ok := h.book.enums[task][field]; ok {
			return slices.Clone(v)
		}
	}
	return slices.Clone(neutral)
}

// LanguageEnum is the values of an extraction's language field (ADR 0009 §3): the content
// languages and "other".
func (h Household) LanguageEnum() []string {
	langs := h.Languages
	if len(langs) == 0 {
		langs = index.NormalizeLanguages(nil)
	}
	return append(slices.Clone(langs), "other")
}

// Glossary is the household's pack's glossary and the terms' language (none without a pack).
func (h Household) Glossary() ([]Term, string) { return h.book.Glossary() }

// Resolver answers the household of a scope. ok is false when the household's settings could not
// be read; the answer then holds what is known (the installation's pack, the default languages).
type Resolver interface {
	Household(ctx context.Context, sc scope.Scope) (h Household, ok bool)
}

// ResolverFunc adapts a function to Resolver.
type ResolverFunc func(ctx context.Context, sc scope.Scope) (Household, bool)

// Household implements Resolver.
func (f ResolverFunc) Household(ctx context.Context, sc scope.Scope) (Household, bool) {
	return f(ctx, sc)
}

type installed struct{ r Resolver }

var current atomic.Pointer[installed]

// Use installs r as the resolver of every module's prompts (the composition root, once at the
// start, after the packs are enabled); nil removes it.
func Use(r Resolver) {
	if r == nil {
		current.Store(nil)
		return
	}
	current.Store(&installed{r: r})
}

// Resolve is the installed resolver's answer for sc; false without a resolver, without a
// household in sc, or when the resolver could not read it.
func Resolve(ctx context.Context, sc scope.Scope) (Household, bool) {
	in := current.Load()
	if in == nil || sc.HouseholdID == uuid.Nil {
		return Default(), false
	}
	h, ok := in.r.Household(ctx, sc)
	if len(h.Languages) == 0 {
		h.Languages = index.NormalizeLanguages(nil)
	}
	return h, ok
}

// For is the household of sc as Resolve answers it, Default without a resolver.
func For(ctx context.Context, sc scope.Scope) Household {
	h, _ := Resolve(ctx, sc)
	return h
}

// FromContext is For with the scope of ctx (Default without one).
func FromContext(ctx context.Context) Household {
	sc, ok := scope.From(ctx)
	if !ok {
		return Default()
	}
	return For(ctx, sc)
}

// Locality is the household's locality for the redaction layer (llm.Provider.UseLocality): its
// pack and content languages, false when the installed resolver cannot tell (none installed, the
// settings unreadable), so the layer masks with every recogniser. A household whose country's pack
// is compiled but not enabled for it (LIFEHOLDER_PACKS=none, or another country's pack chosen) is
// still masked with that pack's recognisers: the pack id is the country code, the recognisers are
// registered from the pack's init whether or not it is enabled (llm.RegisterPack), and its mail
// and documents carry that country's identifiers all the same. Masking fails towards more, never
// fewer (ADR 0002 §5).
func Locality(ctx context.Context, sc scope.Scope) (llm.Locality, bool) {
	h, ok := Resolve(ctx, sc)
	if !ok {
		return llm.Locality{}, false
	}
	p := h.Pack()
	if p == "" {
		p = strings.ToLower(h.Country)
	}
	return llm.Locality{Pack: p, Languages: slices.Clone(h.Languages)}, true
}

// SettingsFunc reads the country and the content languages of the caller's household (identity's
// settings port).
type SettingsFunc func(ctx context.Context, sc scope.Scope) (country string, languages []string, err error)

// NewResolver is the Resolver over the households' settings and the pack resolver (host.Packs):
// the household's country and content languages, and the fragments of its enabled pack. When the
// settings cannot be read (logged once per household), the answer is not ok and holds the pack the
// pack resolver gives (the installation's only pack) and the default languages. nil logger:
// slog.Default.
func NewResolver(packs pack.Resolver, settings SettingsFunc, logger *slog.Logger) Resolver {
	if logger == nil {
		logger = slog.Default()
	}
	var warned sync.Map
	return ResolverFunc(func(ctx context.Context, sc scope.Scope) (Household, bool) {
		var book *Book
		if packs != nil {
			if p, ok := packs.For(ctx, sc); ok {
				book = Of(p)
			}
		}
		country, langs, err := settings(ctx, sc)
		if err != nil {
			if _, dup := warned.LoadOrStore(sc.HouseholdID, true); !dup {
				logger.WarnContext(ctx, "prompts: household settings unavailable, using the default languages",
					"household", sc.HouseholdID, "err", err)
			}
			return NewHousehold("", nil, book), false
		}
		return NewHousehold(country, langs, book), true
	})
}
