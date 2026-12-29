import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { dirname, join, normalize, relative, sep } from 'node:path'

// The module boundary of the web (ADR 0001 §10): a web module, a plugin's or a pack's web folder
// imports the shell (app, ui, i18n, api, gen, components) and itself, never another unit's
// folder, so a build without that unit still compiles. The imports that cross today are listed
// in moduleBoundaries.exemptions.json, which only shrinks (moduleBoundaries.test.ts).

// The folders whose subfolders are units, relative to web/: the core's modules, the plugins' web
// folders (copied there by the build) and the packs' web code.
export const UNIT_ROOTS = ['src/modules', 'src/plugins', 'src/packs']

// The relative specifiers a source imports: import/export … from, a bare import, import(), and
// the module paths of vi.mock and vi.importActual. Lines that are comments are skipped.
export function importSpecifiers(source: string): string[] {
  const code = source
    .split('\n')
    .filter((line) => !/^\s*(\/\/|\*|\/\*)/.test(line))
    .join('\n')
  const patterns = [
    /\bfrom\s*['"]([^'"\n]+)['"]/g,
    /\bimport\s*\(\s*['"]([^'"\n]+)['"]\s*\)/g,
    /(?:^|[;\s])import\s*['"]([^'"\n]+)['"]/g,
    /\bvi\.(?:mock|doMock|importActual)(?:<[^>]*>)?\(\s*['"]([^'"\n]+)['"]/g,
  ]
  const found = new Set<string>()
  for (const re of patterns) {
    for (const m of code.matchAll(re)) {
      const spec = m[1]
      if (spec?.startsWith('.')) found.add(spec)
    }
  }
  return [...found]
}

// The unit a path (relative to web/, '/'-separated) belongs to: '<root>/<id>', undefined for a
// path outside every unit (the shell, the registry next to the modules).
export function unitOf(path: string): string | undefined {
  for (const root of UNIT_ROOTS) {
    if (!path.startsWith(`${root}/`)) continue
    const rest = path.slice(root.length + 1).split('/')
    if (rest.length < 2) return undefined
    return `${root}/${rest[0]}`
  }
  return undefined
}

// A core module's packApi.ts is the port a country pack's web code reaches it through (ADR 0006 §6:
// "a pack imports the tax module only through this file"): an import from src/packs/<id> into
// src/modules/<m>/packApi.ts is a declared dependency, not a crossing, so the exemptions keep only
// what still has to move.
const PACK_PORT = /^src\/modules\/[^/]+\/packApi\.ts$/

// Whether an import of file (relative to web/) into target is a pack's use of a module's port.
export function isPackPort(file: string, target: string): boolean {
  return (unitOf(file)?.startsWith('src/packs/') ?? false) && PACK_PORT.test(target)
}

// A core module's pluginApi.ts is the same for a plugin's web folder (src/plugins/<id>): what the
// plugin's Settings card uses of the module it extends (enablebanking of money, ibkr of invest)
// and of the shell's shared parts that still live in a module (syshealth's link to «Источники»).
// It re-exports, so the module keeps its files where they are.
const PLUGIN_PORT = /^src\/modules\/[^/]+\/pluginApi\.ts$/

// Whether an import of file (relative to web/) into target is a plugin's use of a module's port.
export function isPluginPort(file: string, target: string): boolean {
  return (unitOf(file)?.startsWith('src/plugins/') ?? false) && PLUGIN_PORT.test(target)
}

const SOURCE = /\.tsx?$/

function sources(web: string, root: string): string[] {
  const dir = join(web, root)
  if (!existsSync(dir)) return []
  return readdirSync(dir, { recursive: true, encoding: 'utf8' })
    .filter((f) => SOURCE.test(f) && !f.endsWith('.d.ts'))
    .map((f) => `${root}/${f.split(sep).join('/')}`)
}

// Every import of web (the folder with src/) from one unit's file into another unit: importing
// file -> imported file, both relative to web/, sorted.
export function crossings(web: string): Record<string, string[]> {
  const out: Record<string, string[]> = {}
  for (const root of UNIT_ROOTS) {
    for (const file of sources(web, root)) {
      const from = unitOf(file)
      if (!from) continue
      for (const spec of importSpecifiers(readFileSync(join(web, file), 'utf8'))) {
        const target = relative(web, normalize(join(web, dirname(file), spec)))
          .split(sep)
          .join('/')
        const to = unitOf(target)
        if (!to || to === from || isPackPort(file, target) || isPluginPort(file, target)) continue
        out[file] = [...(out[file] ?? []), target].sort()
      }
    }
  }
  return Object.fromEntries(Object.entries(out).sort(([a], [b]) => a.localeCompare(b)))
}

export interface BoundaryReport {
  // Imports across units that the exemptions do not list.
  unlisted: string[]
  // Listed exemptions no file makes any more: remove them, the list only shrinks.
  stale: string[]
}

// Compares the crossings with the exemptions (importing file -> imported files).
export function compareBoundaries(
  found: Record<string, readonly string[]>,
  exempt: Record<string, readonly string[]>,
): BoundaryReport {
  const pairs = (m: Record<string, readonly string[]>) =>
    new Set(Object.entries(m).flatMap(([from, tos]) => tos.map((to) => `${from} -> ${to}`)))
  const have = pairs(found)
  const allowed = pairs(exempt)
  return {
    unlisted: [...have].filter((p) => !allowed.has(p)).sort(),
    stale: [...allowed].filter((p) => !have.has(p)).sort(),
  }
}

export function exemptionCount(exempt: Record<string, readonly string[]>): number {
  return Object.values(exempt).reduce((n, tos) => n + tos.length, 0)
}
