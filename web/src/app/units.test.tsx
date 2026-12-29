import { create } from '@bufbuild/protobuf'
import { QueryClient } from '@tanstack/react-query'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { createMemoryRouter, type RouteObject } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import { MeSchema } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { defineMessages } from '../i18n/messages.ts'
import { collectModules } from '../modules/registry.ts'
import { setTestMe } from '../test/identity.ts'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import { createTestTransport } from '../test/transport.ts'
import { App } from './App.tsx'
import type { HubId } from './hubs.ts'
import { defineModule, type ModuleManifest } from './module.ts'
import { buildRoutes } from './routes.tsx'
import { enabledModules, enabledUnits, moduleEnabled, queryUnitGate } from './units.tsx'

setupMswServer()

function testModule(
  id: string,
  hub: HubId,
  order: number,
  extra: Partial<ModuleManifest> = {},
): ModuleManifest {
  return {
    ...defineModule({
      id,
      messages: defineMessages({ ru: { 'nav.title': id }, en: { 'nav.title': id } }),
      navLabelKey: 'nav.title',
      icon: 'doc',
      hub,
      order,
      path: `/${id}`,
      scope: 'household',
      routes: [{ path: id, element: <p data-testid="page">{id}</p> }],
      eventKinds: {},
    }),
    ...extra,
  }
}

// The pages the lazy routes below load (components at module level, as a chunk's are).
function RentPage() {
  return <p data-testid="page">rent</p>
}
function Parent() {
  return <p>parent</p>
}
function Child() {
  return <p>child</p>
}
function Empty() {
  return null
}
// The object form of lazy, which the registry refuses.
const objectLazy = { Component: async () => Empty }
let mounts = 0
function CountedPage() {
  const [n] = useState(() => ++mounts)
  return <p data-testid="page">{n}</p>
}

// The shell's own modules need nothing; rent needs its server unit.
const fake = [
  testModule('home', 'home', 10, {
    path: '/',
    tabs: [{ id: 'home', labelKey: 'nav.title', path: '/', end: true }],
    routes: [{ index: true, element: <p data-testid="page">home</p> }],
  }),
  testModule('tasks', 'papers', 10, { requires: ['tasks'] }),
  testModule('rent', 'obligations', 20, { requires: ['rent'], useNavCount: () => 7 }),
  testModule('subscriptions', 'obligations', 10, { requires: ['subscriptions', 'finance'] }),
  testModule('settings', 'system', 10, { requires: ['identity'] }),
]

describe('enabled units', () => {
  it('are known only from a GetMe that lists some', () => {
    expect(enabledUnits(undefined)).toBeUndefined()
    expect(enabledUnits(create(MeSchema, {}))).toBeUndefined()
    expect(enabledUnits(create(MeSchema, { enabledModules: ['identity', 'rent'] }))).toEqual(
      new Set(['identity', 'rent']),
    )
    // A pack is a unit too: a pack's web module requires its id.
    expect(enabledUnits(create(MeSchema, { enabledModules: ['identity'], packs: ['de'] }))).toEqual(
      new Set(['identity', 'de']),
    )
    expect(enabledUnits(create(MeSchema, { packs: ['de'] }))).toBeUndefined()
  })

  it('enable a module that requires nothing, or all of whose units are there', () => {
    const units = new Set(['identity', 'finance'])
    expect(moduleEnabled({}, units)).toBe(true)
    expect(moduleEnabled({ requires: ['identity'] }, units)).toBe(true)
    expect(moduleEnabled({ requires: ['identity', 'rent'] }, units)).toBe(false)
    // Not known: nothing is hidden on a guess.
    expect(moduleEnabled({ requires: ['rent'] }, undefined)).toBe(true)
    expect(enabledModules(fake, undefined)).toBe(fake)
    expect(enabledModules(fake, new Set(['identity', 'tasks'])).map((m) => m.id)).toEqual([
      'home',
      'tasks',
      'settings',
    ])
  })
})

