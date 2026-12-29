package search

import (
	"context"
	"log/slog"

	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Languages tells search the content languages of the caller's household (ADR 0009 §1): the
// languages its records are written in, whatever each member's UI language. Lexical search ORs
// their text search configurations and query expansion asks for keywords in each. The composition
// root backs it with identity's settings port (cached there, so search asks on every query).
type Languages interface {
	ContentLanguages(ctx context.Context, s scope.Scope) ([]string, error)
}

// LanguagesFunc adapts a function to Languages.
type LanguagesFunc func(ctx context.Context, s scope.Scope) ([]string, error)

// ContentLanguages implements Languages.
func (f LanguagesFunc) ContentLanguages(ctx context.Context, s scope.Scope) ([]string, error) {
	return f(ctx, s)
}

// FixedLanguages is a Languages that always answers the same list (tests, a build without the
// setting).
type FixedLanguages []string

// ContentLanguages implements Languages.
func (f FixedLanguages) ContentLanguages(context.Context, scope.Scope) ([]string, error) {
	return []string(f), nil
}

// contentLanguages returns the normalized content languages of sc's household: the port's
// answer, or index.DefaultLanguages (German, English, Russian: what search always covered)
// without a port, with an empty answer, or when the port fails (logged; the search still runs).
func contentLanguages(ctx context.Context, l Languages, sc scope.Scope, logger *slog.Logger) []string {
	if l == nil {
		return index.NormalizeLanguages(nil)
	}
	langs, err := l.ContentLanguages(ctx, sc)
	if err != nil {
		logger.WarnContext(ctx, "search: content languages unavailable; searching in the default languages", "error", err)
		return index.NormalizeLanguages(nil)
	}
	return index.NormalizeLanguages(langs)
}
