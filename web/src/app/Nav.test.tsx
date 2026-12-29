import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { defineMessages } from '../i18n/messages.ts'
import { savedPrefs, setTestPrefs } from '../test/identity.ts'
import { server, setupMswServer, testMe } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import type { HubId } from './hubs.ts'
import { defineModule, type ModuleManifest, type TabDef } from './module.ts'
import { FAVORITES_KEY } from './nav.tsx'

setupMswServer()

function page(id: string) {
  return <p data-testid="page">{id}</p>
}

function testModule(
  id: string,
  hub: HubId,
  order: number,
  ru: string,
  extra: Partial<ModuleManifest> = {},
): ModuleManifest {
  const path = id === 'today' ? '/' : `/${id}`
  return {
    ...defineModule({
      id,
      messages: defineMessages({
        ru: { 'nav.title': ru, rules: 'Правила' },
        en: { 'nav.title': id, rules: 'Rules' },
      }),
      navLabelKey: 'nav.title',
      icon: 'doc',
      hub,
      order,
      path,
      scope: 'scoped',
      routes:
        id === 'today' ? [{ index: true, element: page(id) }] : [{ path: id, element: page(id) }],
      eventKinds: {},
    }),
    ...extra,
  }
}

const moneyTabs: TabDef[] = [
  { id: 'money', labelKey: 'nav.title', path: '/money', end: true, count: true },
  { id: 'rules', labelKey: 'rules', path: '/money/rules', settings: true },
]

const fake = [
  testModule('today', 'home', 10, 'Сегодня', {
    tabs: [{ id: 'today', labelKey: 'nav.title', path: '/', end: true }],
  }),
  testModule('money', 'money', 10, 'Деньги', {
    useNavCount: () => 3,
    tabs: moneyTabs,
    routes: [
      { path: 'money', element: page('money') },
      { path: 'money/rules', element: page('rules') },
    ],
  }),
  testModule('cash', 'money', 20, 'Наличные', { useNavCount: () => '50+' }),
  testModule('budget', 'plan', 10, 'Бюджет'),
  testModule('documents', 'papers', 10, 'Документы'),
  testModule('tasks', 'papers', 20, 'Задачи', {
    useNavCount: () => 2,
    tabs: [{ id: 'tasks', labelKey: 'nav.title', path: '/tasks', group: 'work', count: true }],
  }),
  testModule('deadlines', 'papers', 21, 'Сроки', {
    tabs: [{ id: 'deadlines', labelKey: 'nav.title', path: '/deadlines', group: 'work' }],
  }),
  testModule('health', 'papers', 30, 'Здоровье', { useNavCount: () => 1 }),
  testModule('settings', 'system', 10, 'Настройки'),
]

const favoritesKey = `${FAVORITES_KEY}.${testMe.id}`

async function ready() {
  // The remembered state is per user: wait for /me so the user's key is in use.
  await screen.findByRole('button', { name: 'Профиль: Вера' })
}

