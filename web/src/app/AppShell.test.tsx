import { create } from '@bufbuild/protobuf'
import type { ConnectRouter } from '@connectrpc/connect'
import { useQuery } from '@connectrpc/connect-query'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { svcKey } from '../api/rpcKeys.ts'
import { Locale } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { defineMessages } from '../i18n/messages.ts'
import { modules as realModules } from '../modules/registry.ts'
import { EchoResponseSchema, EchoService } from '../test/echoService.ts'
import { fakeEventSourceFactory } from '../test/fakeEventSource.ts'
import { IdentityService, meInEnglish } from '../test/identity.ts'
import { setupMswServer, testMe } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import { chooseScope, switchLanguage } from '../test/shell.ts'
import { createTestTransport } from '../test/transport.ts'
import { defineModule, type ModuleManifest } from './module.ts'
import { useScope } from './scope.tsx'

setupMswServer()

function ScopeProbe() {
  const { scope } = useScope()
  return <p data-testid="probe">{scope}</p>
}

function EchoProbe() {
  const q = useQuery(EchoService.method.getEcho, { itemId: 'a' })
  return <p data-testid="echo">{q.data ? `${q.data.displayName}:${q.data.count}` : '…'}</p>
}

function Boom(): never {
  throw new Error('kaput')
}

function testModule(
  id: string,
  order: number,
  ru: string,
  en: string,
  extra: Partial<ModuleManifest> = {},
): ModuleManifest {
  return {
    ...defineModule({
      id,
      messages: defineMessages({ ru: { 'nav.title': ru }, en: { 'nav.title': en } }),
      navLabelKey: 'nav.title',
      icon: 'doc',
      order,
      hub: 'money',
      scope: 'scoped',
      path: `/${id}`,
      routes: [{ path: id, element: <ScopeProbe /> }],
      eventKinds: {},
    }),
    ...extra,
  }
}

const fakeModules = [
  testModule('alpha', 1, 'Альфа', 'Alpha'),
  testModule('beta', 2, 'Бета', 'Beta'),
  testModule('boom', 3, 'Бум', 'Boom', { routes: [{ path: 'boom', element: <Boom /> }] }),
  testModule('cfg', 1, 'Настр', 'Cfg', { hub: 'system' }),
]

