import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { modules } from '../../modules/registry.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { BrokerSettingsCard } from './BrokerSettingsCard.tsx'

setupMswServer()

// The card is mounted by the Settings page; here it gets a route of its own.
const host = defineModule({
  id: 'broker-card-host',
  messages: defineMessages({ ru: { t: 'Тест' }, en: { t: 'Test' } }),
  navLabelKey: 't',
  icon: 'gear',
  order: 999,
  hub: 'system',
  scope: 'household',
  path: '/broker-card',
  routes: [{ path: 'broker-card', Component: BrokerSettingsCard }],
  eventKinds: {},
})

function render() {
  return renderApp({ path: '/broker-card', modules: [...modules, host] })
}

const conn = (over: Record<string, unknown> = {}) => ({
  id: 'c1',
  label: '',
  query_id: '987654',
  status: 'active',
  accounts: [],
  created_at: '2026-11-01T10:00:00Z',
  ...over,
})

describe('BrokerSettingsCard', () => {
  it('connects IBKR with token and query id and never shows the token again', async () => {
    let state: Record<string, unknown> = { connected: false, schedule: '06:05', connections: [] }
    let sent: unknown
    server.use(
      http.get('*/api/invest/ibkr', () => HttpResponse.json(state)),
      http.post('*/api/invest/ibkr/connections', async ({ request }) => {
        sent = await request.json()
        const c = conn()
        state = {
          connected: true,
          query_id: '987654',
          status: 'active',
          schedule: '06:05',
          connections: [c],
        }
        return HttpResponse.json(c, { status: 201 })
      }),
    )
    const { user } = render()
    expect(await screen.findByTestId('settings-ibkr-state')).toHaveTextContent('не подключено')
    expect(screen.getByTestId('settings-tr')).toHaveTextContent('Transaktionsexport')
    expect(screen.getByTestId('settings-ibkr-hint')).toHaveTextContent('Flex Queries')
    await user.click(screen.getByTestId('settings-ibkr-add'))
    const save = screen.getByTestId('settings-ibkr-save')
    expect(save).toBeDisabled()
    await user.type(screen.getByTestId('settings-ibkr-token'), '123456789012345678901234')
    // The query name instead of its numeric id: the button stays off and says why.
    await user.type(screen.getByTestId('settings-ibkr-query'), 'lifeholder')
    expect(save).toBeDisabled()
    expect(screen.getByTestId('settings-ibkr-query-hint')).toHaveTextContent('числовой Query ID')
    await user.clear(screen.getByTestId('settings-ibkr-query'))
    await user.type(screen.getByTestId('settings-ibkr-query'), '987654')
    expect(screen.queryByTestId('settings-ibkr-query-hint')).not.toBeInTheDocument()
    await user.click(save)
    await waitFor(() =>
      expect(sent).toEqual({ token: '123456789012345678901234', query_id: '987654' }),
    )
    expect(await screen.findByTestId('settings-ibkr-conn')).toHaveTextContent('ежедневно 06:05')
    expect(screen.queryByTestId('settings-ibkr-form')).not.toBeInTheDocument()
    expect(screen.getByTestId('settings-ibkr-detail')).toHaveTextContent('Query 987654')
    expect(screen.getByTestId('settings-ibkr-add')).toHaveTextContent('Добавить ещё счёт IBKR')
    expect(document.body).not.toHaveTextContent('123456789012345678901234')
  })

  it('lists several IBKR logins with their accounts, syncs, renames and removes one', async () => {
    let conns = [
      conn({
        id: 'c1',
        label: 'Основной',
        accounts: [
          { account_ref: 'U1000001', account_id: 'a1', label: 'IBKR U1000001' },
          { account_ref: 'U2000002', account_id: 'a2', label: 'Пенсионный' },
        ],
        last_sync_at: '2026-11-20T05:05:00Z',
        covered_from: '2025-01-01',
        covered_to: '2026-11-19',
      }),
      conn({
        id: 'c2',
        query_id: '222',
        status: 'needs_token',
        error_code: 'token_invalid',
        accounts: [{ account_ref: 'U3000003', account_id: 'a3', label: 'IBKR U3000003' }],
      }),
    ]
    const synced: string[] = []
    let patched: unknown
    server.use(
      http.get('*/api/invest/ibkr', () =>
        HttpResponse.json({ connected: true, schedule: '06:05', connections: conns }),
      ),
      http.post('*/api/invest/ibkr/connections/:id/sync', ({ params }) => {
        synced.push(String(params.id))
        return HttpResponse.json(
          {
            id: 'r1',
            is_mine: true,
            visibility: 'private',
            source: 'ibkr_flex',
            status: 'queued',
            filename: '',
            added: 0,
            duplicates: 0,
            skipped: 0,
            created_at: '2026-11-20T10:00:00Z',
          },
          { status: 202 },
        )
      }),
      http.patch('*/api/invest/ibkr/connections/:id', async ({ params, request }) => {
        patched = await request.json()
        conns = conns.map((c) => (c.id === params.id ? { ...c, label: 'Второй логин' } : c))
        return HttpResponse.json(conns.find((c) => c.id === params.id))
      }),
      http.delete('*/api/invest/ibkr/connections/:id', ({ params }) => {
        conns = conns.filter((c) => c.id !== params.id)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = render()
    const rows = await screen.findAllByTestId('settings-ibkr-conn')
    expect(rows).toHaveLength(2)
    const [first, second] = rows as [HTMLElement, HTMLElement]
    expect(within(first).getByTestId('settings-ibkr-name')).toHaveTextContent('Основной')
    expect(within(first).getByTestId('settings-ibkr-detail')).toHaveTextContent(
      'счета: IBKR U1000001, Пенсионный',
    )
    expect(within(first).getByTestId('settings-ibkr-detail')).toHaveTextContent('загружено')
    expect(within(first).getByTestId('settings-ibkr-state')).toHaveTextContent('ежедневно 06:05')
    // A connection without a label is named by its accounts; its own state shows.
    expect(within(second).getByTestId('settings-ibkr-name')).toHaveTextContent('IBKR U3000003')
    expect(within(second).getByTestId('settings-ibkr-state')).toHaveTextContent('нужен новый токен')

    await user.click(within(first).getByTestId('settings-ibkr-sync'))
    await waitFor(() => expect(synced).toEqual(['c1']))
    expect(await within(first).findByTestId('settings-ibkr-sync-queued')).toBeInTheDocument()

    // Renaming keeps the token (none typed) and the query id.
    await user.click(within(second).getByTestId('settings-ibkr-edit'))
    const form = within(second).getByTestId('settings-ibkr-form')
    await user.type(within(form).getByTestId('settings-ibkr-label'), 'Второй логин')
    await user.click(within(form).getByTestId('settings-ibkr-save'))
    await waitFor(() => expect(patched).toEqual({ label: 'Второй логин' }))
    await waitFor(() =>
      expect(screen.getAllByTestId('settings-ibkr-name')[1]).toHaveTextContent('Второй логин'),
    )

    await user.click(within(second).getByTestId('settings-ibkr-remove'))
    await user.click(within(second).getByTestId('settings-ibkr-remove-confirm'))
    await waitFor(() => expect(screen.getAllByTestId('settings-ibkr-conn')).toHaveLength(1))
  })

  it('shows a server error from saving', async () => {
    server.use(
      http.get('*/api/invest/ibkr', () =>
        HttpResponse.json({ connected: false, schedule: '06:05' }),
      ),
      http.post('*/api/invest/ibkr/connections', () =>
        HttpResponse.json(
          { type: 'about:blank', title: 'Unavailable', status: 503, code: 'not_configured' },
          { status: 503 },
        ),
      ),
    )
    const { user } = render()
    await user.click(await screen.findByTestId('settings-ibkr-add'))
    await user.type(screen.getByTestId('settings-ibkr-token'), '123456789012345678901234')
    await user.type(screen.getByTestId('settings-ibkr-query'), '1')
    await user.click(screen.getByTestId('settings-ibkr-save'))
    expect(await screen.findByTestId('settings-ibkr-error')).toHaveTextContent(
      'на сервере не настроен этот импорт',
    )
  })
})
