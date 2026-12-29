import { describe, expect, it } from 'vitest'
import { svcKey } from '../api/rpcKeys.ts'
import { buildHubs, HUBS, type HubId, isHub } from '../app/hubs.ts'
import {
  defineModule,
  definePlugin,
  type ModuleManifest,
  moduleTabs,
  type SettingsSlotDef,
} from '../app/module.ts'
import { IdentityService } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { defineMessages } from '../i18n/messages.ts'
import { collectModules, collectPlugins, modules, plugins, splitPlugins } from './registry.ts'

const msgs = defineMessages({ ru: { t: 'т' }, en: { t: 't' } })

function m(id: string, order: number, hub: HubId = 'home', path = `/${id}`) {
  return {
    default: defineModule({
      id,
      messages: msgs,
      navLabelKey: 't',
      icon: 'doc',
      order,
      hub,
      scope: 'scoped',
      path,
      routes: [],
      eventKinds: {},
    }),
  }
}

describe('collectModules', () => {
  it('orders by hub, then order, then id', () => {
    const got = collectModules({
      a: m('settings', 1, 'system'),
      b: m('zeta', 5),
      c: m('alpha', 5),
      d: m('first', 0),
      e: m('cash', 0, 'money'),
    })
    expect(got.map((x) => x.id)).toEqual(['first', 'alpha', 'zeta', 'cash', 'settings'])
  })

  it('rejects an unknown hub or group', () => {
    expect(() => collectModules({ a: m('x', 1, 'nowhere' as HubId) })).toThrow(/unknown hub/)
    const grouped = m('y', 1)
    grouped.default.tabs = [{ id: 'y', labelKey: 't', path: '/y', group: 'nope' as 'work' }]
    expect(() => collectModules({ a: grouped })).toThrow(/unknown group/)
  })

  it('rejects duplicate ids, paths and tab paths', () => {
    expect(() => collectModules({ a: m('x', 1), b: m('x', 2, 'home', '/y') })).toThrow(/id "x"/)
    expect(() =>
      collectModules({ a: m('x', 1, 'home', '/p'), b: m('y', 2, 'home', '/p') }),
    ).toThrow(/path "\/p"/)
    const tab = m('z', 1, 'home', '/z')
    tab.default.tabs = [{ id: 'z', labelKey: 't', path: '/x' }]
    expect(() => collectModules({ a: m('x', 1), b: tab })).toThrow(/tab path "\/x"/)
  })
})

describe('collectPlugins', () => {
  const load = async () => ({ default: () => null })
  const p = (
    id: string,
    requires = [id],
    settings: SettingsSlotDef[] = [{ id: 'card', section: 'connections', order: 1, load }],
  ) => ({
    default: definePlugin({ id, requires, settings }),
  })

  it('takes the plugins that bring only Settings cards, in id order', () => {
    const got = collectPlugins({ '../plugins/b/index.ts': p('b'), '../plugins/a/index.ts': p('a') })
    expect(got.map((x) => x.id)).toEqual(['a', 'b'])
  })

  it('refuses a plugin that does not require its own unit, or names a bad one', () => {
    expect(() => collectPlugins({ x: p('x', ['finance']) })).toThrow(
      /does not require its own unit/,
    )
    expect(() => collectPlugins({ x: p('x', ['x', 'Bad-Id']) })).toThrow(/bad unit id/)
    expect(() => collectPlugins({ x: p('Bad') })).toThrow(/bad id/)
  })

  it('refuses an id a module or another plugin has, and bad cards', () => {
    expect(() => collectPlugins({ x: p('money') }, ['money'])).toThrow(
      /duplicate module id "money"/,
    )
    expect(() => collectPlugins({ x: p('a'), y: p('a') })).toThrow(/duplicate module id "a"/)
    const twice = p('a')
    const card = twice.default.settings[0] as SettingsSlotDef
    twice.default.settings = [card, card]
    expect(() => collectPlugins({ x: twice })).toThrow(/duplicate settings card "a:card"/)
    expect(() =>
      collectPlugins({
        x: p('a', ['a'], [{ id: 'c', section: 'nowhere' as 'household', order: 1, load }]),
      }),
    ).toThrow(/unknown section "nowhere"/)
  })

  it("splits a plugins' folder into modules (pages) and Settings cards alone", () => {
    const got = splitPlugins({
      '../plugins/m/index.ts': m('m', 1),
      '../plugins/c/index.ts': p('c'),
    })
    expect(Object.keys(got.modules)).toEqual(['../plugins/m/index.ts'])
    expect(Object.keys(got.plugins)).toEqual(['../plugins/c/index.ts'])
  })

  it('finds the plugins copied into web/src/plugins (make web-plugins)', () => {
    expect(plugins.map((x) => x.id)).toEqual(['enablebanking', 'ibkr'])
    for (const x of plugins)
      expect(
        modules.some((y) => y.id === x.id),
        x.id,
      ).toBe(false)
  })
})

