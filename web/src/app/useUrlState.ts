import { useCallback, useMemo } from 'react'
import { useSearchParams } from 'react-router'
import { formatOpen, type OpenRef, parseOpen } from './links.ts'

// Typed search parameters (owner decision fe-routing: react-router with our own useUrlState, one
// schema per page). A schema maps each parameter to how it reads and writes; a value equal to its
// default is left out of the URL, so links stay short and a default can change later. Reading
// never throws: a hand-edited or stale URL falls back to the default.
//
//   const schema = { q: param.string({ max: 100 }), page: param.int({ min: 1, fallback: 1 }) }
//   const [s, set] = useUrlState(schema)   // s.q: string, s.page: number
//   set({ page: 2 })                       // other parameters (?scope=, …) are kept

export interface Param<T> {
  parse(raw: string | null): T
  // The URL text of a value, null to leave the parameter out.
  format(value: T): string | null
}

export type Schema = Readonly<Record<string, Param<unknown>>>
export type StateOf<S extends Schema> = { [K in keyof S]: S[K] extends Param<infer T> ? T : never }

function clip(raw: string, max: number | undefined): string {
  return max === undefined ? raw : raw.slice(0, max)
}

export const param = {
  string(opts: { fallback?: string; max?: number } = {}): Param<string> {
    const fallback = opts.fallback ?? ''
    return {
      parse: (raw) => (raw === null || raw === '' ? fallback : clip(raw, opts.max)),
      format: (v) => (v === fallback || v === '' ? null : clip(v, opts.max)),
    }
  },
  // A value from a fixed list; anything else reads as the fallback.
  oneOf<const V extends string>(values: readonly V[], fallback: V): Param<V> {
    return {
      parse: (raw) => ((values as readonly string[]).includes(raw ?? '') ? (raw as V) : fallback),
      format: (v) => (v === fallback ? null : v),
    }
  },
  // A value from a fixed list, or nothing.
  optionalOneOf<const V extends string>(values: readonly V[]): Param<V | undefined> {
    return {
      parse: (raw) => ((values as readonly string[]).includes(raw ?? '') ? (raw as V) : undefined),
      format: (v) => v ?? null,
    }
  },
  int(opts: { fallback: number; min?: number; max?: number }): Param<number> {
    return {
      parse: (raw) => {
        if (raw === null || !/^-?\d{1,15}$/.test(raw)) return opts.fallback
        const n = Number(raw)
        if (opts.min !== undefined && n < opts.min) return opts.fallback
        if (opts.max !== undefined && n > opts.max) return opts.fallback
        return n
      },
      format: (v) => (v === opts.fallback ? null : String(v)),
    }
  },
  // ?x=1 for true, absent for false.
  flag(): Param<boolean> {
    return { parse: (raw) => raw === '1', format: (v) => (v ? '1' : null) }
  },
  // The record to open (?open=<kind>:<id>, app/links.ts).
  open(): Param<OpenRef | null> {
    return { parse: parseOpen, format: (v) => (v ? formatOpen(v) : null) }
  },
}

export function readState<S extends Schema>(schema: S, params: URLSearchParams): StateOf<S> {
  const out: Record<string, unknown> = {}
  for (const [name, p] of Object.entries(schema)) out[name] = p.parse(params.get(name))
  return out as StateOf<S>
}

// The parameters after a change: the named ones rewritten, every other one (?scope=) kept.
export function writeState<S extends Schema>(
  schema: S,
  params: URLSearchParams,
  patch: Partial<StateOf<S>>,
): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const [name, value] of Object.entries(patch)) {
    const p = schema[name]
    if (!p) continue
    const text = p.format(value)
    if (text === null) next.delete(name)
    else next.set(name, text)
  }
  return next
}

export function useUrlState<S extends Schema>(
  schema: S,
): [StateOf<S>, (patch: Partial<StateOf<S>>, opts?: { replace?: boolean }) => void] {
  const [params, setParams] = useSearchParams()
  const state = useMemo(() => readState(schema, params), [schema, params])
  const set = useCallback(
    (patch: Partial<StateOf<S>>, opts: { replace?: boolean } = {}) =>
      setParams((prev) => writeState(schema, prev, patch), { replace: opts.replace ?? false }),
    [schema, setParams],
  )
  return [state, set]
}
