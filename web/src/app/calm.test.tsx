import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, describe, expect, it } from 'vitest'
import { createFormatters } from '../i18n/format.ts'
import { useLocale } from '../i18n/I18nProvider.tsx'
import { defineMessages } from '../i18n/messages.ts'
import { failPrefsRead, savedPrefs, setTestPrefs } from '../test/identity.ts'
import { server, setupMswServer, testMe } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import type { HubId } from './hubs.ts'
import { defineModule, type ModuleManifest } from './module.ts'
import { FAVORITES_KEY } from './nav.tsx'
import { isPrivacyShortcut, PRIVACY_KEY } from './privacy.tsx'

setupMswServer()

afterEach(() => {
  localStorage.clear()
  delete document.documentElement.dataset.privacy
})

function Amounts() {
  const { fmt } = useLocale()
  return (
    <p data-testid="amounts">
      {fmt.money('1234.56')} | {fmt.money('-7.10', 'USD')}
    </p>
  )
}

function testModule(
  id: string,
  hub: HubId,
  order: number,
  ru: string,
  extra: Partial<ModuleManifest> = {},
): ModuleManifest {
  const element = id === 'money' ? <Amounts /> : <p data-testid="page">{id}</p>
  return {
    ...defineModule({
      id,
      messages: defineMessages({ ru: { 'nav.title': ru }, en: { 'nav.title': id } }),
      navLabelKey: 'nav.title',
      icon: 'doc',
      hub,
      order,
      scope: 'scoped',
      path: id === 'today' ? '/' : `/${id}`,
      routes: id === 'today' ? [{ index: true, element }] : [{ path: id, element }],
      eventKinds: {},
    }),
    ...extra,
  }
}

const fake = [
  testModule('today', 'home', 10, 'Сегодня'),
  testModule('overview', 'home', 20, 'Обзор'),
  testModule('tasks', 'papers', 20, 'Задачи'),
  testModule('money', 'money', 10, 'Деньги'),
  testModule('cash', 'money', 20, 'Наличные'),
  testModule('invest', 'plan', 10, 'Инвестиции', { useNavCount: () => 4 }),
  testModule('documents', 'papers', 10, 'Документы'),
  testModule('settings', 'system', 10, 'Настройки'),
]

const privacyButton = (name: RegExp) => screen.findByRole('button', { name })

describe('privacy mode', () => {
  it('masks every amount, follows Alt+Shift+H and is remembered on this device', async () => {
    const { user } = renderApp({ modules: fake, path: '/money' })
    const amounts = await screen.findByTestId('amounts')
    expect(amounts.textContent).toMatch(/1\s?234,56\s€/)

    await user.click(await privacyButton(/^Скрыть суммы/))
    expect(amounts.textContent).toMatch(/^•••\s€ \| •••\s?\$$/)
    expect(amounts.textContent).not.toMatch(/\d/)
    expect(document.documentElement.dataset.privacy).toBe('on')
    expect(localStorage.getItem(PRIVACY_KEY)).toBe('on')
    expect(await privacyButton(/^Показать суммы/)).toHaveAttribute('aria-pressed', 'true')

    fireEvent.keyDown(window, { code: 'KeyH', key: 'Ó', altKey: true, shiftKey: true })
    expect(amounts.textContent).toMatch(/1\s?234,56/)
    expect(document.documentElement.dataset.privacy).toBeUndefined()
    expect(localStorage.getItem(PRIVACY_KEY)).toBeNull()
  })

  it('starts hidden when this device chose it', async () => {
    localStorage.setItem(PRIVACY_KEY, 'on')
    renderApp({ modules: fake, path: '/money' })
    expect((await screen.findByTestId('amounts')).textContent).toMatch(/^•••\s€/)
  })

  it('matches only the shortcut', () => {
    const k = { code: 'KeyH', altKey: true, shiftKey: true, ctrlKey: false, metaKey: false }
    expect(isPrivacyShortcut(k)).toBe(true)
    expect(isPrivacyShortcut({ ...k, metaKey: true })).toBe(false)
    expect(isPrivacyShortcut({ ...k, shiftKey: false })).toBe(false)
    expect(isPrivacyShortcut({ ...k, code: 'KeyJ' })).toBe(false)
  })

  it('formats a mask without digits for any currency', () => {
    const en = createFormatters('en', { maskMoney: true })
    expect(en.money('99999.99')).toBe('€•••')
    expect(en.money(12, 'JPY')).not.toMatch(/\d/)
    expect(createFormatters('ru', { maskMoney: true }).money('5')).toMatch(/^•••\s€$/)
    expect(createFormatters('ru').money('5')).toMatch(/5,00\s€/)
    // A money quantity without its sign (€/m², FX amount) is masked too; plain numbers are not.
    expect(createFormatters('ru', { maskMoney: true }).amount(12.5, 2)).toBe('•••')
    expect(createFormatters('ru').amount(12.5, 2)).toBe('12,50')
    expect(createFormatters('ru', { maskMoney: true }).number(12.5, 2)).toBe('12,50')
  })
})

