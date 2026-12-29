import { defineMessages, type Locale, translate } from '../i18n/messages.ts'
import type { IconName } from '../ui/icons.tsx'
import { type ModuleManifest, moduleTabs, type ScopeMode, type TabDef } from './module.ts'

// The information architecture of PLAN §2.2: seven hubs in the sidebar and «Система» under them.
// A hub is a set of tabs (routes); each module manifest names its hub and contributes its tabs,
// so the shell only knows the hubs, their order and the few groups that join tabs of several
// modules under one label.
export const HUBS = [
  'home',
  'inbox',
  'money',
  'plan',
  'obligations',
  'papers',
  'assistant',
  'system',
] as const
export type HubId = (typeof HUBS)[number]

export function isHub(id: string): id is HubId {
  return (HUBS as readonly string[]).includes(id)
}

export const HUB_INFO: Readonly<Record<HubId, { path: string; icon: IconName }>> = {
  home: { path: '/', icon: 'home' },
  inbox: { path: '/inbox', icon: 'inbox' },
  money: { path: '/money', icon: 'wallet' },
  plan: { path: '/plan', icon: 'plan' },
  obligations: { path: '/obligations', icon: 'repeat' },
  papers: { path: '/papers', icon: 'file' },
  assistant: { path: '/assistant', icon: 'spark' },
  system: { path: '/system', icon: 'gear' },
}

// Tabs of several modules shown as one, its members a second row of sections.
export const GROUPS = ['review', 'accounts', 'analysis', 'work', 'data'] as const
export type GroupId = (typeof GROUPS)[number]

export const hubMessages = defineMessages({
  en: {
    'hub.home': 'Home',
    'hub.inbox': 'Inbox',
    'hub.money': 'Money',
    'hub.plan': 'Plan & capital',
    'hub.obligations': 'Obligations',
    'hub.papers': 'Papers & cases',
    'hub.assistant': 'Assistant',
    'hub.system': 'System',
    'group.review': 'To review',
    'group.accounts': 'Accounts',
    'group.analysis': 'Analysis',
    'group.work': 'Tasks & deadlines',
    'group.data': 'Export & retention',
  },
  // Every locale in the main bundle: the shell shows these before any page loads.
  eager: import.meta.glob('./hubs.[a-z][a-z].ts', { eager: true, import: 'default' }),
})

export function hubLabel(id: HubId, locale: Locale): string {
  return translate(hubMessages, locale, `hub.${id}`)
}

export function moduleLabel(m: ModuleManifest, locale: Locale): string {
  return translate(m.messages, locale, m.navLabelKey)
}

export type NavCountValue = number | string | undefined

// One tab of a module in its hub.
export interface LeafTab {
  key: string
  module: ModuleManifest
  def: TabDef
  path: string
  end: boolean
  also: readonly string[]
  order: number
  scope: ScopeMode
}

// A tab of the hub bar: one module tab, or a group of them (its sections).
export interface HubTab {
  key: string
  group?: GroupId
  // The tab's link: its own path, or its first section's.
  path: string
  leaves: readonly LeafTab[]
  order: number
}

export interface Hub {
  id: HubId
  // The first tab's path: where the sidebar item goes (the hub's root redirects there too).
  path: string
  icon: IconName
  tabs: readonly HubTab[]
  // Pages that configure the hub (money's rules and saved views): its «Настроить» menu.
  settings: readonly LeafTab[]
}

export function leafLabel(leaf: LeafTab, locale: Locale): string {
  return translate(leaf.module.messages, locale, leaf.def.labelKey)
}

export function tabLabel(tab: HubTab, locale: Locale): string {
  if (tab.group) return translate(hubMessages, locale, `group.${tab.group}`)
  const leaf = tab.leaves[0]
  return leaf ? leafLabel(leaf, locale) : ''
}

const byOrder = <T extends { order: number; key: string }>(a: T, b: T) =>
  a.order - b.order || a.key.localeCompare(b.key)

