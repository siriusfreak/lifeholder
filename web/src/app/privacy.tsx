import './calm.css'
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'

// Privacy mode (research3 backlog 25): one toggle, or ⌥⇧H / Alt+Shift+H anywhere, hides every amount
// for screen sharing or a café. It is a per-device choice (localStorage), like the theme: sharing
// the screen on the laptop does not blank the phone. fmt.money masks amounts (App.tsx passes it to
// the I18nProvider), so amounts inside sentences, titles, tooltips and chart axes are covered too;
// [data-privacy] on <html> blurs amount cells and decimal inputs (base.css) for anything drawn
// without fmt.money. Nothing is sent to the server and no data changes.

export const PRIVACY_KEY = 'lh.privacy'

function readStored(): boolean {
  try {
    return localStorage.getItem(PRIVACY_KEY) === 'on'
  } catch {
    return false
  }
}

function writeStored(on: boolean) {
  try {
    if (on) localStorage.setItem(PRIVACY_KEY, 'on')
    else localStorage.removeItem(PRIVACY_KEY)
  } catch {
    // Storage blocked: the choice lasts for this page only.
  }
}

// The shortcut: Alt+Shift+H (⌥⇧H on a Mac). Matched by the physical key, since ⌥ changes the
// character on macOS; no browser binds it.
export function isPrivacyShortcut(
  e: Pick<KeyboardEvent, 'code' | 'altKey' | 'shiftKey' | 'ctrlKey' | 'metaKey'>,
): boolean {
  return e.code === 'KeyH' && e.altKey && e.shiftKey && !e.ctrlKey && !e.metaKey
}

interface PrivacyValue {
  on: boolean
  toggle(): void
  set(on: boolean): void
}

const PrivacyContext = createContext<PrivacyValue>({ on: false, toggle: () => {}, set: () => {} })

export function usePrivacy(): PrivacyValue {
  return useContext(PrivacyContext)
}

export function PrivacyProvider({ children }: { children: (on: boolean) => ReactNode }) {
  const [on, setOn] = useState(readStored)
  const set = useCallback((next: boolean) => {
    setOn(next)
    writeStored(next)
  }, [])
  const toggle = useCallback(() => {
    setOn((v) => {
      writeStored(!v)
      return !v
    })
  }, [])

  useEffect(() => {
    const root = document.documentElement
    if (on) root.dataset.privacy = 'on'
    else delete root.dataset.privacy
  }, [on])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!isPrivacyShortcut(e) || e.repeat) return
      e.preventDefault()
      toggle()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [toggle])

  // Another tab of the same browser switching it follows here (one person, one screen).
  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === PRIVACY_KEY) setOn(e.newValue === 'on')
    }
    window.addEventListener('storage', onStorage)
    return () => window.removeEventListener('storage', onStorage)
  }, [])

  const value = useMemo(() => ({ on, toggle, set }), [on, toggle, set])
  return <PrivacyContext.Provider value={value}>{children(on)}</PrivacyContext.Provider>
}
