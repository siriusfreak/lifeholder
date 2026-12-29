import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import { DebitAlertReason, HealthStatus } from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { RuleStatus } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { LinkKind } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import { PaidMethod } from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import {
  ExpectationKind,
  StorySchema,
  StoryStatus,
} from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import { BulkOpKind } from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { hubTab } from '../../../test/shell.ts'
import {
  type FinanceFixtures,
  type FinanceImpl,
  financeServer,
  type RestCategory,
  type RestReceipt,
  type RestTransaction,
} from '../financeTestServer.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'

const categories: RestCategory[] = [
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  {
    key: 'household',
    kind: 'expense',
    name_de: 'Haushalt',
    name_ru: 'Хозяйство',
    name_en: 'Household',
  },
  { key: 'health', kind: 'expense', name_de: 'Gesundheit', name_ru: 'Здоровье', name_en: 'Health' },
]

function tx(id: string, over: Partial<RestTransaction>): RestTransaction {
  return {
    id,
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    account_id: 'a1',
    account_name: 'Musterbank общий',
    booking_date: '2026-11-20',
    amount: { amount: '-10.00', currency: 'EUR' },
    counterparty: '',
    display_name: '',
    purpose: 'Kartenzahlung',
    merchant: id,
    needs_review: true,
    is_transfer: false,
    source: 'camt053',
    created_at: '2026-11-20T10:00:00Z',
    ...over,
  }
}

const queue: RestTransaction[] = [
  tx('t1', {
    merchant: 'Amazon EU',
    amount: { amount: '-46.99', currency: 'EUR' },
    suggested_category: 'household',
  }),
  tx('t2', {
    merchant: 'Rossmann',
    amount: { amount: '-23.49', currency: 'EUR' },
    suggested_category: 'household',
  }),
  tx('t3', {
    merchant: 'Apotheke am Markt',
    amount: { amount: '-32.00', currency: 'EUR' },
    booking_date: '2026-11-19',
    suggested_category: 'health',
  }),
  tx('t4', {
    merchant: 'PayPal Kleinanzeigen',
    amount: { amount: '-120.00', currency: 'EUR' },
    booking_date: '2026-11-19',
  }),
]

const receipt: RestReceipt = {
  id: '11111111-1111-1111-1111-111111111111',
  source: 'document',
  owner_id: ME,
  owner_name: 'Анна',
  is_mine: true,
  visibility: 'household',
  kind: 'receipt',
  merchant: 'REWE',
  date: '2026-11-24',
  total: { amount: '62.40', currency: 'EUR' },
  order_ref: '',
  items: [],
  status: 'unmatched',
  manual: false,
  transactions: [],
  candidates: [
    {
      id: '22222222-2222-2222-2222-222222222222',
      booking_date: '2026-11-24',
      amount: { amount: '-62.40', currency: 'EUR' },
      name: 'REWE Markt',
      account_name: 'Musterbank общий',
    },
  ],
  documents: [],
}

