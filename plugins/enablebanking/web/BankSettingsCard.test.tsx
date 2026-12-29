import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { defineModule } from '../../app/module.ts'
import { messages } from '../../modules/money/pluginApi.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { BankStatus } from '../../test/restTypes.ts'
import { BankSettingsCard } from './BankSettingsCard.tsx'

setupMswServer()

const inDays = (n: number) => new Date(Date.now() + n * 86_400_000 + 3_600_000).toISOString()

interface Seen {
  posts: { url: string; body: unknown }[]
}

// The bank endpoints the card reads and writes (money's routes: the plugin is the API client).
function useBank(opts: { bank?: Partial<BankStatus> } = {}): Seen {
  const seen: Seen = { posts: [] }
  const bank: BankStatus = { configured: true, connections: [], links: [], ...opts.bank }
  server.use(
    http.get('*/api/finance/bank/status', () => HttpResponse.json(bank)),
    http.get('*/api/finance/bank/aspsps', () =>
      HttpResponse.json([
        { name: 'Sparkasse Emsland', country: 'DE' },
        { name: 'N26', country: 'DE', beta: true },
        { name: 'DKB', country: 'DE', max_consent_days: 180 },
        { name: 'Beispielsparkasse', country: 'DE' },
        { name: 'Ärzte- und Apothekerbank', country: 'DE' },
      ]),
    ),
    http.post('*/api/finance/bank/links', async ({ request }) => {
      const body = await request.json()
      seen.posts.push({ url: 'links', body })
      return HttpResponse.json(
        { attempt_id: 'l2', url: 'https://tilisy.example/auth/2' },
        { status: 201 },
      )
    }),
  )
  return seen
}

describe('BankSettingsCard', () => {
  const settingsModule = defineModule({
    id: 'banktest',
    messages,
    navLabelKey: 'nav.title',
    icon: 'card',
    order: 1,
    hub: 'home',
    scope: 'household',
    path: '/banktest',
    routes: [{ path: 'banktest', element: <BankSettingsCard /> }],
    eventKinds: { 'finance.*': [['finance']] },
  })

  it('shows connections with consent state and renews an expiring one', async () => {
    const seen = useBank({
      bank: {
        connections: [
          {
            id: 'c1',
            bank_name: 'DKB',
            country: 'DE',
            status: 'active',
            valid_until: inDays(9),
            accounts: ['DKB общий', 'ING мой'],
            created_at: '2026-05-01T00:00:00Z',
          },
        ],
      },
    })
    const { user } = renderApp({ path: '/banktest', modules: [settingsModule] })
    const row = await screen.findByTestId('bank-settings-row')
    expect(row).toHaveTextContent('DKB общий · ING мой')
    expect(within(row).getByTestId('consent-chip')).toHaveTextContent('истекает через 9 дн.')
    await user.click(within(row).getByTestId('bank-renew'))
    expect(await screen.findByTestId('bank-open')).toHaveAttribute(
      'href',
      'https://tilisy.example/auth/2',
    )
    expect(seen.posts).toContainEqual({ url: 'links', body: { bank_name: 'DKB', country: 'DE' } })
  })

  it('revokes a bank login only after the dialog says the data stays', async () => {
    useBank({
      bank: {
        connections: [
          {
            id: 'c1',
            bank_name: 'DKB',
            country: 'DE',
            status: 'active',
            valid_until: inDays(90),
            accounts: ['DKB общий'],
            created_at: '2026-05-01T00:00:00Z',
          },
        ],
      },
    })
    let revoked = ''
    server.use(
      http.delete('*/api/finance/bank/connections/:id', ({ params }) => {
        revoked = String(params.id)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/banktest', modules: [settingsModule] })
    const row = await screen.findByTestId('bank-settings-row')
    const off = within(row).getByRole('button', { name: 'Отключить' })
    await user.click(off)
    await cancelIn(user, 'Отключить доступ к банку?')
    expect(revoked).toBe('')
    await user.click(off)
    await confirmIn(user, 'Отключить доступ к банку?', 'Отключить', 'Счета и транзакции останутся.')
    await waitFor(() => expect(revoked).toBe('c1'))
  })

  it('lists one row per bank login with its accounts, its health in «Источники»', async () => {
    useBank({
      bank: {
        connections: [
          {
            id: 'new',
            bank_name: 'Beispielsparkasse',
            country: 'DE',
            status: 'active',
            valid_until: inDays(90),
            accounts: ['Giro …1234'],
            last_synced_at: '2026-11-20T13:30:00Z',
            created_at: '2026-11-20T14:20:00Z',
          },
          {
            id: 'old',
            bank_name: 'Beispielsparkasse',
            country: 'DE',
            status: 'active',
            valid_until: inDays(90),
            accounts: [],
            created_at: '2026-11-20T14:00:00Z',
          },
          {
            id: 'lone',
            bank_name: 'Klarna',
            country: 'DE',
            status: 'active',
            valid_until: inDays(90),
            accounts: [],
            created_at: '2026-11-20T14:07:00Z',
          },
        ],
      },
    })
    renderApp({ path: '/banktest', modules: [settingsModule] })
    await waitFor(() => expect(screen.getAllByTestId('bank-settings-row')).toHaveLength(2))
    const [sparkasse, klarna] = screen.getAllByTestId('bank-settings-row')
    expect(sparkasse).toHaveTextContent('Giro …1234')
    expect(sparkasse).not.toHaveTextContent('синхронизировано')
    expect(klarna).toHaveTextContent('нет счетов — переподключите')
    expect(screen.getByTestId('health-link-bank')).toHaveAttribute(
      'href',
      '/system/sources?source=bank',
    )
  })

  it('offers to connect when nothing is linked', async () => {
    useBank()
    renderApp({ path: '/banktest', modules: [settingsModule] })
    expect(await screen.findByTestId('bank-settings-connect')).toHaveTextContent('Подключить')
    // The picker with its country choice is right there too.
    const connect = await screen.findByTestId('bank-connect')
    expect(within(connect).getByTestId('bank-country')).toHaveValue('DE')
  })

  it('asks the bank’s login name again to renew', async () => {
    const seen = useBank({
      bank: {
        connections: [
          {
            id: 'c2',
            bank_name: 'Musterbank Direkt',
            country: 'DE',
            status: 'active',
            valid_until: inDays(5),
            accounts: ['Musterbank'],
            created_at: '2026-05-01T00:00:00Z',
          },
        ],
      },
    })
    server.use(
      http.get('*/api/finance/bank/aspsps', () =>
        HttpResponse.json([
          {
            name: 'Musterbank Direkt',
            country: 'DE',
            beta: true,
            credentials: [{ name: 'userId', title: 'Login Name', required: true }],
          },
        ]),
      ),
    )
    const { user } = renderApp({ path: '/banktest', modules: [settingsModule] })
    const row = await screen.findByTestId('bank-settings-row')
    const renew = within(row).getByTestId('bank-renew')
    await waitFor(() => expect(renew).toBeEnabled())
    await user.click(renew)
    await user.type(await within(row).findByTestId('bank-credential-userId'), 'max.m')
    await user.click(renew)
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'links',
        body: { bank_name: 'Musterbank Direkt', country: 'DE', credentials: { userId: 'max.m' } },
      }),
    )
  })
})
