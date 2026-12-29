import { GROUPS, HUBS, isHub } from '../app/hubs.ts'
import {
  type ModuleManifest,
  moduleTabs,
  type PluginManifest,
  SETTINGS_SLOT_SECTIONS,
  type SettingsSlotDef,
} from '../app/module.ts'

type ManifestModule = { default: ModuleManifest }
type PluginModule = { default: ModuleManifest | PluginManifest }

// A unit id (ADR 0001 §1): the server module, pack or plugin a web module requires.
const UNIT_ID = /^[a-z][a-z0-9]*$/

// Where the manifests of plugins and packs are found: web/src/plugins/<id> (the build copies a
// plugin's web folder there, ADR 0001 §10, ADR 0010 §1) and web/src/packs/<id> (a pack's web code,
// ADR 0004 §10). Their keys in the globs below start with one of these.
const UNIT_FOLDERS = ['../plugins/', '../packs/']

// Validates and orders manifests (by hub, then order); throws at startup on duplicates, so a
// copy-pasted module cannot silently shadow another one's routes, tabs, Settings cards or job
// names, on an unknown hub, group or Settings section, and on a plugin's or pack's module that
// requires no unit (it would show where its unit is disabled). found is keyed by the manifest's
// path, as import.meta.glob answers.
export function collectModules(found: Record<string, ManifestModule>): ModuleManifest[] {
  const seenIds = new Set<string>()
  const seenPaths = new Set<string>()
  const seenTabs = new Set<string>()
  const seenHealth = new Map<string, string>()
  const list = Object.entries(found).map(([path, m]) => {
    const unit = UNIT_FOLDERS.some((f) => path.startsWith(f))
    if (unit && !m.default.requires?.length)
      throw new Error(`module "${m.default.id}" (${path}) requires no unit`)
    return m.default
  })
  for (const m of list) {
    if (seenIds.has(m.id)) throw new Error(`duplicate module id "${m.id}"`)
    if (seenPaths.has(m.path)) throw new Error(`duplicate module path "${m.path}"`)
    if (!isHub(m.hub)) throw new Error(`module "${m.id}" has unknown hub "${m.hub}"`)
    for (const u of m.requires ?? [])
      if (!UNIT_ID.test(u)) throw new Error(`module "${m.id}" requires bad unit id "${u}"`)
    // The routes' gate (app/routes.tsx) wraps the function form of lazy only.
    const routes = [...m.routes]
    for (let r = routes.pop(); r; r = routes.pop()) {
      if (r.lazy && typeof r.lazy !== 'function')
        throw new Error(`module "${m.id}" has a route with lazy as an object: use a function`)
      routes.push(...(r.children ?? []))
    }
    for (const tab of moduleTabs(m)) {
      if (tab.hub !== undefined && !isHub(tab.hub))
        throw new Error(`tab "${m.id}:${tab.id}" has unknown hub "${tab.hub}"`)
      if (tab.group !== undefined && !(GROUPS as readonly string[]).includes(tab.group))
        throw new Error(`tab "${m.id}:${tab.id}" has unknown group "${tab.group}"`)
      if (seenTabs.has(tab.path)) throw new Error(`duplicate tab path "${tab.path}"`)
      seenTabs.add(tab.path)
    }
    checkSettings(m.id, m.settings)
    for (const key of Object.keys(m.health?.ru ?? {})) {
      if (!/^(area|job)\.[a-z][a-z0-9_.]*$/.test(key))
        throw new Error(`module "${m.id}" has bad health label "${key}"`)
      const owner = seenHealth.get(key)
      if (owner) throw new Error(`health label "${key}" of "${m.id}" is "${owner}"'s already`)
      seenHealth.set(key, m.id)
    }
    seenIds.add(m.id)
    seenPaths.add(m.path)
  }
  return list.sort(
    (a, b) =>
      HUBS.indexOf(a.hub) - HUBS.indexOf(b.hub) || a.order - b.order || a.id.localeCompare(b.id),
  )
}

