package i18n

import "context"

type ctxKey struct{}

// WithLocale returns ctx carrying the caller's locale chain: the user's locale first, then the
// household's locale_default (Chain adds the languages and en).
func WithLocale(ctx context.Context, locales ...Locale) context.Context {
	return context.WithValue(ctx, ctxKey{}, Chain(locales...))
}

// ChainFrom returns the locale chain WithLocale put into ctx, or the chain of the reference locale
// alone when there is none.
func ChainFrom(ctx context.Context) []Locale {
	if c, ok := ctx.Value(ctxKey{}).([]Locale); ok && len(c) > 0 {
		return c
	}
	return Chain()
}

// LocaleFrom returns the caller's locale of ctx (the first of its chain), Reference when none was
// set.
func LocaleFrom(ctx context.Context) Locale { return ChainFrom(ctx)[0] }