describe('per-member navigation', () => {
  it('hides the modules the member hid from the hubs, the bar and their counters', async () => {
    setTestPrefs({ pinned: ['documents'], hidden: ['invest', 'cash'] })
    renderApp({ modules: fake, path: '/money' })
    await screen.findByRole('button', { name: 'Профиль: Вера' })
    // «План и капитал» had only investments: the hub goes, with its counter.
    await waitFor(() => expect(screen.queryByTestId('hub-plan')).not.toBeInTheDocument())
    expect(screen.queryByRole('link', { name: 'Наличные' })).not.toBeInTheDocument()
    expect(screen.getByTestId('tab-more')).not.toHaveTextContent('4')
  })

  it('carries the favorites this browser remembered over to the server on the first change', async () => {
    localStorage.setItem(`${FAVORITES_KEY}.${testMe.id}`, JSON.stringify(['tasks']))
    const saved = savedPrefs()
    const { user } = renderApp({ path: '/system/settings' })
    const card = await screen.findByTestId('shell-prefs')
    const pin = within(card).getByTestId('shell-pin-documents')
    await waitFor(() => expect(pin).toBeEnabled())
    // The remembered favorites are read once the member is known, which can come after the prefs.
    await waitFor(() =>
      expect(within(card).getByTestId('shell-pin-tasks')).toHaveAttribute('aria-pressed', 'true'),
    )
    await user.click(pin)
    await waitFor(() => expect(saved).toEqual([{ pinned: ['tasks', 'documents'], hidden: [] }]))
  })

  it('never saves over preferences it could not read', async () => {
    failPrefsRead()
    const saved = savedPrefs()
    const { user } = renderApp({ path: '/system/settings' })
    const card = await screen.findByTestId('shell-prefs')
    const pin = within(card).getByTestId('shell-pin-documents')
    await new Promise((r) => setTimeout(r, 20))
    expect(pin).toBeDisabled()
    await user.click(pin)
    await new Promise((r) => setTimeout(r, 20))
    expect(saved).toEqual([])
  })

  it('edits visibility and pins from Settings → «Мой экран»', async () => {
    const saved = savedPrefs()
    server.use(
      http.get('*/api/documents/pdf-passwords', () =>
        HttpResponse.json({ items: [], configured: false }),
      ),
    )
    const { user } = renderApp({ path: '/system/settings' })
    const card = await screen.findByTestId('shell-prefs')
    await waitFor(() => expect(within(card).getByTestId('shell-show-invest')).toBeEnabled())
    expect(within(card).getByTestId('shell-show-settings')).toBeDisabled()
    // No landing choice any more: «/» is the home page for everyone.
    expect(within(card).queryByTestId('shell-landing-today')).toBeNull()

    await user.click(within(card).getByTestId('shell-show-invest'))
    await user.click(within(card).getByTestId('shell-pin-tax'))
    await waitFor(() => expect(saved).toHaveLength(2))
    expect(saved[1]).toEqual({ pinned: ['tax'], hidden: ['invest'] })

    await user.click(within(card).getByTestId('shell-privacy'))
    expect(document.documentElement.dataset.privacy).toBe('on')
  })
})