// A unit's Settings cards: known sections, no id twice.
function checkSettings(id: string, settings: readonly SettingsSlotDef[] | undefined) {
  const slots = new Set<string>()
  for (const slot of settings ?? []) {
    if (!(SETTINGS_SLOT_SECTIONS as readonly string[]).includes(slot.section))
      throw new Error(`settings card "${id}:${slot.id}" has unknown section "${slot.section}"`)
    if (slots.has(slot.id)) throw new Error(`duplicate settings card "${id}:${slot.id}"`)
    slots.add(slot.id)
  }
}

// Whether a plugin's manifest is a module (pages, routes) or only its Settings cards.
function isModule(m: ModuleManifest | PluginManifest): m is ModuleManifest {
  return 'routes' in m
}

// Splits the manifests found in web/src/plugins/<id> into the modules among them (a plugin with
// pages) and the plugins that bring only Settings cards (PluginManifest).
export function splitPlugins(found: Record<string, PluginModule>): {
  modules: Record<string, ManifestModule>
  plugins: Record<string, { default: PluginManifest }>
} {
  const modules: Record<string, ManifestModule> = {}
  const plugins: Record<string, { default: PluginManifest }> = {}
  for (const [path, m] of Object.entries(found)) {
    const d = m.default
    if (isModule(d)) modules[path] = { default: d }
    else plugins[path] = { default: d }
  }
  return { modules, plugins }
}

// Validates the plugins' manifests that bring only Settings cards, in id order; throws at startup
// on an id that a module or another plugin has, on requires that leave out the plugin's own id (its
// cards would show where the plugin is off) or name a bad unit id, and on bad cards. found is keyed
// by the manifest's path, as import.meta.glob answers.
export function collectPlugins(
  found: Record<string, { default: PluginManifest }>,
  moduleIds: Iterable<string> = [],
): PluginManifest[] {
  const seen = new Set<string>(moduleIds)
  const list = Object.entries(found).map(([path, m]) => {
    const p = m.default
    if (!UNIT_ID.test(p.id)) throw new Error(`plugin "${p.id}" (${path}) has a bad id`)
    if (seen.has(p.id)) throw new Error(`duplicate module id "${p.id}"`)
    seen.add(p.id)
    if (!p.requires.includes(p.id))
      throw new Error(`plugin "${p.id}" (${path}) does not require its own unit`)
    for (const u of p.requires)
      if (!UNIT_ID.test(u)) throw new Error(`plugin "${p.id}" requires bad unit id "${u}"`)
    checkSettings(p.id, p.settings)
    return p
  })
  return list.sort((a, b) => a.id.localeCompare(b.id))
}

// Static globs (ADR 0001 §10): the core's modules, and the manifests of the plugins and packs in
// web/src/plugins/<id> (copied there from plugins/<id>/web by the build: a module, or a plugin's
// Settings cards alone), web/src/packs/<id> and, for a pack's own modules, web/src/packs/<id>/<m>
// (the German pack's pension and health since K12; its tax cards are a pack.ts, not a manifest).
const inPlugins = splitPlugins(
  import.meta.glob<PluginModule>('../plugins/*/index.ts', { eager: true }),
)

export const modules: readonly ModuleManifest[] = collectModules({
  ...import.meta.glob<ManifestModule>('./*/index.ts', { eager: true }),
  ...inPlugins.modules,
  ...import.meta.glob<ManifestModule>('../packs/*/index.ts', { eager: true }),
  ...import.meta.glob<ManifestModule>('../packs/*/*/index.ts', { eager: true }),
})

// The plugins that bring only Settings cards (enablebanking's banks, ibkr's brokers …).
export const plugins: readonly PluginManifest[] = collectPlugins(
  inPlugins.plugins,
  modules.map((m) => m.id),
)
