import { type ComponentType, lazy, Suspense, useMemo } from 'react'
import { useSearchParams } from 'react-router'
import type { ModuleManifest, SheetDef } from './module.ts'
import { useNav } from './nav.tsx'

// ADD_PARAM opens a module's sheet over the current page (?add=cash): «＋ Добавить» and the
// phone's «＋» link there, so the page underneath stays.
export const ADD_PARAM = 'add'

const loaded = new Map<string, ComponentType<{ onClose: () => void }>>()

function component(key: string, def: SheetDef) {
  let c = loaded.get(key)
  if (!c) {
    c = lazy(def.load)
    loaded.set(key, c)
  }
  return c
}

// CONFIGURE_PARAM opens the hub's «Настроить» drawer (?configure=rules).
export const CONFIGURE_PARAM = 'configure'

// The sheet ?add= names, from the module that declares it, and the «Настроить» drawer of the
// current hub's module; nothing for an unknown key.
export function ModuleSheet({ modules }: { modules: readonly ModuleManifest[] }) {
  const [params, setParams] = useSearchParams()
  const hub = useNav().location?.hub.id
  const key = params.get(ADD_PARAM) ?? ''
  const def = useMemo(() => modules.find((m) => m.sheets?.[key])?.sheets?.[key], [modules, key])
  const configure = params.get(CONFIGURE_PARAM) ?? ''
  const owner = useMemo(
    () => modules.find((m) => m.configure && m.hub === hub)?.configure,
    [modules, hub],
  )
  const closer =
    (param: string, own: readonly string[] = []) =>
    () =>
      setParams(
        (prev) => {
          const next = new URLSearchParams(prev)
          next.delete(param)
          for (const p of own) next.delete(p)
          return next
        },
        { replace: true },
      )
  const Sheet = key && def ? component(`add:${key}`, def) : null
  const Configure = configure && owner ? component(`configure:${hub}`, owner) : null
  return (
    <Suspense fallback={null}>
      {Sheet && def && <Sheet onClose={closer(ADD_PARAM, def.params)} />}
      {Configure && owner && <Configure onClose={closer(CONFIGURE_PARAM, owner.params)} />}
    </Suspense>
  )
}

// configureHref is the current address with ?configure=<part> (other parameters kept).
export function configureHref(pathname: string, search: string, part: string): string {
  const next = new URLSearchParams(search)
  next.set(CONFIGURE_PARAM, part)
  return `${pathname}?${next}`
}

// addHref is the current address with ?add=<key> (other parameters kept).
export function addHref(pathname: string, search: string, key: string): string {
  const next = new URLSearchParams(search)
  next.set(ADD_PARAM, key)
  return `${pathname}?${next}`
}
