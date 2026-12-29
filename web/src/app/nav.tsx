import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'
import { useLocation } from 'react-router'
import { buildHubs, type Hub, type Location, locate, type NavCountValue } from './hubs.ts'
import { useMe } from './me.ts'
import type { ModuleManifest, ScopeMode } from './module.ts'
import { toggled, UNHIDEABLE, useShellPrefs } from './prefs.ts'

// Navigation state shared by the sidebar, the hub tabs, the header, the phone bottom bar and its
// «Ещё» sheet: the hubs (app/hubs.ts) built from the visible modules, where the current page is,
// the counters of every module (each manifest hook runs once, here), and the member's own pinned
// «Избранное» and hidden modules (stored on the server per member, app/prefs.ts). Until a member
// saves them once, the favorites this browser remembered (FAVORITES_KEY) stand in and are carried
// over on the first change. Favorites are module ids, so they follow a module to its new address.

export const FAVORITES_KEY = 'lh.nav.favorites'

function readList(key: string): string[] {
  try {
    const raw = localStorage.getItem(key)
    const v: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}

interface NavValue {
  // The modules the server enables for the household (AppShell, app/units.tsx): a module it
  // leaves out has no tab, crumbs, ⌘K entry, counter, sheet or Settings card.
  modules: readonly ModuleManifest[]
  // The hubs of the visible modules (sidebar, tabs, sheet).
  hubs: readonly Hub[]
  // The hubs of every enabled module: a hidden module's page still has its place and crumbs, and
  // ⌘K still goes there.
  allHubs: readonly Hub[]
  location: Location | undefined
  // What the header offers for the current page's data (app/module.ts ScopeMode).
  scopeMode: ScopeMode
  counts: Readonly<Record<string, NavCountValue>>
  favorites: readonly ModuleManifest[]
  isFavorite(id: string): boolean
  toggleFavorite(id: string): void
  // Modules the member hid from the hub tabs and the sheet (links and ⌘K still work).
  isHidden(id: string): boolean
  toggleHidden(id: string): void
  // The saved preferences were read: the controls that change them are enabled only then.
  prefsReady: boolean
  sheetOpen: boolean
  setSheetOpen(open: boolean): void
  setScopeOverride(mode: ScopeMode | null): void
}

const NavContext = createContext<NavValue | null>(null)

export function useNav(): NavValue {
  const v = useContext(NavContext)
  if (!v) throw new Error('useNav outside NavProvider')
  return v
}

// A page whose sections differ in whose data they show (Inbox: the private mail lists, the
// shareable parcels and receipts) tells the header while it is mounted; the manifest's mode
// applies again when it leaves.
export function usePageScopeMode(mode: ScopeMode) {
  const set = useContext(NavContext)?.setScopeOverride
  useEffect(() => {
    set?.(mode)
    return () => set?.(null)
  }, [set, mode])
}

// The navigation for code that may render outside the shell (the ⌘K palette in tests): none there.
export function useOptionalNav(): NavValue | null {
  return useContext(NavContext)
}

export function NavProvider({
  modules,
  children,
}: {
  modules: readonly ModuleManifest[]
  children: ReactNode
}) {
  const me = useMe()
  const user = me.data?.id ?? 'anon'
  const legacyFavorites = useMemo(() => readList(`${FAVORITES_KEY}.${user}`), [user])
  const shell = useShellPrefs()
  const favoriteIds = shell.prefs.saved ? shell.prefs.pinned : legacyFavorites
  const hiddenIds = shell.prefs.hidden
  const [counts, setCounts] = useState<Record<string, NavCountValue>>({})
  const [sheetOpen, setSheetOpen] = useState(false)
  const [scopeOverride, setScopeOverride] = useState<ScopeMode | null>(null)
  const { pathname } = useLocation()
  const hubs = useMemo(
    () => buildHubs(modules.filter((m) => !hiddenIds.includes(m.id))),
    [modules, hiddenIds],
  )
  const allHubs = useMemo(() => buildHubs(modules), [modules])
  const location = useMemo(() => locate(allHubs, pathname), [allHubs, pathname])

  // Navigating closes the phone sheet.
  // biome-ignore lint/correctness/useExhaustiveDependencies: runs on navigation only
  useEffect(() => setSheetOpen(false), [pathname])

  const report = useCallback((id: string, n: NavCountValue) => {
    setCounts((c) => (c[id] === n ? c : { ...c, [id]: n }))
  }, [])

  const { save } = shell
  const value = useMemo<NavValue>(() => {
    const byId = new Map(modules.map((m) => [m.id, m]))
    return {
      modules,
      hubs,
      allHubs,
      location,
      scopeMode: scopeOverride ?? location?.leaf.scope ?? 'household',
      counts,
      favorites: favoriteIds.flatMap((id) => byId.get(id) ?? []),
      isFavorite: (id) => favoriteIds.includes(id),
      toggleFavorite: (id) =>
        save({
          pinned: toggled(favoriteIds, id),
          hidden: hiddenIds.filter((x) => x !== id),
        }),
      isHidden: (id) => hiddenIds.includes(id),
      toggleHidden: (id) => {
        if (UNHIDEABLE.includes(id)) return
        const hidden = toggled(hiddenIds, id)
        save({ pinned: favoriteIds.filter((x) => !hidden.includes(x)), hidden })
      },
      prefsReady: shell.loaded,
      sheetOpen,
      setSheetOpen,
      setScopeOverride,
    }
  }, [
    modules,
    hubs,
    allHubs,
    location,
    counts,
    favoriteIds,
    hiddenIds,
    save,
    shell.loaded,
    sheetOpen,
    scopeOverride,
  ])

  return (
    <NavContext.Provider value={value}>
      {modules.map(
        (m) =>
          m.useNavCount && <CountProbe key={m.id} id={m.id} use={m.useNavCount} report={report} />,
      )}
      {children}
    </NavContext.Provider>
  )
}

// Runs one manifest counter hook and reports its value; renders nothing.
function CountProbe({
  id,
  use,
  report,
}: {
  id: string
  use: () => NavCountValue
  report: (id: string, n: NavCountValue) => void
}) {
  const n = use()
  useEffect(() => report(id, n), [id, n, report])
  return null
}