// The hubs with the tabs of the visible modules, in HUBS order; a hub without any tab is left
// out (Settings cannot be hidden, so «Система» always stays).
export function buildHubs(modules: readonly ModuleManifest[]): Hub[] {
  const leaves = new Map<HubId, LeafTab[]>()
  for (const m of modules) {
    for (const def of moduleTabs(m)) {
      const hub = def.hub ?? m.hub
      const leaf: LeafTab = {
        key: `${m.id}:${def.id}`,
        module: m,
        def,
        path: def.path,
        end: def.end ?? false,
        also: def.also ?? [],
        order: def.order ?? m.order,
        scope: def.scope ?? m.scope,
      }
      leaves.set(hub, [...(leaves.get(hub) ?? []), leaf])
    }
  }
  const out: Hub[] = []
  for (const id of HUBS) {
    const all = (leaves.get(id) ?? []).sort(byOrder)
    const list = all.filter((l) => !l.def.settings)
    if (list.length === 0) continue
    const tabs: HubTab[] = []
    const groups = new Map<GroupId, LeafTab[]>()
    for (const leaf of list) {
      const g = leaf.def.group
      if (!g) {
        tabs.push({ key: leaf.key, path: leaf.path, leaves: [leaf], order: leaf.order })
        continue
      }
      const members = groups.get(g)
      if (members) members.push(leaf)
      else {
        const first = [leaf]
        groups.set(g, first)
        tabs.push({
          key: `group:${g}`,
          group: g,
          path: leaf.path,
          leaves: first,
          order: leaf.order,
        })
      }
    }
    tabs.sort(byOrder)
    out.push({
      id,
      path: tabs[0]?.path ?? HUB_INFO[id].path,
      icon: HUB_INFO[id].icon,
      tabs,
      settings: all.filter((l) => l.def.settings),
    })
  }
  return out
}

function segmentPrefix(prefix: string, pathname: string): boolean {
  if (prefix === '/') return pathname === '/'
  return pathname === prefix || pathname.startsWith(`${prefix}/`)
}

// How well a leaf tab owns a pathname: the length of the longest path of it that matches, -1
// when none does.
function leafScore(leaf: LeafTab, pathname: string): number {
  let best = -1
  const own = leaf.end ? pathname === leaf.path : segmentPrefix(leaf.path, pathname)
  if (own) best = leaf.path.length
  for (const p of leaf.also) if (segmentPrefix(p, pathname)) best = Math.max(best, p.length)
  return best
}

export interface Location {
  hub: Hub
  // Absent on a page of the hub's «Настроить» menu.
  tab?: HubTab
  leaf: LeafTab
}

// Where a pathname is: the hub, tab and section whose path owns it (the longest match).
export function locate(hubs: readonly Hub[], pathname: string): Location | undefined {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname
  let best: Location | undefined
  let score = -1
  for (const hub of hubs) {
    for (const tab of hub.tabs) {
      for (const leaf of tab.leaves) {
        const s = leafScore(leaf, path)
        if (s > score) {
          score = s
          best = { hub, tab, leaf }
        }
      }
    }
    for (const leaf of hub.settings) {
      const s = leafScore(leaf, path)
      if (s > score) {
        score = s
        best = { hub, leaf }
      }
    }
  }
  return best
}

// What a collapsed group, a hub or the «Ещё» badge shows: the sum of its items' counters. A
// string counter such as "50+" is a lower bound, so the sum is one too.
export function rollupCount(values: readonly NavCountValue[]): NavCountValue {
  let sum = 0
  let lowerBound = false
  for (const v of values) {
    if (v === undefined || v === 0 || v === '') continue
    if (typeof v === 'number') sum += v
    else {
      const n = Number.parseInt(v, 10)
      if (Number.isFinite(n)) sum += n
      if (!/^\d+$/.test(v)) lowerBound = true
    }
  }
  if (sum === 0) return undefined
  return lowerBound ? `${sum}+` : sum
}

// A leaf's counter: its module's, on the tab that shows it.
export function leafCount(
  leaf: LeafTab,
  counts: Readonly<Record<string, NavCountValue>>,
): NavCountValue {
  return leaf.def.count ? counts[leaf.module.id] : undefined
}