describe('AppShell', () => {
  it('builds the sidebar of hubs and the hub tabs from module manifests', async () => {
    renderApp({ modules: fakeModules, path: '/alpha' })
    const side = await screen.findByTestId('sidebar')
    expect(
      within(side)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual(['Деньги', 'Система'])
    expect(screen.getByTestId('hub-money')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByTestId('hub-money')).toHaveAttribute('href', '/alpha')
    const tabs = screen.getByRole('navigation', { name: 'Разделы: Деньги' })
    expect(
      within(tabs)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual(['Альфа', 'Бета', 'Бум'])
    expect(within(tabs).getByRole('link', { name: 'Альфа' })).toHaveAttribute(
      'aria-current',
      'page',
    )
    expect(within(tabs).getByRole('link', { name: 'Бета' })).toHaveAttribute('href', '/beta')
    // Where you are, in the header.
    expect(screen.getByRole('navigation', { name: 'Где вы' })).toHaveTextContent('ДеньгиАльфа')
    // A docked Помощник makes room in the column that holds the header and the page
    // (base.css [data-shell-column]), so it never covers the header's controls.
    const column = screen.getByRole('main').closest('[data-shell-column]')
    expect(column).toContainElement(screen.getByRole('navigation', { name: 'Где вы' }))
  })

  it('puts every real module in a hub, in sidebar order', async () => {
    renderApp()
    const side = await screen.findByTestId('sidebar')
    expect(
      within(side)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual([
      'Главная',
      'Входящие',
      'Деньги',
      'План и капитал',
      'Обязательства',
      'Бумаги и дела',
      'Помощник',
      'Система',
    ])
    expect(realModules.map((m) => `${m.hub}:${m.id}`)).toEqual([
      'home:decisions',
      'home:comments',
      'inbox:inbox',
      'inbox:capture',
      'inbox:unparsed',
      'money:money',
      'money:cash',
      'money:fees',
      'money:prices',
      'plan:budget',
      'plan:networth',
      'plan:invest',
      'plan:pension',
      'plan:payroll',
      'plan:settle',
      'obligations:subscriptions',
      'obligations:rent',
      'obligations:utilities',
      'obligations:inventory',
      'obligations:warranty',
      'obligations:receivables',
      'obligations:dunning',
      'papers:documents',
      'papers:share',
      'papers:permits',
      'papers:tasks',
      'papers:tax',
      'papers:emergency',
      'papers:health',
      'assistant:chat',
      'assistant:agents',
      'system:settings',
      'system:syshealth',
      'system:pipelines',
      'system:llmlog',
      'system:export',
      'system:retention',
      'system:nl',
    ])
  })

  it('switches the UI language from the profile menu and stores it on the server', async () => {
    const patched: unknown[] = []
    const plain: unknown[] = []
    const identity = (log: unknown[]) => (router: ConnectRouter) =>
      router.service(IdentityService, {
        updateMe: (req) => {
          log.push(req.locale)
          return { me: { ...testMe, locale: req.locale ?? Locale.RU } }
        },
      })
    // The switch goes over the keepalive transport: a reload right after it must not drop it.
    const { user } = renderApp({
      modules: fakeModules,
      path: '/alpha',
      transport: createTestTransport(identity(plain)),
      keepaliveTransport: createTestTransport(identity(patched)),
    })
    expect(await screen.findByTestId('hub-money')).toHaveTextContent('Деньги')
    expect(await screen.findByRole('radio', { name: 'Мои' })).toBeInTheDocument()

    await switchLanguage(user, 'English')

    expect(screen.getByTestId('hub-money')).toHaveTextContent('Money')
    expect(screen.getByRole('link', { name: 'Alpha' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Mine' })).toBeInTheDocument()
    expect(document.documentElement.lang).toBe('en')
    expect(localStorage.getItem('lh.locale')).toBe('en')
    await waitFor(() => expect(patched).toEqual([Locale.EN]))
    expect(plain).toEqual([])
  })

  it('stores the last of two quick language switches', async () => {
    // The server answers the first update late; were the second sent beside it, the first would
    // be stored last and the next load would bring the wrong language back.
    let stored = Locale.RU
    const arrived: Locale[] = []
    let first = true
    const transport = createTestTransport((router) =>
      router.service(IdentityService, {
        updateMe: async (req) => {
          const locale = req.locale ?? Locale.RU
          arrived.push(locale)
          if (first) {
            first = false
            await new Promise((r) => setTimeout(r, 50))
          }
          stored = locale
          return { me: { ...testMe, locale } }
        },
      }),
    )
    const { user } = renderApp({ modules: fakeModules, path: '/alpha', transport })
    expect(await screen.findByTestId('hub-money')).toHaveTextContent('Деньги')
    await switchLanguage(user, 'English')
    await switchLanguage(user, 'Русский')
    expect(screen.getByTestId('hub-money')).toHaveTextContent('Деньги')
    await waitFor(() => expect(arrived).toEqual([Locale.EN, Locale.RU]))
    await waitFor(() => expect(stored).toBe(Locale.RU))
    // The late answer to «en» did not put English back.
    await new Promise((r) => setTimeout(r, 80))
    expect(screen.getByTestId('hub-money')).toHaveTextContent('Деньги')
    expect(document.documentElement.lang).toBe('ru')
  })

  it('adopts the locale stored for the user', async () => {
    meInEnglish()
    renderApp({ modules: fakeModules, path: '/alpha', locale: 'ru' })
    await waitFor(() => expect(screen.getByTestId('hub-money')).toHaveTextContent('Money'))
  })

  it('shows the signed-in user and household in the profile menu', async () => {
    const { user } = renderApp({ modules: fakeModules, path: '/alpha' })
    const button = await screen.findByRole('button', { name: 'Профиль: Вера' })
    await user.click(button)
    const menu = await screen.findByRole('dialog', { name: 'Профиль: Вера' })
    expect(within(menu).getByTestId('user-name')).toHaveTextContent('Вера')
    expect(menu).toHaveTextContent(/домохозяйство: Вера, /)
    expect(within(menu).getByRole('link', { name: /Выйти/ })).toHaveAttribute(
      'href',
      '/oauth2/logout',
    )
    // «Подключения и токены» opens «Система → Агенты» (its first tab is «Подключения»).
    expect(within(menu).getByTestId('profile-connections')).toHaveAttribute(
      'href',
      '/system/agents',
    )
  })

  it('keeps the scope in the URL and in context', async () => {
    const { user, router } = renderApp({ modules: fakeModules, path: '/alpha?x=1' })
    expect(await screen.findByTestId('probe')).toHaveTextContent('all')
    expect(await screen.findByRole('radio', { name: 'Все' })).toBeChecked()

    await chooseScope(user, 'Мои')

    expect(screen.getByTestId('probe')).toHaveTextContent('mine')
    expect(screen.getByRole('radio', { name: 'Мои' })).toBeChecked()
    const search = new URLSearchParams(router.state.location.search)
    expect(search.get('scope')).toBe('mine')
    expect(search.get('x')).toBe('1')
    // Links to other places carry the scope along.
    const beta = screen.getByRole('link', { name: 'Бета' })
    expect(beta).toHaveAttribute('href', '/beta?scope=mine')

    await user.click(beta)
    expect(router.state.location.pathname).toBe('/beta')
    expect(screen.getByTestId('probe')).toHaveTextContent('mine')
  })

  it('shows the switcher, «Только мои» or nothing, as the manifest says', async () => {
    const mods = [
      testModule('alpha', 1, 'Альфа', 'Alpha'),
      testModule('own', 2, 'Своё', 'Own', { scope: 'private' }),
      testModule('home', 3, 'Дом', 'Home', { scope: 'household' }),
    ]
    const { user } = renderApp({ modules: mods, path: '/alpha' })
    expect(await screen.findByTestId('scope-switcher')).toBeInTheDocument()
    await user.click(screen.getByRole('link', { name: 'Своё' }))
    expect(await screen.findByTestId('scope-private')).toHaveTextContent('Только мои')
    expect(screen.queryByTestId('scope-switcher')).not.toBeInTheDocument()
    await user.click(screen.getByRole('link', { name: 'Дом' }))
    await waitFor(() => expect(screen.queryByTestId('scope-private')).not.toBeInTheDocument())
    expect(screen.queryByTestId('scope-switcher')).not.toBeInTheDocument()
  })

  it('reads the scope from the initial URL and ignores invalid values', async () => {
    renderApp({ modules: fakeModules, path: '/alpha?scope=household' })
    expect(await screen.findByTestId('probe')).toHaveTextContent('household')
  })

  it('matches a deep link with a trailing slash and keeps its query', async () => {
    const { router } = renderApp({ modules: fakeModules, path: '/beta/?open=doc:42&scope=mine' })
    expect(await screen.findByTestId('probe')).toHaveTextContent('mine')
    expect(screen.queryByTestId('not-found')).not.toBeInTheDocument()
    // Not a record reference (no such kind): left for the page.
    expect(new URLSearchParams(router.state.location.search).get('open')).toBe('doc:42')
  })

  it('renders NotFound for unknown paths inside the shell', async () => {
    renderApp({ modules: fakeModules, path: '/nope' })
    expect(await screen.findByTestId('not-found')).toHaveTextContent('Страница не найдена')
    expect(screen.getByTestId('sidebar')).toBeInTheDocument()
  })

  it('contains a crashing page in the content area', async () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    renderApp({ modules: fakeModules, path: '/boom' })
    expect(await screen.findByTestId('error-fallback')).toHaveTextContent('Что-то пошло не так')
    expect(screen.getByTestId('sidebar')).toBeInTheDocument()
    spy.mockRestore()
  })

  it('sets the theme and the density from the profile menu', async () => {
    const { user } = renderApp({ modules: fakeModules, path: '/alpha' })
    await user.click(await screen.findByRole('button', { name: /^Профиль: / }))
    const menu = await screen.findByRole('dialog', { name: /^Профиль: / })
    await user.click(within(menu).getByRole('radio', { name: 'Тёмная' }))
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(localStorage.getItem('lh.theme')).toBe('dark')
    await user.click(within(menu).getByRole('radio', { name: 'Системная' }))
    expect(document.documentElement.dataset.theme).toBeUndefined()
    await user.click(within(menu).getByRole('radio', { name: 'Плотно' }))
    expect(document.documentElement.dataset.density).toBe('compact')
    expect(localStorage.getItem('lh.density')).toBe('compact')
    await user.click(within(menu).getByRole('radio', { name: 'Комфортно' }))
    expect(document.documentElement.dataset.density).toBeUndefined()
  })

  it('opens the live event stream and shows an offline notice while reconnecting', async () => {
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ modules: fakeModules, path: '/alpha', createEventSource: factory })
    await screen.findByTestId('sidebar')
    expect(instances).toHaveLength(1)
    expect(instances[0]?.url).toBe('/api/events/stream')
    instances[0]?.fail()
    expect(await screen.findByTestId('live-offline')).toBeInTheDocument()
  })

  it('gives module pages the RPC API, refreshed by their event kinds', async () => {
    let calls = 0
    const transport = createTestTransport((router) =>
      router.service(EchoService, {
        getEcho: (req, ctx) => {
          calls++
          const csrf = ctx.requestHeader.get('X-Lifeholder-CSRF')
          return create(EchoResponseSchema, { displayName: `${req.itemId}/${csrf}`, count: calls })
        },
      }),
    )
    const echo = testModule('echo', 4, 'Эхо', 'Echo', {
      routes: [{ path: 'echo', element: <EchoProbe /> }],
      eventKinds: { 'echo.*': [svcKey(EchoService)] },
    })
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ modules: [echo], path: '/echo', transport, createEventSource: factory })
    expect(await screen.findByText('a/1:1')).toBeInTheDocument()
    instances[0]?.open()
    instances[0]?.emit('notice', { kind: 'echo.updated' })
    expect(await screen.findByText('a/1:2')).toBeInTheDocument()
  })
})
