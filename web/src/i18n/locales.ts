// The UI locales of the web (ADR 0009 §4). English is the reference: every dictionary has it,
// complete and in the main bundle, and it defines the dictionary's keys; every other locale is
// files next to the dictionary (`<file>.<locale>.ts`), loaded when first used, with missing keys
// read in English. The order is the order of the language switch (ProfileMenu).
//
// A new locale is its files plus a line here, its `lang.<tag>` label in shell.ts and its Intl
// locale in format.ts (INTL_LOCALE).
export const LOCALES = ['ru', 'en', 'de'] as const
export type Locale = (typeof LOCALES)[number]

export const REFERENCE_LOCALE = 'en' satisfies Locale

export function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && (LOCALES as readonly string[]).includes(value)
}

// The locale of a dictionary's locale file, from its path: `./i18n.ru.ts` and `./i18n.nav.ru.ts`
// are `ru`. undefined for a path that names no locale.
export function localeOfFile(path: string): string | undefined {
  return /\.([a-z]{2,3}(?:-[A-Z]{2})?)\.[cm]?[jt]sx?$/.exec(path)?.[1]
}