function setup(fx: FinanceFixtures = {}, impl: FinanceImpl = {}) {
  return financeServer(
    {
      categories,
      transactions: queue,
      summary: { review: queue.length },
      receipts: [receipt],
      rules: [
        {
          id: 'r1',
          owner_id: ME,
          is_mine: true,
          visibility: 'household',
          name: '',
          field: 'merchant',
          op: 'contains',
          value: 'Lieferando',
          category: 'groceries',
          status: 'suggested',
          direction: 'any',
          priority: 0,
          hits: 0,
          created_at: '2026-11-01T00:00:00Z',
        },
      ],
      ...fx,
    },
    {
      links: {
        listLinkSuggestions: () => ({
          suggestions: [
            {
              kind: LinkKind.DUPLICATE,
              a: {
                id: 'd1',
                name: 'Netflix',
                bookingDate: '2026-11-03',
                accountName: 'Musterbank',
              },
              b: { id: 'd2', name: 'Netflix', bookingDate: '2026-11-03', accountName: 'PayPal' },
            },
          ],
        }),
      },
      stories: {
        listStories: (req) => {
          expect(req.status).toBe(StoryStatus.OPEN)
          return {
            stories: [
              create(StorySchema, {
                id: 's1',
                anchorId: 't9',
                title: 'Возврат Zalando',
                status: StoryStatus.OPEN,
                net: { amount: '-59.90', currency: 'EUR' },
                expectations: [
                  {
                    kind: ExpectationKind.REFUND,
                    amount: { amount: '59.90', currency: 'EUR' },
                    counterparty: 'Zalando',
                  },
                ],
              }),
              // Nothing expected: not a question for the queue.
              create(StorySchema, { id: 's2', title: 'Ужин', status: StoryStatus.OPEN }),
            ],
          }
        },
      },
      accounts: {
        getFeedHealth: () => ({
          accounts: [
            {
              accountId: 'a1',
              isMine: true,
              status: HealthStatus.DRIFT,
              monitored: true,
              drift: { amount: '-12.00', currency: 'EUR' },
            },
            { accountId: 'a2', isMine: true, status: HealthStatus.OK, monitored: true },
          ],
          debits: [
            {
              id: 'x1',
              isMine: true,
              accountId: 'a1',
              accountName: 'Musterbank общий',
              transactionId: 't8',
              bookingDate: '2026-11-21',
              name: 'Neue GmbH',
              amount: { amount: '-89.00', currency: 'EUR' },
              reason: DebitAlertReason.NEW_CREDITOR,
              returnBy: '2027-01-16',
            },
          ],
        }),
      },
      ...impl,
    },
  )
}

