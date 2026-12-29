import { LOCALES, localeOfFile, REFERENCE_LOCALE } from './locales.ts'

// The state of the dictionaries in the per-locale shape (ADR 0009 §4, messages.ts
// defineMessages): the English reference, the locale files bundled with it (eager) and the ones
// loaded when first used (lazy). A dictionary object reads like the {ru, en} shape: `.en` is the
// reference, every other locale a view of what has loaded so far over English, so code that
// indexes a dictionary by locale keeps working while the locale loads, and reads English until it
// has.

export type Entries = Readonly<Record<string, string>>

// A locale's load as React suspends on it: useT throws it while pending; status and value are
// the fields React's use() reads too.
export type Ready =
  | (Promise<void> & { status: 'pending' })
  | (Promise<void> & { status: 'fulfilled'; value: undefined })

// The same, as ensure() keeps it while it moves from pending to fulfilled.
type Tracked = Promise<void> & { status: 'pending' | 'fulfilled'; value: undefined }

const READY: Ready = Object.assign(Promise.resolve(), {
  status: 'fulfilled' as const,
  value: undefined,
})

interface State {
  readonly en: Entries
  readonly eager: ReadonlyMap<string, Entries>
  readonly lazy: ReadonlyMap<string, () => Promise<unknown>>
  readonly files: readonly string[]
  readonly loaded: Map<string, Entries>
  // Keys of a locale file that English does not have (a stale translation): not read, reported.
  readonly stale: Map<string, string[]>
  // A locale whose file failed to load reads English (and is tried again on the next switch).
  readonly failed: Set<string>
  readonly loading: Map<string, Tracked>
  // Locales read (translate, or a view of the active locale) before they had loaded: their load
  // tells the provider to render again.
  readonly wanted: Set<string>
  readonly views: Map<string, Entries>
}

const states = new WeakMap<object, State>()
const dictionaries: object[] = []
const listeners = new Set<() => void>()
let active: string = REFERENCE_LOCALE
let notifyScheduled = false

// The unit tests' reader (testing.ts): the lazy locale files of a dictionary as it registers,
// read at once, given their glob keys and the stack of the defineMessages call (which names the
// dictionary's file). Unset in the app.
export type ReadNow = (
  keys: readonly string[],
  stack: string,
) => ReadonlyMap<string, unknown> | undefined
let readNow: ReadNow | undefined

export function setReadNow(reader: ReadNow | undefined): void {
  readNow = reader
}

function entriesOf(state: Pick<State, 'en' | 'stale'>, locale: string, value: unknown): Entries {
  const raw =
    value !== null && typeof value === 'object' && 'default' in value
      ? (value as { default: unknown }).default
      : value
  const out: Record<string, string> = {}
  if (raw === null || typeof raw !== 'object') return out
  const stale: string[] = []
  for (const [key, text] of Object.entries(raw)) {
    if (typeof text === 'string' && Object.hasOwn(state.en, key)) out[key] = text
    else stale.push(key)
  }
  if (stale.length > 0) state.stale.set(locale, [...(state.stale.get(locale) ?? []), ...stale])
  return out
}

function byLocale<T>(files: Readonly<Record<string, T>> | undefined): Map<string, T> {
  const out = new Map<string, T>()
  for (const [path, value] of Object.entries(files ?? {})) {
    const locale = localeOfFile(path)
    if (locale !== undefined && locale !== REFERENCE_LOCALE) out.set(locale, value)
  }
  return out
}

// createDictionary builds the dictionary object of messages.ts's per-locale defineMessages.
export function createDictionary(
  en: Entries,
  eager: Readonly<Record<string, unknown>> | undefined,
  lazy: Readonly<Record<string, () => Promise<unknown>>> | undefined,
): object {
  const reference = Object.freeze({ ...en })
  const stale = new Map<string, string[]>()
  const state: State = {
    en: reference,
    eager: new Map(
      [...byLocale(eager)].map(([l, v]) => [l, entriesOf({ en: reference, stale }, l, v)]),
    ),
    lazy: byLocale(lazy),
    files: [...Object.keys(eager ?? {}), ...Object.keys(lazy ?? {})],
    loaded: new Map(),
    stale,
    failed: new Set(),
    loading: new Map(),
    wanted: new Set(),
    views: new Map(),
  }
  const dict: Record<string, Entries> = {}
  Object.defineProperty(dict, REFERENCE_LOCALE, { value: reference, enumerable: true })
  for (const locale of LOCALES) {
    if (locale === REFERENCE_LOCALE) continue
    Object.defineProperty(dict, locale, {
      enumerable: true,
      get: () => {
        if (locale === active) want(state, locale)
        return view(state, locale)
      },
    })
  }
  Object.freeze(dict)
  states.set(dict, state)
  dictionaries.push(dict)
  if (readNow && lazy) {
    for (const [key, mod] of readNow(Object.keys(lazy), new Error().stack ?? '') ?? []) {
      const locale = localeOfFile(key)
      if (locale && state.lazy.has(locale)) state.loaded.set(locale, entriesOf(state, locale, mod))
    }
  }
  // A dictionary that arrives with a page's chunk loads the locale on screen at once.
  if (active !== REFERENCE_LOCALE) void ensure(state, active)
  return dict
}