export function tabCount(
  tab: HubTab,
  counts: Readonly<Record<string, NavCountValue>>,
): NavCountValue {
  return rollupCount(tab.leaves.map((l) => leafCount(l, counts)))
}

// The hub's badge: its tabs' counts, but for those whose rows another tab already counts.
export function hubCount(hub: Hub, counts: Readonly<Record<string, NavCountValue>>): NavCountValue {
  return rollupCount(
    hub.tabs
      .flatMap((t) => t.leaves.filter((l) => l.def.rollup !== false))
      .map((l) => leafCount(l, counts)),
  )
}

// Bottom-bar destinations on phones (PLAN §2.5): Главная · Входящие · ＋ · Деньги · Ещё.
export const PRIMARY_MOBILE: readonly HubId[] = ['home', 'inbox', 'money']

// Subsequence match with a bonus for word starts and contiguous runs; -1 when the query does not
// match. Used by the ⌘K palette to jump to a tab by a few typed letters.
export function fuzzyScore(query: string, text: string): number {
  const q = query.trim().toLocaleLowerCase()
  const s = text.toLocaleLowerCase()
  if (!q) return 0
  if (s.startsWith(q)) return 1000 - s.length
  const at = s.indexOf(q)
  if (at >= 0) return 500 - at
  let score = 0
  let i = 0
  let prev = -2
  for (const ch of q) {
    if (ch === ' ') continue
    const j = s.indexOf(ch, i)
    if (j < 0) return -1
    score += j === prev + 1 ? 3 : 1
    if (j === 0 || s[j - 1] === ' ') score += 2
    prev = j
    i = j + 1
  }
  return score
}

export interface Destination {
  hub: Hub
  leaf: LeafTab
}

// Every place the palette can go to: each section of each hub, in sidebar order.
export function destinations(hubs: readonly Hub[]): Destination[] {
  return hubs.flatMap((hub) => [
    ...hub.tabs.flatMap((tab) => tab.leaves.map((leaf) => ({ hub, leaf }))),
    ...hub.settings.map((leaf) => ({ hub, leaf })),
  ])
}

// Sections matching a typed query for the ⌘K palette: by their own name (or module id) first,
// then by their hub's or group's name («деньги» lists the whole hub), best first.
export function matchDestinations(
  hubs: readonly Hub[],
  query: string,
  locale: Locale,
  limit = 8,
): Destination[] {
  if (!query.trim()) return []
  const scored: { d: Destination; score: number }[] = []
  for (const hub of hubs) {
    const sections: { group: string | undefined; leaves: readonly LeafTab[] }[] = [
      ...hub.tabs.map((tab) => ({
        group: tab.group ? tabLabel(tab, locale) : undefined,
        leaves: tab.leaves,
      })),
      { group: undefined, leaves: hub.settings },
    ]
    for (const tab of sections) {
      const container = Math.max(
        fuzzyScore(query, hubLabel(hub.id, locale)),
        tab.group ? fuzzyScore(query, tab.group) : -1,
      )
      for (const leaf of tab.leaves) {
        const own = Math.max(
          fuzzyScore(query, leafLabel(leaf, locale)),
          fuzzyScore(query, moduleLabel(leaf.module, locale)),
          fuzzyScore(query, leaf.module.id),
        )
        const score = own >= 0 ? 10_000 + own : container >= 0 ? container - leaf.order / 1000 : -1
        if (score >= 0) scored.push({ d: { hub, leaf }, score })
      }
    }
  }
  return scored
    .sort((a, b) => b.score - a.score)
    .slice(0, limit)
    .map((x) => x.d)
}

// «Деньги → Анализ → Комиссии»: the crumbs of a section, without repeats (a hub whose tab has
// the hub's own name, a group whose only section has the group's).
export function crumbs(loc: Location, locale: Locale): string[] {
  const parts = [hubLabel(loc.hub.id, locale)]
  if (!loc.tab) parts.push(leafLabel(loc.leaf, locale))
  else {
    parts.push(tabLabel(loc.tab, locale))
    if (loc.tab.group && loc.tab.leaves.length > 1) parts.push(leafLabel(loc.leaf, locale))
  }
  return parts.filter((p, i) => i === 0 || p !== parts[i - 1])
}