describe('hubs', () => {
  it('lists the hubs with their counters, «Система» last', async () => {
    renderApp({ modules: fake, path: '/' })
    const side = await screen.findByTestId('sidebar')
    expect(
      within(side)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual(['Главная', 'Деньги53+', 'План и капитал', 'Бумаги и дела3', 'Система'])
    expect(screen.getByTestId('hub-home')).toHaveAttribute('aria-current', 'page')
    // A hub goes to its first tab.
    expect(screen.getByTestId('hub-papers')).toHaveAttribute('href', '/documents')
  })

  it('shows the tabs of the current hub, a group as one tab with its sections', async () => {
    const { user, router } = renderApp({ modules: fake, path: '/deadlines?scope=mine' })
    await ready()
    const tabs = screen.getByRole('navigation', { name: 'Разделы: Бумаги и дела' })
    expect(
      within(tabs)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual(['Документы', 'Дела и сроки2', 'Здоровье1'])
    expect(within(tabs).getByRole('link', { name: /Дела и сроки/ })).toHaveAttribute(
      'aria-current',
      'page',
    )
    expect(screen.getByTestId('hub-papers')).toHaveAttribute('aria-current', 'page')
    const sections = screen.getByRole('navigation', { name: 'Дела и сроки' })
    expect(
      within(sections)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual(['Задачи2', 'Сроки'])
    expect(within(sections).getByRole('link', { name: 'Сроки' })).toHaveAttribute(
      'aria-current',
      'page',
    )
    expect(screen.getByRole('navigation', { name: 'Где вы' })).toHaveTextContent(
      'Бумаги и делаДела и срокиСроки',
    )
    await user.click(within(sections).getByRole('link', { name: /Задачи/ }))
    expect(router.state.location.pathname).toBe('/tasks')
    expect(router.state.location.search).toBe('?scope=mine')
  })

  it('puts the hub’s configuration pages in its «Настроить» menu', async () => {
    const { user, router } = renderApp({ modules: fake, path: '/money' })
    await ready()
    const tabs = screen.getByRole('navigation', { name: 'Разделы: Деньги' })
    expect(within(tabs).queryByRole('link', { name: 'Правила' })).toBeNull()
    await user.click(await within(tabs).findByRole('button', { name: 'Настроить' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Правила' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/money/rules'))
    expect(screen.getByTestId('hub-money')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('navigation', { name: 'Где вы' })).toHaveTextContent('ДеньгиПравила')
  })

  it('leaves out the tabs of the modules the member hid, and their counters', async () => {
    setTestPrefs({ hidden: ['cash'] })
    renderApp({ modules: fake, path: '/money' })
    await waitFor(() => expect(screen.getByTestId('hub-money')).toHaveTextContent('Деньги3'))
    // A hub of one tab has nothing to switch to; the configure menu stays.
    const tabs = screen.getByRole('navigation', { name: 'Разделы: Деньги' })
    expect(within(tabs).queryByRole('link', { name: /Наличные/ })).toBeNull()
  })
})

describe('«Избранное»', () => {
  it('carries the favorites this browser remembered and opens them from ⌘K', async () => {
    server.use(http.get('*/api/search/coverage', () => HttpResponse.json({ semantic: false })))
    localStorage.setItem(favoritesKey, JSON.stringify(['budget']))
    const { user, router } = renderApp({ modules: fake, path: '/?scope=mine' })
    await ready()
    fireEvent.keyDown(window, { key: 'k', metaKey: true })
    const palette = await screen.findByRole('dialog', { name: 'Поиск по всем записям' })
    const fav = within(palette).getByRole('group', { name: 'Избранное' })
    await user.click(within(fav).getByRole('option', { name: 'Бюджет' }))
    expect(router.state.location.pathname).toBe('/budget')
    expect(router.state.location.search).toBe('?scope=mine')
  })

  it('saves a pin from Settings over what the server had, not over defaults', async () => {
    setTestPrefs({ pinned: ['cash'] })
    const saved = savedPrefs()
    const { ShellPrefsCard } = await import('./ShellPrefsCard.tsx')
    const settings = testModule('settings', 'system', 10, 'Настройки', {
      routes: [{ path: 'settings', element: <ShellPrefsCard /> }],
    })
    const { user } = renderApp({
      modules: [...fake.filter((m) => m.id !== 'settings'), settings],
      path: '/settings',
    })
    const card = await screen.findByTestId('shell-prefs')
    const pin = within(card).getByTestId('shell-pin-budget')
    await waitFor(() => expect(pin).toBeEnabled())
    await user.click(pin)
    await waitFor(() => expect(saved).toEqual([{ pinned: ['cash', 'budget'], hidden: [] }]))
    // The hubs head the groups of the card.
    expect(card).toHaveTextContent('Деньги')
    expect(card).toHaveTextContent('План и капитал')
  })
})

describe('phone navigation', () => {
  it('has Главная · Входящие · ＋ · Деньги · Ещё with fixed labels', async () => {
    const { user, router } = renderApp({ modules: fake, path: '/' })
    await ready()
    const bar = screen.getByTestId('tabbar')
    expect(
      within(bar)
        .getAllByRole('link')
        .map((l) => l.textContent),
    ).toEqual(['Главная', 'Деньги53+'])
    // «Ещё» carries what waits in the hubs not on the bar (papers 3), and says where.
    const more = screen.getByTestId('tab-more')
    expect(more).toHaveTextContent('Ещё3')
    expect(more).toHaveAccessibleName('Ещё: Бумаги и дела 3')

    await user.click(more)
    const sheet = await screen.findByTestId('nav-sheet')
    expect(
      within(sheet)
        .getAllByRole('link')
        .map((l) => l.getAttribute('data-testid')),
    ).toEqual(['sheet-plan', 'sheet-papers', 'sheet-system'])
    expect(within(sheet).getByTestId('sheet-papers')).toHaveTextContent(
      'Документы · Дела и сроки · Здоровье',
    )
    // The profile part: whose data and the mask; the theme lives only in the profile menu.
    expect(within(sheet).getByRole('radiogroup', { name: 'Чьи данные' })).toBeInTheDocument()
    expect(within(sheet).getByRole('switch', { name: /Скрыть суммы/ })).toBeInTheDocument()
    expect(within(sheet).queryByRole('radiogroup', { name: 'Тема' })).toBeNull()
    await user.click(within(sheet).getByTestId('sheet-papers'))

    expect(router.state.location.pathname).toBe('/documents')
    await waitFor(() => expect(screen.queryByTestId('nav-sheet')).not.toBeInTheDocument())
    // The label stays «Ещё»; the bar marks it as where we are.
    expect(screen.getByTestId('tab-more')).toHaveTextContent('Ещё')
    expect(screen.getByTestId('tab-more')).toHaveAttribute('aria-current', 'page')
  })

  it('closes the sheet with Esc and returns the focus', async () => {
    const { user } = renderApp({ modules: fake, path: '/' })
    await ready()
    await user.click(screen.getByTestId('tab-more'))
    expect(await screen.findByTestId('nav-sheet')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByTestId('nav-sheet')).not.toBeInTheDocument())
    await waitFor(() => expect(screen.getByTestId('tab-more')).toHaveFocus())
  })

  it('opens quick add from «＋»', async () => {
    const { user, router } = renderApp({ modules: fake, path: '/' })
    await ready()
    await user.click(screen.getByRole('button', { name: 'Захват: чек, наличные, документ' }))
    const sheet = await screen.findByRole('dialog', { name: 'Быстро добавить' })
    await user.click(within(sheet).getByRole('button', { name: 'Наличные' }))
    // The cash sheet opens over the page it was asked on (?add=cash).
    expect(router.state.location.pathname).toBe('/')
    expect(router.state.location.search).toBe('?add=cash')
  })
})

describe('⌘K quick switcher', () => {
  it('lists matching places with their hub and opens one with Enter', async () => {
    server.use(
      http.get('*/api/search/coverage', () =>
        HttpResponse.json({ semantic: true, total: 1, embedded: 1, kinds: [] }),
      ),
      http.get('*/api/search', () => HttpResponse.json({ mode: 'hybrid', items: [] })),
    )
    const { user, router } = renderApp({ modules: fake, path: '/?scope=mine' })
    await ready()
    fireEvent.keyDown(window, { key: 'k', metaKey: true })
    const palette = await screen.findByRole('dialog', { name: 'Поиск по всем записям' })
    await user.type(within(palette).getByRole('combobox'), 'нал')

    const go = within(palette).getByRole('group', { name: 'Перейти' })
    const hits = within(go).getAllByRole('option')
    expect(hits[0]).toHaveAccessibleName('Наличные')
    expect(hits[0]).toHaveAccessibleDescription('Деньги')
    await user.keyboard('{Enter}')

    expect(router.state.location.pathname).toBe('/cash')
    expect(router.state.location.search).toBe('?scope=mine')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('lists a whole hub or group by its name', async () => {
    const { user } = renderApp({ modules: fake, path: '/' })
    await ready()
    await user.click(screen.getByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), 'дела и')
    const go = screen.getByRole('group', { name: 'Перейти' })
    const names = within(go)
      .getAllByRole('option')
      .map((o) => document.getElementById(o.getAttribute('aria-labelledby') ?? '')?.textContent)
    // The group «Дела и сроки» lists its sections.
    expect(names).toEqual(['Задачи', 'Сроки'])
  })
})
