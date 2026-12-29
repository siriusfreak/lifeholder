import type { Transport } from '@connectrpc/connect'
import { createQueryOptions } from '@connectrpc/connect-query'
import type { QueryClient } from '@tanstack/react-query'
import { type ComponentType, type ReactNode, useMemo } from 'react'
import { IdentityService } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { type Me, useMe } from './me.ts'
import type { ModuleManifest } from './module.ts'
import { NotFound } from './NotFound.tsx'

// Render-time gating of web modules (ADR 0001 §6, §10). The browser router is built before the
// first API call, so every module's routes are in it; what the server leaves out is decided once
// GetMe answers: its enabled_modules and packs are the server units (modules, plugins, packs) this
// installation runs for the household. A module whose `requires` are not all among them has no
// navigation entry, no Settings card, no sheet, and its routes answer «not found» without
// fetching the page's chunk. The server enforces the same (its RPC services answer unknown
// service), so this is the courtesy that hides what would only fail.

// The units GetMe says are enabled (its enabled_modules, plugins among them, and its packs),
// undefined while that is not known: before it answers, when it failed, or from a server that
// lists no module (every server since optional modules lists identity at least, a test profile may
// list nothing). Not knowing hides nothing.
export function enabledUnits(me: Me | undefined): ReadonlySet<string> | undefined {
  const list = me?.enabledModules
  return list && list.length > 0 ? new Set([...list, ...(me?.packs ?? [])]) : undefined
}

// Whether the module may show: every unit it requires is enabled, or the set is not known.
export function moduleEnabled(
  m: Pick<ModuleManifest, 'requires'>,
  units: ReadonlySet<string> | undefined,
): boolean {
  return !units || !m.requires || m.requires.every((u) => units.has(u))
}

// The enabled ones of modules, in their order (all of them while the set is not known).
export function enabledModules<M extends Pick<ModuleManifest, 'requires'>>(
  modules: readonly M[],
  units: ReadonlySet<string> | undefined,
): readonly M[] {
  return units ? modules.filter((m) => moduleEnabled(m, units)) : modules
}

// The enabled ones of modules (or of the plugins' manifests, app/module.ts PluginManifest) for
// the signed-in member; the same array until the set changes, so the shell's memoised navigation
// is not rebuilt by every refetch of GetMe.
export function useEnabledModules<M extends Pick<ModuleManifest, 'requires'>>(
  modules: readonly M[],
): readonly M[] {
  const units = enabledUnits(useMe().data)
  const key = units ? [...units].sort().join(',') : ''
  // biome-ignore lint/correctness/useExhaustiveDependencies: units is read through its key
  return useMemo(() => enabledModules(modules, units), [modules, key])
}

// A module page, or «not found» when the module is not enabled.
export function ModuleGate({
  module,
  children,
}: {
  module: Pick<ModuleManifest, 'requires'>
  children: ReactNode
}) {
  const units = enabledUnits(useMe().data)
  return moduleEnabled(module, units) ? children : <NotFound />
}

// Asks, before a module route's chunk is fetched, which units are enabled (main.tsx passes one to
// buildRoutes). Undefined: not known, the route loads.
export interface UnitGate {
  units(): Promise<ReadonlySet<string> | undefined>
}

// The gate over the app's own GetMe query: the answer a page already has, else the one request
// the shell would make anyway (same query key, so useMe finds it in the cache). A failed GetMe
// loads the page, which shows its own error or signs the person in again.
export function queryUnitGate(queryClient: QueryClient, transport: Transport): UnitGate {
  const options = createQueryOptions(IdentityService.method.getMe, {}, { transport })
  return {
    async units() {
      try {
        return enabledUnits((await queryClient.ensureQueryData(options)).me)
      } catch {
        return undefined
      }
    },
  }
}

// biome-ignore lint/suspicious/noExplicitAny: a cache over components of any props
type AnyComponent = ComponentType<any>
const gatedOnce = new WeakMap<object, WeakMap<AnyComponent, AnyComponent>>()

// A component of the module behind its gate. One wrapper per module and component: two routes
// that render the same page (tax's /:year/:view and /:year/:view/:section) keep rendering the same
// component type, so moving between them keeps the page mounted, as it did without the gate.
export function gated<P extends object>(
  module: Pick<ModuleManifest, 'requires'>,
  Component: ComponentType<P>,
): ComponentType<P> {
  let byComponent = gatedOnce.get(module)
  if (!byComponent) {
    byComponent = new WeakMap()
    gatedOnce.set(module, byComponent)
  }
  const known = byComponent.get(Component)
  if (known) return known
  const Gated = (props: P) => (
    <ModuleGate module={module}>
      <Component {...props} />
    </ModuleGate>
  )
  Gated.displayName = `Gated(${Component.displayName ?? Component.name})`
  byComponent.set(Component, Gated)
  return Gated
}