describe('the shell gates modules on GetMe.enabled_modules', () => {
  it('has no navigation entry, ⌘K entry or counter of a module whose unit is off', async () => {
    setTestMe({ enabledModules: ['identity', 'tasks', 'subscriptions'] })
    renderApp({ modules: fake, path: '/' })
    const side = await screen.findByTestId('sidebar')
    // Subscriptions needs finance as well, rent its own unit: «Обязательства» has no tab left.
    await waitFor(() =>
      expect(within(side).queryByTestId('hub-obligations')).not.toBeInTheDocument(),
    )
    expect(within(side).getByTestId('hub-papers')).toBeInTheDocument()
    expect(within(side).getByTestId('hub-system')).toBeInTheDocument()
    expect(screen.queryByTestId('hub-count-obligations')).not.toBeInTheDocument()
  })

  it('shows every module while GetMe lists no units (a server that does not say)', async () => {
    renderApp({ modules: fake, path: '/' })
    const side = await screen.findByTestId('sidebar')
    expect(await within(side).findByTestId('hub-obligations')).toBeInTheDocument()
    expect(await within(side).findByTestId('hub-count-obligations')).toHaveTextContent('7')
  })

  it('answers «not found» on the page of a module whose unit is off', async () => {
    setTestMe({ enabledModules: ['identity', 'tasks'] })
    renderApp({ modules: fake, path: '/rent' })
    expect(await screen.findByTestId('not-found')).toBeInTheDocument()
    expect(screen.queryByTestId('page')).not.toBeInTheDocument()
  })

  it('shows the page of an enabled module', async () => {
    setTestMe({ enabledModules: ['identity', 'tasks', 'rent'] })
    renderApp({ modules: fake, path: '/rent' })
    expect(await screen.findByTestId('page')).toHaveTextContent('rent')
    expect(screen.queryByTestId('not-found')).not.toBeInTheDocument()
  })

  it('opens a hub’s first enabled tab at the hub’s root', async () => {
    setTestMe({ enabledModules: ['identity', 'rent'] })
    const { router } = renderApp({ modules: fake, path: '/obligations' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/rent'))
    expect(await screen.findByTestId('page')).toHaveTextContent('rent')
  })

  it('gates the real modules too: rent disabled, its tab and page are gone', async () => {
    const all = (await import('../modules/registry.ts')).modules
    const units = new Set(all.flatMap((m) => m.requires ?? []).filter((u) => u !== 'rent'))
    setTestMe({ enabledModules: [...units].sort() })
    const { router } = renderApp({ path: '/obligations/subscriptions' })
    const tabs = await screen.findByTestId('hub-tabs')
    await waitFor(() =>
      expect(within(tabs).queryByRole('link', { name: 'Аренда' })).not.toBeInTheDocument(),
    )
    expect(within(tabs).getByRole('link', { name: /Подписки/ })).toBeInTheDocument()
    await act(() => router.navigate('/obligations/rent'))
    expect(await screen.findByTestId('not-found')).toBeInTheDocument()
  })
})

describe('the route gate', () => {
  // A module whose page is a lazy chunk: the loader stands for the chunk's import.
  function lazyModule(id: string, requires: string[]) {
    const load = vi.fn(async () => ({ Component: RentPage }))
    const m = testModule(id, 'obligations', 10, { requires, routes: [{ path: id, lazy: load }] })
    return { m, load }
  }

  function renderWithGate(modules: readonly ModuleManifest[], path: string) {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const transport = createTestTransport()
    const router = createMemoryRouter(
      buildRoutes(modules, { gate: queryUnitGate(queryClient, transport) }),
      { initialEntries: [path] },
    )
    render(
      <App queryClient={queryClient} transport={transport} router={router} initialLocale="ru" />,
    )
    return router
  }

  it('does not fetch the chunk of a module whose unit is off', async () => {
    setTestMe({ enabledModules: ['identity'] })
    const rent = lazyModule('rent', ['rent'])
    renderWithGate([fake[0] as ModuleManifest, rent.m], '/rent')
    expect(await screen.findByTestId('not-found')).toBeInTheDocument()
    expect(rent.load).not.toHaveBeenCalled()
  })

  it('fetches the chunk of an enabled module once GetMe answered', async () => {
    setTestMe({ enabledModules: ['identity', 'rent'] })
    const rent = lazyModule('rent', ['rent'])
    renderWithGate([fake[0] as ModuleManifest, rent.m], '/rent')
    expect(await screen.findByTestId('page')).toHaveTextContent('rent')
    expect(rent.load).toHaveBeenCalledTimes(1)
  })

  it('loads the page when GetMe lists nothing', async () => {
    const rent = lazyModule('rent', ['rent'])
    renderWithGate([fake[0] as ModuleManifest, rent.m], '/rent')
    expect(await screen.findByTestId('page')).toHaveTextContent('rent')
  })

  it('gates the lazy children of a disabled module as well', async () => {
    setTestMe({ enabledModules: ['identity'] })
    const child = vi.fn(async () => ({ Component: Child }))
    const parent = vi.fn(async () => ({ Component: Parent }))
    const routes: RouteObject[] = [
      { path: 'rent', lazy: parent, children: [{ index: true, lazy: child }] },
    ]
    renderWithGate(
      [
        fake[0] as ModuleManifest,
        testModule('rent', 'obligations', 10, { requires: ['rent'], routes }),
      ],
      '/rent',
    )
    expect(await screen.findByTestId('not-found')).toBeInTheDocument()
    expect(parent).not.toHaveBeenCalled()
    expect(child).not.toHaveBeenCalled()
  })
})

describe('gated pages', () => {
  it('stay mounted when the address moves between two routes of the same page', async () => {
    mounts = 0
    const lazy = async () => ({ Component: CountedPage })
    const m = testModule('tax', 'papers', 10, {
      requires: ['tax'],
      routes: [
        { path: 'tax/:view', lazy },
        { path: 'tax/:view/:section', lazy },
      ],
    })
    const { router } = renderApp({ modules: [fake[0] as ModuleManifest, m], path: '/tax/a' })
    expect(await screen.findByTestId('page')).toHaveTextContent('1')
    await act(() => router.navigate('/tax/a/b'))
    await waitFor(() => expect(router.state.location.pathname).toBe('/tax/a/b'))
    expect(screen.getByTestId('page')).toHaveTextContent('1')
    expect(mounts).toBe(1)
  })
})

describe('collectModules', () => {
  const plain = { default: testModule('x', 'home', 1) }

  it('refuses a plugin’s or pack’s module that requires no unit', () => {
    expect(() => collectModules({ '../plugins/acme/index.ts': plain })).toThrow(/requires no unit/)
    expect(() => collectModules({ '../packs/nl/index.ts': plain })).toThrow(/requires no unit/)
    const own = { default: testModule('acme', 'home', 1, { requires: ['acme'] }) }
    expect(collectModules({ '../plugins/acme/index.ts': own }).map((m) => m.id)).toEqual(['acme'])
    // A core module may be the shell's own.
    expect(collectModules({ './x/index.ts': plain })).toHaveLength(1)
  })

  const bad = (extra: Partial<ModuleManifest>) => ({
    a: { default: testModule('x', 'home', 1, extra) },
  })

  it('refuses a bad unit id and a route with lazy as an object', () => {
    expect(() => collectModules(bad({ requires: ['Rent'] }))).toThrow(/bad unit id/)
    expect(() => collectModules(bad({ routes: [{ path: 'x', lazy: objectLazy }] }))).toThrow(
      /lazy as an object/,
    )
  })

  it('refuses a Settings card of an unknown section, and two cards of one id', () => {
    const load = async () => ({ default: () => null })
    expect(() =>
      collectModules(
        bad({ settings: [{ id: 'c', section: 'nowhere' as 'household', order: 1, load }] }),
      ),
    ).toThrow(/unknown section/)
    expect(() =>
      collectModules(
        bad({
          settings: [
            { id: 'c', section: 'connections', order: 1, load },
            { id: 'c', section: 'household', order: 2, load },
          ],
        }),
      ),
    ).toThrow(/duplicate settings card/)
  })

  it('refuses a health label two manifests name, and one that names no unit or job', () => {
    const health = defineMessages({ ru: { 'area.x': 'Икс' }, en: { 'area.x': 'X' } })
    expect(() =>
      collectModules({
        a: { default: testModule('x', 'home', 1, { health }) },
        b: { default: testModule('y', 'home', 2, { health }) },
      }),
    ).toThrow(/"area.x" of "y" is "x"'s already/)
    expect(() =>
      collectModules(
        bad({ health: defineMessages({ ru: { 'nav.x': 'x' }, en: { 'nav.x': 'x' } }) as never }),
      ),
    ).toThrow(/bad health label/)
  })
})
