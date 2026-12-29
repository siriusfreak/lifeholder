// Typed dictionaries (ARCHITECTURE.md §9.8, ADR 0009 §4). English is the reference language: it
// defines a dictionary's keys and is always there; every other locale is read over it, so a key a
// locale lacks reads in English, never as the key.
//
// Two shapes while the dictionaries move (sweep S3, scripts/codemods/web-i18n):
//
//   - per locale (the new one): the English entries, plus the locale files next to the dictionary,
//     found by a glob so a new locale is files only:
//
//       export const messages = defineMessages({
//         en: { 'nav.title': 'Money', 'page.title': 'Transactions' },
//         // Labels the shell shows before the page loads (navigation, tabs): in the main bundle.
//         eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
//         // The rest: loaded when the locale is first used.
//         lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
//       })
//
//     and `i18n.ru.ts` holds `export default { … } satisfies LocaleMessages<typeof messages>`.
//     The type rejects a key English does not have; i18n.test.ts fails on a key Russian lacks.
//   - {ru, en} (the old one): both complete in the main bundle, parity checked by the compiler.
//
// Either reads the same: `messages.en`, `messages.ru` (Russian as loaded so far, over English),
// translate() and useT().

import { createDictionary, type Entries, isDictionary, text } from './dictionaries.ts'
import { LOCALES, type Locale, REFERENCE_LOCALE } from './locales.ts'

export { isLocale, LOCALES, type Locale, REFERENCE_LOCALE } from './locales.ts'

export type Messages<K extends string = string> = {
  readonly [L in Locale]: Readonly<Record<K, string>>
}

export type MessageKey<M> = M extends Messages<infer K> ? K : never

// The type of a locale file's default export: entries of the dictionary's keys, each optional
// (i18n.test.ts holds Russian complete), none other.
export type LocaleMessages<M> = { readonly [P in MessageKey<M>]?: string }

// The old shape: Russian and English complete, the English with exactly Russian's keys.
export function defineMessages<const R extends Record<string, string>>(dict: {
  ru: R
  en: { [P in keyof R]: string }
}): Messages<keyof R & string>
// The per-locale shape: English, and the locale files bundled (eager) or loaded on use (lazy),
// each an import.meta.glob of `<file>.<locale>.ts` with `import: 'default'`.
export function defineMessages<const R extends Record<string, string>>(dict: {
  en: R
  eager?: Readonly<Record<string, unknown>>
  lazy?: Readonly<Record<string, () => Promise<unknown>>>
}): Messages<keyof R & string>
export function defineMessages(dict: {
  ru?: Entries
  en: Entries
  eager?: Readonly<Record<string, unknown>>
  lazy?: Readonly<Record<string, () => Promise<unknown>>>
}): Messages {
  if (dict.ru !== undefined) {
    // A locale added after the {ru, en} shape (de) reads the English of such a dictionary, so code
    // that indexes a dictionary by locale finds an object there.
    for (const l of LOCALES) {
      if (!Object.hasOwn(dict, l)) Object.defineProperty(dict, l, { value: dict.en })
    }
    return dict as Messages
  }
  return createDictionary(dict.en, dict.eager, dict.lazy) as Messages
}

export type Vars = Readonly<Record<string, string | number>>

// Replaces {name} placeholders; unknown placeholders stay visible so a missing variable is noticed.
export function interpolate(template: string, vars?: Vars): string {
  if (!vars) return template
  return template.replace(/\{(\w+)\}/g, (match, name: string) => {
    const v = vars[name]
    return v === undefined ? match : String(v)
  })
}

// lookup is key's text in locale: the locale's entry, else English. A locale that has not loaded
// yet reads English for now, starts loading and renders the provider again once it has.
function lookup(messages: Messages, locale: Locale, key: string): string {
  if (isDictionary(messages)) return text(messages, locale, key) ?? messages.en[key] ?? key
  return messages[locale]?.[key] ?? messages[REFERENCE_LOCALE]?.[key] ?? key
}

// Accepts both shapes.
export function translate<K extends string>(
  messages: Messages<K>,
  locale: Locale,
  key: K,
  vars?: Vars,
): string {
  return interpolate(lookup(messages, locale, key), vars)
}