describe('module manifests', () => {
  const byId = new Map<string, ModuleManifest>(modules.map((x) => [x.id, x]))

  it('every module lives in a known hub, and every hub has its pages (PLAN §2.2)', () => {
    for (const x of modules) expect(isHub(x.hub), x.id).toBe(true)
    const hubs = buildHubs(modules)
    expect(hubs.map((h) => h.id)).toEqual([...HUBS])
    // Every tab of a module links somewhere its routes (or a redirect) answer.
    for (const x of modules) {
      for (const t of moduleTabs(x)) expect(t.path.startsWith('/'), `${x.id}:${t.id}`).toBe(true)
    }
    expect(hubs.find((h) => h.id === 'money')?.settings.map((l) => l.path)).toEqual([
      '/money/rules',
      '/money/views',
    ])
  })

  it("finds a pack's own modules one folder down (packs/de/pension, packs/de/health since K12)", () => {
    expect(byId.get('pension')?.path).toBe('/plan/pension')
    expect(byId.get('pension')?.requires).toEqual(['pension'])
    expect(byId.get('health')?.path).toBe('/papers/health')
    expect(byId.get('health')?.requires).toEqual(['health'])
  })

  it('declares whose data each page shows', () => {
    const modes = Object.fromEntries(modules.map((x) => [x.id, x.scope]))
    expect(modes.chat).toBe('private')
    expect(modes.inbox).toBe('private')
    expect(modes.money).toBe('scoped')
    expect(modes.settings).toBe('household')
  })

  it('every module has routes and maps its events to query keys', () => {
    for (const x of modules) {
      expect(x.routes.length, x.id).toBeGreaterThan(0)
      expect(Object.keys(x.eventKinds).length, x.id).toBeGreaterThan(0)
    }
  })

  it('settings refreshes the current user when a household setting changes', () => {
    // The other cards on Settings belong to their modules, which refresh them; Settings itself
    // owns only the household card, read from IdentityService.GetMe.
    expect(byId.get('settings')?.eventKinds).toEqual({
      'identity.household_updated': [svcKey(IdentityService)],
    })
  })

  it('inbox refreshes on mail events and keeps the old paths of its lists and the parcels', () => {
    const inbox = byId.get('inbox')
    expect(inbox?.eventKinds['mail.*']?.[0]).toEqual([
      'connect-query',
      { serviceName: 'lifeholder.mail.v1.MailService' },
    ])
    // /inbox/receipts and the old parcels path still answer (MailPage rewrites them).
    const paths = inbox?.routes.map((r) => r.path)
    expect(paths).toContain('inbox/receipts')
    expect(paths).toContain('inbox/shipments')
  })

  it('documents events invalidate the documents queries', () => {
    expect(byId.get('documents')?.eventKinds['document.*']).toEqual([
      ['connect-query', { serviceName: 'lifeholder.documents.v1.DocumentService' }],
    ])
  })
})
