import { readFileSync } from 'node:fs'
import type { QueryKey } from '@tanstack/react-query'
import { describe, expect, it } from 'vitest'
import { modules } from '../modules/registry.ts'

// Live updates invalidate by key prefix: a server event kind maps to the prefixes a module lists in
// its manifest's eventKinds (api/events.ts). That only reaches a query whose key starts with one
// of those prefixes, so keys are built by the modules' key factories (xxxKeys in each api.ts, or a
// single xxxKey / xxxQueryKey export) and never written inline, and every factory key starts with
// a prefix some manifest routes.

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')
const loaders = import.meta.glob<Record<string, unknown>>([
  '../**/*.{ts,tsx}',
  '!../**/*.test.{ts,tsx}',
  '!../api/gen/**',
])
const sourceFiles = Object.keys(loaders)

// Key prefixes no event routes on purpose: these queries refetch on mount and window focus only.
const UNROUTED = new Map<string, string>([
  ['invest-preview', 'modules/invest: the preview of a broker file, nothing stored'],
])

function routedPrefixes(): Set<string> {
  const out = new Set<string>()
  for (const m of modules)
    for (const keys of Object.values(m.eventKinds)) for (const k of keys) out.add(String(k[0]))
  return out
}

// A stand-in for any factory argument: property reads give undefined, so `f.status ?? ''` works.
const anyArg: unknown = new Proxy({}, { get: () => undefined })

// A query key's export is a factory object (xxxKeys), a key (xxxQueryKey) or a key builder
// (xxxKey, e.g. meQueryKey); every one of them is evaluated.
const keyExport = /export const (\w+(?:Keys|Key)) = /g

async function factoryKeys(): Promise<{ where: string; key: QueryKey }[]> {
  const out: { where: string; key: QueryKey }[] = []
  const call = (f: unknown) => (typeof f === 'function' ? f(anyArg, anyArg, anyArg, anyArg) : f)
  for (const path of sourceFiles) {
    const names = [...read(path).matchAll(keyExport)].map((m) => m[1] ?? '')
    if (names.length === 0) continue
    const mod = await (loaders[path] as () => Promise<Record<string, unknown>>)()
    for (const name of names) {
      const value = mod[name]
      if (name.endsWith('Key')) {
        out.push({ where: name, key: call(value) as QueryKey })
        continue
      }
      if (typeof value !== 'object' || value === null) continue
      for (const [k, entry] of Object.entries(value)) {
        out.push({ where: `${name}.${k}`, key: call(entry) as QueryKey })
      }
    }
  }
  return out
}

describe('query keys', () => {
  it('are never written inline as an array literal', () => {
    const bad: string[] = []
    for (const path of sourceFiles) {
      const src = read(path)
      for (const m of src.matchAll(/queryKey:\s*\[|QueryData\(\s*\[/g)) {
        const line = src.slice(0, m.index).split('\n').length
        bad.push(`${path.replace('../', 'src/')}:${line}`)
      }
    }
    expect(bad, 'use (or add) an entry in the module key factory').toEqual([])
  })

  it('from every factory start with a prefix the manifests route events to', async () => {
    const routed = routedPrefixes()
    const keys = await factoryKeys()
    // The REST factories left after the pages moved to RPC (stage 8 took the Система ones and
    // Money's REST-shaped ones).
    expect(keys.length).toBeGreaterThan(25)
    const bad = keys
      .filter(({ key }) => {
        const head = Array.isArray(key) ? key[0] : undefined
        return typeof head !== 'string' || !(routed.has(head) || UNROUTED.has(head))
      })
      .map(({ where, key }) => `${where} -> ${JSON.stringify(key)}`)
    expect(bad).toEqual([])
  })

  it('keep no stale unrouted entries', async () => {
    const routed = routedPrefixes()
    const heads = new Set((await factoryKeys()).map(({ key }) => String(key[0])))
    for (const prefix of UNROUTED.keys()) {
      expect(routed.has(prefix), `${prefix} is routed now`).toBe(false)
      expect(heads.has(prefix), `no factory key starts with ${prefix}`).toBe(true)
    }
  })
})
