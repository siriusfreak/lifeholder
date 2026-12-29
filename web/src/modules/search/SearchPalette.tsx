import {
  createContext,
  lazy,
  type ReactNode,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'

export interface OpenOptions {
  // Start in «Спросить агента» mode.
  agent?: boolean
  text?: string
}

interface PaletteValue {
  open(opts?: OpenOptions): void
}

const PaletteContext = createContext<PaletteValue>({ open: () => {} })

export function useSearchPalette(): PaletteValue {
  return useContext(PaletteContext)
}

// The palette itself (the kit's modal, the search API) loads on first use, not with every page.
const Palette = lazy(() => import('./Palette.tsx').then((m) => ({ default: m.Palette })))

// The ⌘K palette (design mock-up «palette») on the kit's CommandPalette: records found
// by the search API, the places to go and the quick actions in one list, and «Спросить агента»
// with the page as visible context. Opened from the header, the phone's search button or ⌘K / Ctrl+K
// anywhere (not over a modal dialog: that question is answered first).
export function SearchPaletteProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<OpenOptions | null>(null)
  const open = useCallback((opts: OpenOptions = {}) => setState(opts), [])
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === 'k') {
        if (document.querySelector('[aria-modal="true"]')) return
        e.preventDefault()
        setState({})
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  const value = useMemo(() => ({ open }), [open])
  return (
    <PaletteContext.Provider value={value}>
      {children}
      {state && (
        <Suspense fallback={null}>
          <Palette initial={state} onClose={() => setState(null)} />
        </Suspense>
      )}
    </PaletteContext.Provider>
  )
}
