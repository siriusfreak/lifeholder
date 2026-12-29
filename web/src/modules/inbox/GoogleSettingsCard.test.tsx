import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { createElement } from 'react'
import { beforeEach, describe, expect, it } from 'vitest'
import { defineModule } from '../../app/module.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { GoogleSettingsCard } from './GoogleSettingsCard.tsx'
import { messages } from './i18n.ts'
import { googleAccount, mailHandlers } from './mailTestData.ts'

setupMswServer()
beforeEach(() => server.use(...mailHandlers()))

// The card belongs on the Settings page (mounted by the shell's settings module); here it gets a
// route of its own inside the real app shell.
const cardModule = defineModule({
  id: 'googlecard',
  messages,
  navLabelKey: 'nav.title',
  icon: 'gear',
  order: 1,
  hub: 'system',
  scope: 'household',
  path: '/settings',
  routes: [{ path: 'settings', element: createElement(GoogleSettingsCard) }],
  eventKinds: { 'mail.*': [['google']] },
})

function render(path = '/settings') {
  return renderApp({ path, modules: [cardModule] })
}

describe('GoogleSettingsCard', () => {
  it('shows the account, per-capability consent links and syncs on demand', async () => {
    let synced = false
    server.use(
      http.post('*/api/google/sync', () => {
        synced = true
        return new HttpResponse(null, { status: 202 })
      }),
    )
    const { user } = render()
    const card = await screen.findByTestId('google-card')
    await waitFor(() => expect(card).toHaveTextContent('owner@example.com'))
    expect(within(card).getByTestId('google-status')).toHaveTextContent('подключено')
    expect(within(card).getByTestId('google-cap-gmail')).toHaveTextContent('есть доступ')
    expect(within(card).getByTestId('google-cap-drive')).toHaveTextContent('нет доступа')
    expect(within(card).getByTestId('google-connect-drive')).toHaveAttribute(
      'href',
      '/api/google/connect?scopes=drive',
    )
    expect(within(card).getByTestId('google-connect-gmail')).toHaveTextContent('Переподключить')
    expect(within(card).getByTestId('google-sync')).toHaveTextContent('Загружено писем: 1200')
    await user.click(within(card).getByTestId('google-sync-now'))
    await waitFor(() => expect(synced).toBe(true))
  })

  it('says only a problem: the last error, or that it never synced; nothing when fine', async () => {
    render()
    const card = await screen.findByTestId('google-card')
    await waitFor(() => expect(card).toHaveTextContent('owner@example.com'))
    expect(within(card).queryByTestId('google-issue')).toBeNull()
    expect(card).not.toHaveTextContent('синхронизировано')
  })

  it('shows the last sync error on the card', async () => {
    server.use(
      http.get('*/api/google/account', () =>
        HttpResponse.json(googleAccount({ last_error: 'dial tcp: connection refused' })),
      ),
    )
    render()
    const issue = await screen.findByTestId('google-issue')
    expect(issue).toHaveTextContent('Последняя ошибка:')
    expect(issue).toHaveAttribute('title', 'dial tcp: connection refused')
  })

  it('says a linked account has not synced yet', async () => {
    server.use(
      http.get('*/api/google/account', () => {
        const { last_sync_at: _, ...never } = googleAccount()
        return HttpResponse.json(never)
      }),
    )
    render()
    expect(await screen.findByTestId('google-issue')).toHaveTextContent('ещё не синхронизировался')
  })

  it('shows the re-auth banner with a reconnect for every granted capability', async () => {
    server.use(
      http.get('*/api/google/account', () =>
        HttpResponse.json(
          googleAccount({ status: 'needs_reauth', capabilities: ['gmail', 'calendar'] }),
        ),
      ),
    )
    render()
    const banner = await screen.findByTestId('google-reauth')
    expect(within(banner).getByRole('link')).toHaveAttribute(
      'href',
      '/api/google/connect?scopes=gmail,calendar',
    )
    expect(screen.getByTestId('google-status')).toHaveTextContent('нужен повторный вход')
    expect(screen.getByTestId('google-sync-now')).toBeDisabled()
  })

  it('reports the callback outcome', async () => {
    render('/settings?google_error=linked_to_other')
    expect(await screen.findByTestId('google-callback')).toHaveTextContent(
      'уже подключён у другого члена семьи',
    )
  })

  it('reports missing capabilities after a partial consent', async () => {
    render('/settings?google=partial&missing=drive')
    expect(await screen.findByTestId('google-callback')).toHaveTextContent('без доступа к: Drive')
  })

  it('disconnects after confirmation', async () => {
    let deleted = false
    server.use(
      http.delete('*/api/google/account', () => {
        deleted = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = render()
    const button = await screen.findByRole('button', { name: 'Отключить' })
    await user.click(button)
    await cancelIn(user, 'Отключить Google?')
    expect(deleted).toBe(false)
    await user.click(button)
    await confirmIn(
      user,
      'Отключить Google?',
      'Отключить',
      'Письма и их вложения будут удалены из Lifeholder; чеки, заказы и документы останутся.',
    )
    await waitFor(() => expect(deleted).toBe(true))
  })

  it('says so when the server has no Google client', async () => {
    server.use(
      http.get('*/api/google/account', () =>
        HttpResponse.json({ configured: false, linked: false, capabilities: [] }),
      ),
    )
    render()
    expect(await screen.findByTestId('google-not-configured')).toBeInTheDocument()
  })
})