export function isDictionary(messages: object): boolean {
  return states.has(messages)
}

function view(state: State, locale: string): Entries {
  let v = state.views.get(locale)
  if (!v) {
    v = Object.freeze({
      ...state.en,
      ...state.eager.get(locale),
      ...state.loaded.get(locale),
    })
    state.views.set(locale, v)
  }
  return v
}

function settled(state: State, locale: string): boolean {
  return (
    locale === REFERENCE_LOCALE ||
    !state.lazy.has(locale) ||
    state.loaded.has(locale) ||
    state.failed.has(locale)
  )
}

function ensure(state: State, locale: string): Ready {
  if (settled(state, locale)) return READY
  const pending = state.loading.get(locale)
  if (pending) return pending as Ready
  const load = state.lazy.get(locale)
  if (!load) return READY
  const ready: Tracked = Object.assign(
    Promise.resolve()
      .then(load)
      .then(
        (mod) => {
          state.loaded.set(locale, entriesOf(state, locale, mod))
        },
        (err: unknown) => {
          // A chunk that cannot load (a deploy replaced it, the network dropped): English, never
          // a broken page.
          state.failed.add(locale)
          console.warn(`i18n: the ${locale} texts did not load`, err)
        },
      )
      .then(() => {
        state.views.delete(locale)
        state.loading.delete(locale)
        ready.status = 'fulfilled'
        if (state.wanted.delete(locale)) scheduleNotify()
      }),
    { status: 'pending' as 'pending' | 'fulfilled', value: undefined },
  )
  state.loading.set(locale, ready)
  return ready as Ready
}

function want(state: State, locale: string): void {
  if (settled(state, locale)) return
  state.wanted.add(locale)
  void ensure(state, locale)
}

function scheduleNotify(): void {
  if (notifyScheduled) return
  notifyScheduled = true
  // One render for a burst of loads (a page's dictionaries arrive together).
  setTimeout(() => {
    notifyScheduled = false
    for (const l of listeners) l()
  }, 0)
}

// whenReady is settled once messages can be read in locale without English stand-ins: at once
// for English, a locale without files and the {ru, en} shape. useT suspends on it.
export function whenReady(messages: object, locale: string): Ready {
  const state = states.get(messages)
  return state ? ensure(state, locale) : READY
}

// text is the entry of key in locale, or undefined when the locale has none (yet). Reading a
// locale that has not loaded starts its load, and its arrival renders the provider again.
export function text(messages: object, locale: string, key: string): string | undefined {
  const state = states.get(messages)
  if (!state) return undefined
  if (locale === REFERENCE_LOCALE) return state.en[key]
  const own = state.loaded.get(locale)?.[key] ?? state.eager.get(locale)?.[key]
  if (own === undefined) want(state, locale)
  return own
}

// setActiveLocale is the provider's locale: dictionaries registered later (with a page's chunk)
// load it as they arrive, and reading its view counts as wanting it.
export function setActiveLocale(locale: string): void {
  if (locale === active) return
  active = locale
  // A locale chosen again tries the files that failed last time.
  for (const d of dictionaries) states.get(d)?.failed.delete(locale)
}

// preloaded tells whether every dictionary registered so far can be read in locale.
export function preloaded(locale: string): boolean {
  return dictionaries.every((d) => {
    const state = states.get(d)
    return !state || settled(state, locale)
  })
}

// preload loads locale for every dictionary registered so far (every locale without one).
export async function preload(locale?: string): Promise<void> {
  const locales = locale === undefined ? LOCALES : [locale]
  await Promise.all(
    dictionaries.flatMap((d) => {
      const state = states.get(d)
      return state ? locales.map((l) => ensure(state, l)) : []
    }),
  )
}

// subscribe calls listener after a locale that was read before it had loaded arrives.
export function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

// What a dictionary has, for the coverage tests (i18n.test.ts): its English, the glob keys of its
// locale files, and per locale the entries of its eager files and of its lazy ones (once loaded),
// the keys English does not have, and the locales that failed to load.
export interface DictionaryReport {
  dictionary: object
  en: Entries
  files: readonly string[]
  eager: ReadonlyMap<string, Entries>
  lazy: ReadonlyMap<string, Entries>
  lazyLocales: readonly string[]
  stale: ReadonlyMap<string, readonly string[]>
  failed: readonly string[]
}

export function registeredDictionaries(): DictionaryReport[] {
  return dictionaries.flatMap((d) => {
    const s = states.get(d)
    if (!s) return []
    return [
      {
        dictionary: d,
        en: s.en,
        files: s.files,
        eager: s.eager,
        lazy: s.loaded,
        lazyLocales: [...s.lazy.keys()],
        stale: s.stale,
        failed: [...s.failed],
      },
    ]
  })
}
