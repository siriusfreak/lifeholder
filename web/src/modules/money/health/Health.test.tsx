import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { MoneySchema } from '../../../gen/lifeholder/common/v1/money_pb.ts'
import {
  AccountService,
  DebitAlertReason,
  type GetFeedHealthResponse as FeedHealth,
  GetFeedHealthResponseSchema,
  HealthStatus,
} from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { server, setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import type { Account } from '../../../test/restTypes.ts'
import { createTestTransport } from '../../../test/transport.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'
const SPOUSE = '00000000-0000-0000-0000-000000000002'
const eur = (amount: string) => ({ amount, currency: 'EUR' })

function account(over: Partial<Account>): Account {
  return {
    id: 'a1',
    owner_id: ME,
    is_mine: true,
    visibility: 'private',
    name: 'Musterbank Giro',
    bank_name: 'Musterbank',
    currency: 'EUR',
    source: 'enablebanking',
    balance: eur('929.50'),
    connection_status: 'active',
    last_synced_at: '2026-11-20T06:15:00Z',
    transaction_count: 42,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-11-20T06:15:00Z',
    ...over,
  }
}

const tsOf = (iso: string) => timestampFromDate(new Date(iso))
const money = (amount: string) => create(MoneySchema, eur(amount))

const health: FeedHealth = create(GetFeedHealthResponseSchema, {
  accounts: [
    {
      accountId: 'a1',
      isMine: true,
      shared: false,
      status: HealthStatus.DRIFT,
      checkedAt: tsOf('2026-11-20T06:15:00Z'),
      reported: money('929.50'),
      computed: money('950.00'),
      drift: money('-20.50'),
      duplicates: 2,
      monitored: true,
    },
    {
      accountId: 'a2',
      isMine: false,
      shared: true,
      status: HealthStatus.STALE,
      checkedAt: tsOf('2026-11-20T07:30:00Z'),
      staleSince: tsOf('2026-11-16T06:15:00Z'),
      duplicates: 0,
      monitored: true,
    },
    {
      accountId: 'a3',
      isMine: true,
      shared: false,
      status: HealthStatus.OK,
      checkedAt: tsOf('2026-11-20T07:30:00Z'),
      duplicates: 0,
      monitored: true,
    },
    // A statement-file account has no feed: no «feed OK» badge.
    {
      accountId: 'a4',
      isMine: true,
      shared: false,
      status: HealthStatus.OK,
      checkedAt: tsOf('2026-11-20T07:30:00Z'),
      duplicates: 0,
      monitored: false,
    },
  ],
  debits: [
    {
      id: 'd1',
      isMine: true,
      shared: false,
      accountId: 'a1',
      accountName: 'Musterbank Giro',
      transactionId: 't1',
      bookingDate: '2026-11-19',
      name: 'Taxfix Plus',
      amount: money('-49.00'),
      reason: DebitAlertReason.NEW_CREDITOR,
      returnBy: '2099-01-14',
      withMandate: true,
      dismissed: false,
    },
    {
      id: 'd2',
      isMine: false,
      shared: true,
      accountId: 'a2',
      accountName: 'Gemeinschaftskonto',
      transactionId: 't2',
      bookingDate: '2026-11-20',
      name: 'Telekom',
      amount: money('-119.97'),
      median: money('39.99'),
      reason: DebitAlertReason.AMOUNT_JUMP,
      returnBy: '2099-01-15',
      withMandate: true,
      dismissed: false,
    },
  ],
})

// The accounts list stays on its REST twin (AccountsTab); the guard is an in-memory AccountService.
function backend(feed: FeedHealth = health) {
  const posts: string[] = []
  const transport = createTestTransport((router) =>
    router.service(AccountService, {
      getFeedHealth: () => feed,
      acceptAccountBalance: (req) => {
        posts.push(`accept/${req.id}`)
        return {}
      },
      dismissDebitAlert: (req) => {
        posts.push(`dismiss/${req.id}`)
        return {}
      },
    }),
  )
  server.use(
    http.get('*/api/finance/accounts', () =>
      HttpResponse.json([
        account({}),
        account({
          id: 'a2',
          owner_id: SPOUSE,
          is_mine: false,
          visibility: 'household',
          name: 'Gemeinschaftskonto',
        }),
        account({ id: 'a3', name: 'ING Extra' }),
        account({ id: 'a4', name: 'Sparkasse CSV', source: 'file' }),
      ]),
    ),
  )
  return { posts, transport }
}

describe('Bank feed guard', () => {
  it('shows each account’s feed health and accepts a balance', async () => {
    const { posts, transport } = backend()
    const { user } = renderApp({ path: '/money/accounts', transport })
    const badges = await screen.findAllByTestId('account-health')
    expect(badges.map((b) => b.getAttribute('data-status'))).toEqual(['drift', 'stale', 'ok'])
    expect(within(badges[0] as HTMLElement).getByTestId('account-health-chip')).toHaveTextContent(
      /расхождение\s[−-]20,50\s€/,
    )
    expect(
      within(badges[0] as HTMLElement).getByTestId('account-health-duplicates'),
    ).toHaveTextContent('возможные дубли: 2')
    expect(badges[1]).toHaveTextContent('нет синхронизации с 16.11.2026')
    // Only the owner of a drifting account accepts its balance.
    expect(within(badges[1] as HTMLElement).queryByTestId('account-health-accept')).toBeNull()
    expect(badges[2]).toHaveTextContent('лента в порядке')
    await user.click(within(badges[0] as HTMLElement).getByTestId('account-health-accept'))
    await waitFor(() => expect(posts).toContain('accept/a1'))
  })

  it('lists unusual debits with the refund deadline and dismisses the owner’s', async () => {
    const { posts, transport } = backend()
    const { user } = renderApp({ path: '/money/accounts', transport })
    const card = await screen.findByTestId('debit-watch')
    const rows = within(card).getAllByTestId('debit-alert')
    expect(rows).toHaveLength(2)
    expect(within(rows[0] as HTMLElement).getByTestId('debit-reason')).toHaveTextContent(
      'новый получатель',
    )
    expect(within(rows[0] as HTMLElement).getByTestId('debit-return-by')).toHaveTextContent(
      'вернуть до 14.01.2099',
    )
    expect(within(rows[1] as HTMLElement).getByTestId('debit-reason')).toHaveTextContent(
      /больше обычного \(обычно 39,99\s€\)/,
    )
    expect(rows[1]).toHaveTextContent('общий счёт')
    // The spouse's joint-account finding: seen, but only its owner dismisses it.
    expect(within(rows[1] as HTMLElement).queryByTestId('debit-dismiss')).toBeNull()
    expect(within(rows[0] as HTMLElement).getByTestId('debit-open')).toHaveAttribute(
      'href',
      expect.stringContaining('open=transaction%3At1'),
    )
    await user.click(within(rows[0] as HTMLElement).getByTestId('debit-dismiss'))
    await waitFor(() => expect(posts).toContain('dismiss/d1'))
  })

  it('shows nothing when there is nothing to check', async () => {
    const { transport } = backend(create(GetFeedHealthResponseSchema, {}))
    renderApp({ path: '/money/accounts', transport })
    await screen.findAllByTestId('account-row')
    expect(screen.queryByTestId('debit-watch')).toBeNull()
    expect(screen.queryByTestId('account-health')).toBeNull()
  })
})
