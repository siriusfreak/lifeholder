import { Navigate, type RouteObject, useLocation } from 'react-router'
import { AppShell } from './AppShell.tsx'
import { RouteError } from './ErrorBoundary.tsx'
import { buildHubs, HUB_INFO, type HubId } from './hubs.ts'
import { LEGACY_PREFIXES, legacyPathname } from './legacy.ts'
import { useMe } from './me.ts'
import type { ModuleManifest } from './module.ts'
import { NotFound } from './NotFound.tsx'
import { useOptionalNav } from './nav.tsx'
import { gated, ModuleGate, moduleEnabled, type UnitGate } from './units.tsx'

// An old address (app/legacy.ts) goes to where its page lives now, with its query, hash and
// navigation state (a document's way back), replacing the old entry in the history.
function LegacyRedirect() {
  const { pathname, search, hash, state } = useLocation()
  const to = legacyPathname(pathname) ?? '/'
  return <Navigate to={{ pathname: to, search, hash }} state={state} replace />
}

// A hub's root (/plan, /papers) opens its first tab, of the enabled modules: it waits for GetMe,
// since a disabled module's tab is not the hub's first (app/units.tsx).
function HubRedirect({ hub, to }: { hub: HubId; to: string }) {
  const { search, hash } = useLocation()
  const me = useMe()
  const first = useOptionalNav()?.allHubs.find((h) => h.id === hub)?.path ?? to
  if (me.isPending) return null
  return <Navigate to={{ pathname: first, search, hash }} replace />
}

// Route handles that mark the redirects (the redirect test follows them).
export const LEGACY = { legacy: true } as const

export function legacyRoutes(): RouteObject[] {
  return LEGACY_PREFIXES.flatMap(([from]) => {
    const path = from.slice(1)
    return [
      { path, element: <LegacyRedirect />, handle: LEGACY },
      { path: `${path}/*`, element: <LegacyRedirect />, handle: LEGACY },
    ]
  })
}

// Hubs whose root is not a page of its own redirect it to their first tab.
export function hubRootRoutes(modules: readonly ModuleManifest[]): RouteObject[] {
  const own = new Set(modules.flatMap((m) => (m.tabs ?? [{ path: m.path }]).map((t) => t.path)))
  return buildHubs(modules).flatMap((hub) => {
    const root = HUB_INFO[hub.id].path
    if (root === '/' || own.has(root) || hub.path === root) return []
    return [
      {
        path: root.slice(1),
        element: <HubRedirect hub={hub.id} to={hub.path} />,
        handle: { hubRoot: hub.path },
      },
    ]
  })
}

type Gate = Pick<ModuleManifest, 'requires'>

type LazyRoute = Extract<NonNullable<RouteObject['lazy']>, (...args: never[]) => unknown>
type Loaded = Awaited<ReturnType<LazyRoute>>

// What a lazy route loads, behind the module's gate.
function gatedLoaded(m: Gate, loaded: Loaded): Loaded {
  const out = { ...loaded }
  if (loaded.Component) out.Component = gated(m, loaded.Component)
  if (loaded.element != null) out.element = <ModuleGate module={m}>{loaded.element}</ModuleGate>
  return out
}

// One route of a module behind its gate (ADR 0001 §10): what it renders goes through ModuleGate,
// and with a gate, a lazy route of a module that is not enabled resolves to «not found» without
// importing its chunk (React Router keeps what lazy answered for the rest of the session; the
// render-time gate still follows GetMe). Module routes use the function form of lazy (the
// registry refuses the object form, which this does not wrap).
function gateRoute(m: Gate, r: RouteObject, gate: UnitGate | undefined): RouteObject {
  const out: RouteObject = { ...r }
  if (r.Component) out.Component = gated(m, r.Component)
  if (r.element != null) out.element = <ModuleGate module={m}>{r.element}</ModuleGate>
  if (typeof r.lazy === 'function') {
    const load = r.lazy
    out.lazy = async () => {
      if (gate && !moduleEnabled(m, await gate.units())) return { Component: NotFound }
      return gatedLoaded(m, await load())
    }
  }
  if (r.children) (out as { children?: RouteObject[] }).children = gateRoutes(m, r.children, gate)
  return out
}

// A module's routes behind its gate.
export function gateRoutes(
  m: Gate,
  routes: readonly RouteObject[],
  gate?: UnitGate,
): RouteObject[] {
  return routes.map((r) => gateRoute(m, r, gate))
}

export interface BuildRoutesOptions {
  // Asks which server units are enabled before a module route's chunk loads (main.tsx). Without
  // one (the tests), every route loads and only the render-time gate decides.
  gate?: UnitGate
}

// One layout route (the shell) whose pathless child carries the errorElement, so a crashing module
// page shows the fallback inside the shell instead of replacing the whole app. Old addresses
// redirect; a module route always wins over a redirect of the same path (React Router ranks a
// static segment over a splat). Every module's routes are there, behind its gate.
export function buildRoutes(
  modules: readonly ModuleManifest[],
  options: BuildRoutesOptions = {},
): RouteObject[] {
  return [
    {
      path: '/',
      element: <AppShell modules={modules} />,
      errorElement: <RouteError />,
      // Shown while the first lazy page chunk loads (React Router warns without one).
      hydrateFallbackElement: <div className="empty" aria-busy="true" />,
      children: [
        {
          errorElement: <RouteError />,
          children: [
            ...modules.flatMap((m) => gateRoutes(m, m.routes, options.gate)),
            ...hubRootRoutes(modules),
            ...legacyRoutes(),
            { path: '*', element: <NotFound /> },
          ],
        },
      ],
    },
  ]
}
