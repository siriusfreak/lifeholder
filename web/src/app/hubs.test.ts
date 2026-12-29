import { describe, expect, it } from 'vitest'
import { defineMessages } from '../i18n/messages.ts'
import {
  buildHubs,
  crumbs,
  fuzzyScore,
  type HubId,
  hubCount,
  locate,
  matchDestinations,
  rollupCount,
} from './hubs.ts'
import { defineModule, type ModuleManifest, type TabDef } from './module.ts'

function mod(
  id: string,
  hub: HubId,
  order: number,
  ru: string,
  tabs?: TabDef<'t' | 'x'>[],
): ModuleManifest {
  return defineModule({
    id,
    messages: defineMessages({ ru: { t: ru, x: 'Икс' }, en: { t: id, x: 'X' } }),
    navLabelKey: 't',
    icon: 'doc',
    hub,
    order,
    scope: 'scoped',
    path: tabs?.[0]?.path ?? `/${id}`,
    routes: [],
    eventKinds: {},
    ...(tabs ? { tabs } : {}),
  })
}

const list = [
  mod('settings', 'system', 1, 'Настройки'),
  mod('cash', 'money', 20, 'Наличные', [
    { id: 'cash', labelKey: 't', path: '/money/cash', group: 'accounts', count: true },
  ]),
  mod('money', 'money', 10, 'Деньги', [
    { id: 'tx', labelKey: 't', path: '/money', end: true, count: true },
    { id: 'acc', labelKey: 'x', path: '/money/accounts', group: 'accounts', order: 15 },
    { id: 'rules', labelKey: 'x', path: '/money/rules', settings: true },
    { id: 'fc', labelKey: 'x', path: '/plan/forecast', hub: 'plan' },
  ]),
  mod('today', 'home', 0, 'Сегодня', [{ id: 'today', labelKey: 't', path: '/', end: true }]),
  mod('tax', 'papers', 10, 'Налоги'),
]

describe('buildHubs', () => {
  it('keeps the hub order, sorts the tabs and joins a group into one tab', () => {
    const hubs = buildHubs(list)
    expect(hubs.map((h) => h.id)).toEqual(['home', 'money', 'plan', 'papers', 'system'])
    const money = hubs.find((h) => h.id === 'money')
    expect(money?.tabs.map((t) => [t.key, t.leaves.map((l) => l.key)])).toEqual([
      ['money:tx', ['money:tx']],
      ['group:accounts', ['money:acc', 'cash:cash']],
    ])
    expect(money?.settings.map((l) => l.key)).toEqual(['money:rules'])
    // A tab of a module may sit in another hub.
    expect(hubs.find((h) => h.id === 'plan')?.path).toBe('/plan/forecast')
  })

  it('sums the counters of a hub', () => {
    const money = buildHubs(list).find((h) => h.id === 'money')
    if (!money) throw new Error('no money hub')
    expect(hubCount(money, { money: 3, cash: '50+' })).toBe('53+')
    expect(hubCount(money, {})).toBeUndefined()
  })

  it('leaves a tab whose rows another tab counts off the hub badge', () => {
    const hubs = buildHubs([
      mod('queue', 'home', 10, 'Очередь', [
        { id: 'q', labelKey: 't', path: '/', end: true, count: true },
      ]),
      mod('talk', 'home', 20, 'Обсуждения', [
        { id: 'talk', labelKey: 't', path: '/talk', count: true, rollup: false },
      ]),
    ])
    const home = hubs.find((h) => h.id === 'home')
    if (!home) throw new Error('no home hub')
    expect(hubCount(home, { queue: 1, talk: 4 })).toBe(1)
    expect(hubCount(home, { talk: 4 })).toBeUndefined()
  })
})

describe('locate', () => {
  const hubs = buildHubs(list)
  it('finds the hub, tab and section of a path, the longest match winning', () => {
    expect(locate(hubs, '/')?.leaf.key).toBe('today:today')
    expect(locate(hubs, '/money')?.leaf.key).toBe('money:tx')
    expect(locate(hubs, '/money/cash/123')?.tab?.key).toBe('group:accounts')
    expect(locate(hubs, '/money/rules')?.tab).toBeUndefined()
    expect(locate(hubs, '/money/rules')?.hub.id).toBe('money')
    expect(locate(hubs, '/money/unknown')).toBeUndefined()
    expect(locate(hubs, '/tax/')?.hub.id).toBe('papers')
    expect(locate(hubs, '/taxi')).toBeUndefined()
  })

  it('names the place in crumbs without repeats', () => {
    const at = (p: string) => {
      const loc = locate(hubs, p)
      if (!loc) throw new Error(p)
      return crumbs(loc, 'ru')
    }
    expect(at('/money/cash')).toEqual(['Деньги', 'Счета', 'Наличные'])
    expect(at('/money')).toEqual(['Деньги'])
    expect(at('/money/rules')).toEqual(['Деньги', 'Икс'])
    expect(at('/')).toEqual(['Главная', 'Сегодня'])
  })
})

describe('matchDestinations', () => {
  const hubs = buildHubs(list)
  it('finds a section by its name first, then by its hub or group', () => {
    // «Налоги» and «Наличные» by name (the shorter prefix match first), the forecast by its hub
    // «План и капитал».
    expect(matchDestinations(hubs, 'нал', 'ru').map((d) => d.leaf.key)).toEqual([
      'tax:tax',
      'cash:cash',
      'money:fc',
    ])
    expect(matchDestinations(hubs, 'счета', 'ru').map((d) => d.leaf.key)).toEqual([
      'money:acc',
      'cash:cash',
    ])
    expect(matchDestinations(hubs, '  ', 'ru')).toEqual([])
  })
})

describe('rollupCount', () => {
  it('sums numbers, keeps a lower bound and hides zero', () => {
    expect(rollupCount([3, undefined, 2])).toBe(5)
    expect(rollupCount([3, '50+'])).toBe('53+')
    expect(rollupCount(['7'])).toBe(7)
    expect(rollupCount([0, undefined, ''])).toBeUndefined()
  })
})

describe('fuzzyScore', () => {
  it('prefers a prefix, then a substring, then a subsequence', () => {
    expect(fuzzyScore('ден', 'Деньги')).toBeGreaterThan(fuzzyScore('ньг', 'Деньги'))
    expect(fuzzyScore('ньг', 'Деньги')).toBeGreaterThan(fuzzyScore('дги', 'Деньги'))
    expect(fuzzyScore('xyz', 'Деньги')).toBe(-1)
  })
})
