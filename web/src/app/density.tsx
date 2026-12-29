import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'

// Row density (ds.css [data-density]): comfortable by default, compact packs tables and lists
// tighter. A per-device choice like the theme (the phone keeps its touch sizes either way, see
// tokens.css), set from the profile menu; [data-density] on <html> re-sizes every row and control.
export type Density = 'comfortable' | 'compact'
export const DENSITY_KEY = 'lh.density'

function readDensity(): Density {
  try {
    return localStorage.getItem(DENSITY_KEY) === 'compact' ? 'compact' : 'comfortable'
  } catch {
    return 'comfortable'
  }
}

interface DensityValue {
  density: Density
  setDensity(d: Density): void
}

const DensityContext = createContext<DensityValue>({ density: 'comfortable', setDensity: () => {} })

export function useDensity(): DensityValue {
  return useContext(DensityContext)
}

export function DensityProvider({ children }: { children: ReactNode }) {
  const [density, setState] = useState<Density>(readDensity)
  useEffect(() => {
    const root = document.documentElement
    if (density === 'compact') root.dataset.density = 'compact'
    else delete root.dataset.density
  }, [density])
  const setDensity = useCallback((d: Density) => {
    setState(d)
    try {
      if (d === 'compact') localStorage.setItem(DENSITY_KEY, d)
      else localStorage.removeItem(DENSITY_KEY)
    } catch {
      // Storage blocked: the choice lasts for this page only.
    }
  }, [])
  const value = useMemo(() => ({ density, setDensity }), [density, setDensity])
  return <DensityContext.Provider value={value}>{children}</DensityContext.Provider>
}
