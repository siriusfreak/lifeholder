import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { I18nProvider as AriaI18nProvider } from 'react-aria-components'
import { preload, preloaded, setActiveLocale, subscribe, whenReady } from './dictionaries.ts'
import { createFormatters, type Formatters, INTL_LOCALE } from './format.ts'
import { isLocale, type Locale, type Messages, translate, type Vars } from './messages.ts'
import { pwaManifest } from './pwa.ts'

const STORAGE_KEY = 'lh.locale'

// The dictionary locale for a BCP 47 tag (Me.locale_tag, navigator.language, ADR 0009): the tag
// itself, else its language; undefined when the web has neither.
export function matchLocale(tag: string | null | undefined): Locale | undefined {
  if (!tag) return undefined
  const lower = tag.trim().toLowerCase()
  if (isLocale(lower)) return lower
  const base = lower.split(/[-_]/)[0]
  return isLocale(base) ? base : undefined
}

// The reference locale: what a tag the web has no dictionary for falls back to.
const REFERENCE: Locale = 'en'

// Order of precedence (§9.8): the user's stored setting (users.locale, applied later via
// adoptUserLocale), then the last choice in this browser, then navigator.language.
export function detectLocale(nav: Pick<Navigator, 'languages' | 'language'> = navigator): Locale {
  const stored = readStored()
  if (stored) return stored
  const langs = nav.languages?.length ? nav.languages : [nav.language]
  for (const l of langs) {
    const m = matchLocale(l)
    if (m) return m
  }
  return REFERENCE
}

function readStored(): Locale | null {
  try {
    const v = localStorage.getItem(STORAGE_KEY)
    return isLocale(v) ? v : null
  } catch {
    return null
  }
}

function writeStored(locale: Locale) {
  try {
    localStorage.setItem(STORAGE_KEY, locale)
  } catch {
    // Private mode or blocked storage: the choice still applies for this session.
  }
}

interface I18nValue {
  locale: Locale
  fmt: Formatters
  // User action: persists locally and through onPersist (users.locale on the server).
  setLocale(locale: Locale): void
  // Server value from /api/me (a BCP 47 tag, Me.locale_tag, or the deprecated enum's ru/en):
  // applied unless the user already chose a language in this session. A tag the web has no
  // dictionary for falls back to its language, then en.
  adoptUserLocale(locale: string): void
  // Grows when texts read in English while their locale was loading have arrived, so memoised
  // texts are computed again (useT's function changes with it).
  revision: number
}

const I18nContext = createContext<I18nValue | null>(null)

export interface I18nProviderProps {
  initialLocale: Locale
  onPersist?: ((locale: Locale) => void) | undefined
  // Privacy mode: fmt.money masks every amount.
  maskMoney?: boolean | undefined
  children: ReactNode
}

export function I18nProvider({
  initialLocale,
  onPersist,
  maskMoney = false,
  children,
}: I18nProviderProps) {
  const [locale, setState] = useState<Locale>(initialLocale)
  const [chosen, setChosen] = useState(false)
  const [revision, setRevision] = useState(0)
  // Dictionaries that arrive with a page's chunk load the locale being rendered at once.
  setActiveLocale(locale)

  // A switch to a locale whose files have not all loaded yet loads them first, so the screen
  // stays in the old language until the new one can replace it at once; the last switch wins.
  // With everything loaded (always, before a dictionary has lazy files) it is immediate.
  const target = useRef<Locale>(initialLocale)
  const apply = useCallback((l: Locale) => {
    target.current = l
    if (preloaded(l)) {
      setState(l)
      return
    }
    void preload(l).then(() => {
      if (target.current === l) setState(l)
    })
  }, [])

  const setLocale = useCallback(
    (l: Locale) => {
      setChosen(true)
      apply(l)
      writeStored(l)
      onPersist?.(l)
    },
    [apply, onPersist],
  )

  const adoptUserLocale = useCallback(
    (tag: string) => {
      if (chosen) return
      const l = matchLocale(tag) ?? REFERENCE
      apply(l)
      writeStored(l)
    },
    [apply, chosen],
  )

  useEffect(() => subscribe(() => setRevision((r) => r + 1)), [])

  // After the screen has its texts, the rest of the locale loads in the background, so a dialog
  // opened later has them at once.
  useEffect(() => {
    void preload(locale)
  }, [locale])

  // <html lang> and the installed app's name follow the language on screen.
  useLayoutEffect(() => {
    if (typeof document === 'undefined') return
    document.documentElement.lang = locale
    const link = document.querySelector<HTMLLinkElement>('link[rel="manifest"]')
    const href = pwaManifest(locale)
    if (link && link.getAttribute('href') !== href) link.setAttribute('href', href)
  }, [locale])

  const fmt = useMemo(() => createFormatters(locale, { maskMoney }), [locale, maskMoney])
  const value = useMemo<I18nValue>(
    () => ({ locale, fmt, setLocale, adoptUserLocale, revision }),
    [locale, fmt, setLocale, adoptUserLocale, revision],
  )
  // React Aria (ui/kit/) formats dates and numbers and announces lists in the same locale.
  return (
    <I18nContext.Provider value={value}>
      <AriaI18nProvider locale={INTL_LOCALE[locale]}>{children}</AriaI18nProvider>
    </I18nContext.Provider>
  )
}

export function useLocale(): I18nValue {
  const v = useContext(I18nContext)
  if (!v) throw new Error('useLocale must be used inside <I18nProvider>')
  return v
}

export type TFunction<K extends string> = (key: K, vars?: Vars) => string

// Returns a translator bound to one dictionary, so keys are checked against that module's
// dictionary. A component reading a locale whose files have not loaded suspends until they have
// (the nearest <Suspense>, or the previous screen during a navigation). It throws the
// load rather than use() it: use() of even a settled promise makes a test's synchronous act()
// stop flushing, so every test would have to await its render.
export function useT<K extends string>(messages: Messages<K>): TFunction<K> {
  const { locale, revision } = useLocale()
  const ready = whenReady(messages, locale)
  if (ready.status === 'pending') throw ready
  // biome-ignore lint/correctness/useExhaustiveDependencies: revision changes the function when a late locale file arrives, so memoised texts are computed again
  return useCallback(
    (key: K, vars?: Vars) => translate(messages, locale, key, vars),
    [messages, locale, revision],
  )
}
