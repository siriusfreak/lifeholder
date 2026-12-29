import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'

// 'system' follows prefers-color-scheme through CSS alone (no data-theme attribute); an explicit
// choice sets [data-theme] on <html>, which tokens.css keys the dark palette on.
export type ThemePref = 'system' | 'light' | 'dark'
const STORAGE_KEY = 'lh.theme'

function readPref(): ThemePref {
  try {
    const v = localStorage.getItem(STORAGE_KEY)
    return v === 'light' || v === 'dark' ? v : 'system'
  } catch {
    return 'system'
  }
}

function systemPrefersDark(): boolean {
  return typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-color-scheme: dark)').matches
    : false
}

interface ThemeValue {
  pref: ThemePref
  resolved: 'light' | 'dark'
  setPref(pref: ThemePref): void
}

const ThemeContext = createContext<ThemeValue | null>(null)

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [pref, setPrefState] = useState<ThemePref>(readPref)

  useEffect(() => {
    const root = document.documentElement
    if (pref === 'system') delete root.dataset.theme
    else root.dataset.theme = pref
  }, [pref])

  const setPref = useCallback((p: ThemePref) => {
    setPrefState(p)
    try {
      if (p === 'system') localStorage.removeItem(STORAGE_KEY)
      else localStorage.setItem(STORAGE_KEY, p)
    } catch {
      // Storage blocked: the choice lasts for this session only.
    }
  }, [])

  const resolved: 'light' | 'dark' =
    pref === 'system' ? (systemPrefersDark() ? 'dark' : 'light') : pref
  const value = useMemo(() => ({ pref, resolved, setPref }), [pref, resolved, setPref])
  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
}

export function useTheme(): ThemeValue {
  const v = useContext(ThemeContext)
  if (!v) throw new Error('useTheme must be used inside <ThemeProvider>')
  return v
}