describe('Деньги → На проверке', () => {
  it('is one queue: every kind with its count, the bookings by day with the day’s sum', async () => {
    const { transport } = setup({
      accounts: [
        {
          id: 'a1',
          owner_id: ME,
          is_mine: true,
          visibility: 'household',
          name: 'Musterbank общий',
          currency: 'EUR',
          source: 'enablebanking',
          transaction_count: 4,
          created_at: '2026-01-01T00:00:00Z',
          updated_at: '2026-01-01T00:00:00Z',
        },
      ],
    })
    renderApp({ path: '/money/review', transport })
    // Loading: no sections and no empty state yet, so a reader waits for one of them (the e2e does).
    expect(screen.queryByTestId('queue-sections')).toBeNull()
    expect(screen.queryByTestId('queue-empty')).toBeNull()
    const sections = await screen.findByTestId('queue-sections')
    const rows = within(sections).getAllByTestId('queue-row')
    expect(rows.map((r) => within(r).getByTestId('queue-open').textContent)).toEqual([
      'Amazon EU',
      'Rossmann',
      'Apotheke am Markt',
      'PayPal Kleinanzeigen',
    ])
    // The day of 20 November: two bookings, −70,48 €.
    const day = rows[0]?.closest('section') as HTMLElement
    expect(day).toHaveTextContent('2')
    expect(day).toHaveTextContent('70,48')
    // A booking without a suggestion asks for a category instead.
    expect(within(rows[3] as HTMLElement).getByTestId('queue-choose')).toBeInTheDocument()

    expect(await screen.findByTestId('queue-receipt')).toHaveTextContent('REWE → REWE Markt')
    expect(screen.getByTestId('queue-link')).toHaveTextContent('Одна и та же операция дважды?')
    expect(screen.getAllByTestId('queue-story')).toHaveLength(1)
    expect(screen.getByTestId('queue-story')).toHaveTextContent('ждём возврат 59,90 € от Zalando')
    expect(screen.getByTestId('queue-account')).toHaveTextContent(
      'Musterbank общий: баланс банка расходится на',
    )
    expect(screen.getByTestId('queue-debit')).toHaveTextContent('Neue GmbH: необычное списание')
    expect(screen.getByTestId('queue-rule')).toHaveTextContent('«Lieferando» → Продукты')

    const kinds = screen.getByRole('group', { name: 'Что показать' })
    await waitFor(() => expect(within(kinds).getByTestId('queue-kind-all')).toHaveTextContent('10'))
    expect(within(kinds).getByTestId('queue-kind-uncategorized')).toHaveTextContent('4')
    expect(within(kinds).getByTestId('queue-kind-accounts')).toHaveTextContent('2')
    // Nothing from the agent: no chip for it.
    expect(within(kinds).queryByTestId('queue-kind-plans')).toBeNull()
  })

  it('accepts a suggestion, settles the selection in one go and skips with ⌫', async () => {
    const { transport, calls } = setup()
    const { user } = renderApp({ path: '/money/review', transport })
    const rows = await screen.findAllByTestId('queue-row')
    await user.click(within(rows[2] as HTMLElement).getByTestId('queue-accept'))
    await waitFor(() =>
      expect(calls.categorizeTransaction).toEqual([
        expect.objectContaining({ id: 't3', category: 'health' }),
      ]),
    )

    // J to the first row, X selects it and the next; ⌘↵ accepts both suggestions in one run.
    await user.keyboard('j')
    await user.keyboard('x')
    await user.keyboard('j')
    await user.keyboard('x')
    const bar = await screen.findByTestId('queue-bulk')
    expect(bar).toHaveTextContent('70,48')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    await waitFor(() =>
      expect(calls.bulkEditTransactions).toEqual([
        expect.objectContaining({
          ids: ['t1', 't2'],
          op: expect.objectContaining({ kind: BulkOpKind.SET_CATEGORY, category: 'household' }),
        }),
      ]),
    )

    // ⌫ skips the row under the cursor for now; nothing is sent.
    const before = screen.getAllByTestId('queue-row').length
    await user.keyboard('{Backspace}')
    await waitFor(() => expect(screen.getAllByTestId('queue-row')).toHaveLength(before - 1))
  })

  it('picks another category for a booking without a suggestion', async () => {
    const { transport, calls } = setup()
    const { user } = renderApp({ path: '/money/review', transport })
    const rows = await screen.findAllByTestId('queue-row')
    await user.click(within(rows[3] as HTMLElement).getByTestId('queue-choose'))
    await user.selectOptions(await screen.findByTestId('queue-category'), 'groceries')
    await user.click(screen.getByTestId('queue-choose-apply'))
    await waitFor(() =>
      expect(calls.categorizeTransaction).toEqual([
        expect.objectContaining({ id: 't4', category: 'groceries' }),
      ]),
    )
  })

  it('undoes a settled selection, says what failed, and says when nothing has a suggestion', async () => {
    const { transport, calls } = setup(
      {},
      {
        transactions: {
          bulkEditTransactions: (req) => {
            calls.bulkEditTransactions = [...(calls.bulkEditTransactions ?? []), req]
            if (req.op?.category === 'health') throw new ConnectError('locked', Code.Aborted)
            return { result: { runId: 'run-1', matched: req.ids.length, changed: req.ids.length } }
          },
          undoBulkRun: (req) => {
            calls.undoBulkRun = [...(calls.undoBulkRun ?? []), req]
            return { result: { runId: req.id, changed: 2 } }
          },
        },
      },
    )
    const { user } = renderApp({ path: '/money/review', transport })
    await screen.findAllByTestId('queue-row')
    // t1 (household) and t3 (health): two runs, the second fails.
    await user.keyboard('jxjjx')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    await waitFor(() => expect(calls.bulkEditTransactions).toHaveLength(2))
    const failed = await screen.findByText(/Разобрано строк: 1, остальные не получились/)
    const note = failed.closest('.kit-toast') as HTMLElement
    await user.click(within(note).getByRole('button', { name: 'Отменить' }))
    await waitFor(() =>
      expect(calls.undoBulkRun).toEqual([expect.objectContaining({ id: 'run-1' })]),
    )

    // Esc drops the selection.
    await user.keyboard('x')
    expect(await screen.findByTestId('queue-bulk')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByTestId('queue-bulk')).toBeNull())

    // t4 has no suggestion: ⌘↵ says so instead of doing nothing.
    await user.keyboard('j')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    expect(await screen.findByText(/Нечего принимать/)).toBeVisible()
    expect(calls.bulkEditTransactions).toHaveLength(2)
  })

  it('keeps ⌫ to the queue and the next row reachable after one leaves', async () => {
    const { transport } = setup()
    const { user } = renderApp({ path: '/money/review', transport })
    await screen.findAllByTestId('queue-row')
    await user.keyboard('j')
    expect(screen.getAllByTestId('queue-open')[0]).toHaveFocus()
    // Focus elsewhere (the sidebar, or the docked assistant): Backspace is not the queue's.
    const away = within(screen.getByTestId('sidebar')).getAllByRole('link')[0] as HTMLElement
    away.focus()
    await user.keyboard('{Backspace}')
    expect(screen.getAllByTestId('queue-row')).toHaveLength(4)
    // On the row it skips it; the next row takes the cursor, the focus and the tab stop.
    screen.getAllByTestId('queue-open')[0]?.focus()
    await user.keyboard('{Backspace}')
    await waitFor(() => expect(screen.getAllByTestId('queue-row')).toHaveLength(3))
    const next = screen.getAllByTestId('queue-open')[0] as HTMLElement
    expect(next).toHaveTextContent('Rossmann')
    await waitFor(() => expect(next).toHaveFocus())
    expect(next).toHaveAttribute('tabindex', '0')
  })

  it('dates a day of another year with its year and signs income', async () => {
    const { transport } = setup({
      transactions: [
        ...queue,
        tx('t5', {
          merchant: 'Muster GmbH',
          booking_date: '2025-12-15',
          amount: { amount: '250.00', currency: 'EUR' },
        }),
      ],
    })
    renderApp({ path: '/money/review', transport })
    const rows = await screen.findAllByTestId('queue-row')
    const last = rows[rows.length - 1] as HTMLElement
    const day = last.closest('section') as HTMLElement
    expect(day.getAttribute('aria-label')).toMatch(/^Пн, 15 декабря 2025/)
    expect(last).toHaveTextContent('+250,00')
  })

  it('lists every story, closed ones too, from «Все истории» and the old address', async () => {
    const asked: unknown[] = []
    const { transport } = setup(
      {},
      {
        stories: {
          listStories: (req) => {
            asked.push(req.status)
            const open = create(StorySchema, {
              id: 's1',
              title: 'Возврат Zalando',
              status: StoryStatus.OPEN,
              shared: true,
              net: { amount: '-59.90', currency: 'EUR' },
              expectations: [
                {
                  kind: ExpectationKind.REFUND,
                  amount: { amount: '59.90', currency: 'EUR' },
                  counterparty: 'Zalando',
                },
              ],
            })
            const closed = create(StorySchema, {
              id: 's3',
              title: 'Ужин с Борисом',
              status: StoryStatus.CLOSED,
              net: { amount: '-42.00', currency: 'EUR' },
            })
            const all = [open, closed]
            return {
              stories: req.status ? all.filter((x) => x.status === req.status) : all,
            }
          },
        },
      },
    )
    const { user, router } = renderApp({ path: '/money/review', transport })
    await user.click(await screen.findByTestId('queue-stories-all'))
    await waitFor(() => expect(router.state.location.search).toBe('?kind=stories&stories=all'))
    const cards = await screen.findAllByTestId('story-card')
    expect(cards.map((c) => c.getAttribute('data-status'))).toEqual(['open', 'closed'])
    expect(cards[1]).toHaveTextContent('закрыта')
    expect(cards[1]).toHaveTextContent('видна только вам')
    await user.click(screen.getByTestId('stories-filter-closed'))
    await waitFor(() => expect(screen.getAllByTestId('story-card')).toHaveLength(1))
    expect(asked).toContain(StoryStatus.CLOSED)
  })

  it('decides receipts, duplicates, stories, accounts, debits and rules in place', async () => {
    const { transport, calls } = setup({
      receipts: [
        receipt,
        {
          ...receipt,
          id: '33333333-3333-3333-3333-333333333333',
          merchant: 'IKEA',
          candidates: [],
        },
      ],
    })
    const { user, router } = renderApp({ path: '/money/review', transport })
    const receipts = await screen.findAllByTestId('queue-receipt')
    await user.click(within(receipts[0] as HTMLElement).getByTestId('queue-receipt-match'))
    await waitFor(() =>
      expect(calls.matchReceipt).toEqual([
        expect.objectContaining({ id: receipt.id, transactionIds: [receipt.candidates[0]?.id] }),
      ]),
    )
    expect(receipts[1]).toHaveTextContent('IKEA — транзакция не найдена')
    await user.click(within(receipts[1] as HTMLElement).getByTestId('queue-receipt-cash'))
    await waitFor(() =>
      expect(calls.markReceiptPaidOther).toEqual([
        expect.objectContaining({ method: PaidMethod.CASH }),
      ]),
    )
    // Paid in cash: the cash sheet opens on the receipt, to write the entry.
    await waitFor(() => {
      const p = new URLSearchParams(router.state.location.search)
      expect(p.get('add')).toBe('cash')
      expect(p.get('receipt')).toBe('document:33333333-3333-3333-3333-333333333333')
    })
    const sheet = await screen.findByTestId('cash-sheet')
    await user.click(
      within(sheet.closest('[role="dialog"]') as HTMLElement).getByRole('button', {
        name: 'Закрыть',
      }),
    )
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('add')).toBeNull(),
    )
    await user.click(screen.getByTestId('queue-link-yes'))
    await waitFor(() =>
      expect(calls.confirmLink).toEqual([
        expect.objectContaining({ kind: LinkKind.DUPLICATE, aId: 'd1', bId: 'd2' }),
      ]),
    )
    await user.click(screen.getByTestId('queue-story-close'))
    await waitFor(() =>
      expect(calls.closeStory).toEqual([expect.objectContaining({ id: 's1', closed: true })]),
    )
    await user.click(screen.getByTestId('queue-account-accept'))
    await waitFor(() =>
      expect(calls.acceptAccountBalance).toEqual([expect.objectContaining({ id: 'a1' })]),
    )
    await user.click(screen.getByTestId('queue-debit-dismiss'))
    await waitFor(() =>
      expect(calls.dismissDebitAlert).toEqual([expect.objectContaining({ id: 'x1' })]),
    )
    await user.click(screen.getByTestId('queue-rule-accept'))
    await waitFor(() =>
      expect(calls.updateRule).toEqual([
        expect.objectContaining({ id: 'r1', status: RuleStatus.ACTIVE }),
      ]),
    )
  })

  it('narrows to one kind from its chip, and says when all is done', async () => {
    const { transport } = setup()
    const { user, router } = renderApp({ path: '/money/review', transport })
    await screen.findAllByTestId('queue-row')
    await user.click(screen.getByTestId('queue-kind-receipts'))
    await waitFor(() => expect(router.state.location.search).toBe('?kind=receipts'))
    expect(screen.queryByTestId('queue-row')).toBeNull()
    expect(screen.getByTestId('queue-receipt')).toBeInTheDocument()

    const empty = financeServer({ categories }, { accounts: { getFeedHealth: () => ({}) } })
    const next = renderApp({ path: '/money/review', transport: empty.transport })
    expect(await within(next.container).findByTestId('queue-empty')).toHaveTextContent(
      'Всё разобрано',
    )
  })

  it('counts one number on the tab, in the sidebar, the KPI and «Все», on the page and away', async () => {
    // Four bookings and six other questions: «На проверке 4» on the tab beside «Все 10» was the
    // stage 3 bug (the badge counted the bookings only).
    const away = renderApp({ path: '/money', transport: setup().transport })
    await waitFor(() => expect(hubTab(/На проверке/)).toHaveTextContent('10'))
    expect(screen.getByTestId('hub-count-money')).toHaveTextContent('10')
    await waitFor(() => expect(screen.getByTestId('kpi-review')).toHaveTextContent('10'))
    away.unmount()

    renderApp({ path: '/money/review', transport: setup().transport })
    const kinds = await screen.findByRole('group', { name: 'Что показать' })
    await waitFor(() => expect(within(kinds).getByTestId('queue-kind-all')).toHaveTextContent('10'))
    await waitFor(() => expect(hubTab(/На проверке/)).toHaveTextContent('10'))
    expect(screen.getByTestId('hub-count-money')).toHaveTextContent('10')
  })

  it('reaches every booking of a long queue', async () => {
    const many = Array.from({ length: 130 }, (_, i) =>
      tx(`m${i}`, { merchant: `Shop ${i}`, booking_date: '2026-11-10' }),
    )
    const { transport } = setup({ transactions: many, pageSize: 100, summary: { review: 130 } })
    const { user } = renderApp({ path: '/money/review?kind=uncategorized', transport })
    await waitFor(() => expect(screen.getAllByTestId('queue-row')).toHaveLength(100))
    expect(screen.getByTestId('queue-uncategorized')).toHaveTextContent('100 из 130')
    await user.click(screen.getByTestId('queue-more'))
    await waitFor(() => expect(screen.getAllByTestId('queue-row')).toHaveLength(130))
    expect(screen.queryByTestId('queue-more')).toBeNull()
  })

  it('shows the agent’s money plans on top', async () => {
    const { routes } = setup()
    const { createTestTransport } = await import('../../../test/transport.ts')
    const { ActionsService } = await import('../../../components/decisions/queries.ts')
    const transport = createTestTransport((router) => {
      routes(router)
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toContain('finance.set_category')
          return {
            items: [{ id: 'p1', kind: 'finance.set_category', summary: 'Разнести покупки ноября' }],
          }
        },
      })
    })
    renderApp({ path: '/money/review?kind=plans', transport })
    const plans = await screen.findByTestId('queue-plans')
    expect(plans).toHaveTextContent('Планы агента')
    expect(Visibility.HOUSEHOLD).toBeDefined()
  })

  it('renders the agent’s link and rule plans in the module’s words', async () => {
    const { routes } = setup()
    const { createTestTransport } = await import('../../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../../components/decisions/queries.ts')
    const transport = createTestTransport((router) => {
      routes(router)
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(
            expect.arrayContaining(['finance.links', 'finance.merchant_rule']),
          )
          return {
            items: [
              {
                id: 'p1',
                kind: 'finance.links',
                riskClass: RiskClass.C1,
                params: {
                  links: [{ kind: 'pair', a_id: 'x', b_id: 'y', confirm: true }],
                  receipts: [{ receipt_id: 'r', action: 'unlink' }],
                },
                diff: [
                  { entity: 'transaction', id: 't1', field: 'link', before: 'none', after: 'pair' },
                ],
                diffRecords: 2,
              },
              {
                id: 'p2',
                kind: 'finance.merchant_rule',
                riskClass: RiskClass.C3,
                // The agent's text, from a statement line: plain text, never a link.
                params: {
                  kind: 'rule',
                  field: 'counterparty',
                  op: 'contains',
                  value: 'Muster GmbH https://pay.example',
                  category: 'groceries',
                  shared: true,
                },
                diff: [
                  {
                    entity: 'finance_rule',
                    label: 'counterparty contains Muster GmbH',
                    field: 'match',
                    after: 'counterparty contains Muster GmbH https://pay.example',
                    freeText: true,
                  },
                ],
                diffRecords: 1,
              },
            ],
          }
        },
      })
    })
    renderApp({ path: '/money/review?kind=plans', transport })
    const plans = await screen.findByTestId('queue-plans')
    const links = await within(plans).findByText('Подтвердить перевод между счетами · 1')
    expect(within(plans).getByText('Отвязать чек · 1')).toBeInTheDocument()
    expect(within(plans).getByText('Связи и чеки · записей: 2')).toBeInTheDocument()
    expect(within(plans).getByText('перевод между счетами')).toBeInTheDocument()
    expect(within(plans).getByText('Связь')).toBeInTheDocument()
    expect(links).toBeInTheDocument()
    const rule = await within(plans).findByLabelText('Текст правила')
    expect(rule).toHaveTextContent('если получатель содержит «Muster GmbH https://pay.example»')
    expect(rule).toHaveTextContent('то категория = Продукты, чья = общая')
    expect(within(rule).queryByRole('link')).toBeNull()
    expect(within(plans).getByText('Правило для мерчанта · записей: 1')).toBeInTheDocument()
  })
})
