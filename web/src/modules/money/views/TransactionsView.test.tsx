import { create } from '@bufbuild/protobuf'
import type { ConnectRouter } from '@connectrpc/connect'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { fromRest } from '../../../api/restShape.ts'
import { ListScope } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  RuleField,
  RuleOp,
  RuleSchema,
  RuleStatus,
  TaxTag,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { LinkKind } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import { BulkOpKind, TransferMode } from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { ChangeSchema, HistoryService } from '../../../gen/lifeholder/history/v1/history_pb.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { chooseScope, hubTab } from '../../../test/shell.ts'
import { createTestTransport } from '../../../test/transport.ts'
import { periodParam, periodRange, stepPeriod, thisMonth } from '../../../ui/period.ts'
import { accountLabel } from '../drawers/TxDrawer.tsx'
import {
  type FinanceFixtures,
  type FinanceImpl,
  financeServer,
  type RestAccount,
  type RestCategory,
  type RestReceipt,
  type RestTransaction,
} from '../financeTestServer.ts'
import { normaliseTxParams } from '../useTxParams.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'

const categories: RestCategory[] = [
  { key: 'housing', kind: 'expense', name_de: 'Wohnen', name_ru: 'Жильё', name_en: 'Housing' },
  {
    key: 'housing.repairs',
    parent: 'housing',
    kind: 'expense',
    name_de: 'Reparatur & Handwerker',
    name_ru: 'Ремонт и мастера',
    name_en: 'Repairs & tradespeople',
    tax_tag: 'handwerker_35a',
  },
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  {
    key: 'groceries.supermarket',
    parent: 'groceries',
    kind: 'expense',
    name_de: 'Supermarkt',
    name_ru: 'Супермаркет',
    name_en: 'Supermarket',
  },
  {
    key: 'transfers',
    kind: 'transfer',
    name_de: 'Umbuchung',
    name_ru: 'Переводы',
    name_en: 'Transfers',
  },
  {
    key: 'transfers.internal',
    parent: 'transfers',
    kind: 'transfer',
    name_de: 'Eigene Konten',
    name_ru: 'Между своими',
    name_en: 'Own accounts',
  },
]

const today = new Date()
const iso = (d: Date) =>
  `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
// Bookings of this month (the page opens on it): the 1st and the 2nd, so the day groups are stable.
const day1 = iso(new Date(today.getFullYear(), today.getMonth(), 2))
const day2 = iso(new Date(today.getFullYear(), today.getMonth(), 1))

function tx(over: Partial<RestTransaction>): RestTransaction {
  return {
    id: 't1',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    account_id: 'a1',
    account_name: 'Musterbank общий',
    booking_date: day1,
    amount: { amount: '-480.00', currency: 'EUR' },
    counterparty: 'Muster GmbH',
    display_name: 'Muster GmbH',
    purpose: 'RE 2026-311 Malerarbeiten Flur',
    merchant: 'Muster GmbH',
    category: 'housing.repairs',
    category_source: 'rule',
    category_confidence: 0.95,
    tax_tag: 'handwerker_35a',
    needs_review: false,
    is_transfer: false,
    receipt_count: 0,
    source: 'camt053',
    created_at: '2026-11-18T10:00:00Z',
    ...over,
  }
}

const review = (() => {
  const r = tx({
    id: 't2',
    merchant: 'Amazon',
    counterparty: 'AMZN Mktp DE',
    display_name: 'AMZN Mktp DE',
    purpose: 'Bestellung 302-118',
    amount: { amount: '-129.99', currency: 'EUR' },
    account_id: 'a2',
    account_name: 'ING · мой',
    visibility: 'private',
    needs_review: true,
    suggested_category: 'groceries.supermarket',
  })
  delete r.category
  delete r.category_source
  delete r.category_confidence
  delete r.tax_tag
  return r
})()

const salary = tx({
  id: 't3',
  booking_date: day2,
  merchant: '',
  counterparty: 'Arbeitgeber AG',
  display_name: 'Arbeitgeber AG',
  purpose: 'Gehalt',
  amount: { amount: '3400.00', currency: 'EUR' },
  category: 'housing',
})
delete salary.tax_tag

function account(over: Partial<RestAccount>): RestAccount {
  return {
    id: 'a1',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    name: 'Musterbank общий',
    bank_name: 'Musterbank',
    iban: 'DE02120300000000202051',
    currency: 'EUR',
    source: 'enablebanking',
    connection_status: 'active',
    last_synced_at: new Date(Date.now() - 3_600_000).toISOString(),
    transaction_count: 42,
    kind: 'checking',
    kind_manual: false,
    linked_count: 0,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-11-20T06:15:00Z',
    ...over,
  }
}

const accounts = [
  account({}),
  account({
    id: 'a2',
    name: 'ING · мой',
    iban: 'DE11500105175407324931',
    visibility: 'private',
    source: 'file',
  }),
]

function invoice(over: Partial<RestReceipt> = {}): RestReceipt {
  return {
    id: 'rc1',
    source: 'mail',
    owner_id: ME,
    owner_name: 'Anna',
    is_mine: true,
    visibility: 'private',
    kind: 'invoice',
    merchant: 'Amazon EU',
    date: day1,
    total: { amount: '129.99', currency: 'EUR' },
    order_ref: '302-118',
    items: [{ desc: 'Kabel', amount: '129.99' }],
    status: 'unmatched',
    manual: false,
    transactions: [],
    candidates: [
      {
        id: 't2',
        booking_date: day1,
        amount: { amount: '-129.99', currency: 'EUR' },
        name: 'Amazon',
        account_name: 'ING · мой',
        confidence: 0.8,
      },
    ],
    documents: [],
    ...over,
  }
}

function render(
  path: string,
  fx: FinanceFixtures = {},
  impl: FinanceImpl = {},
  more?: (router: ConnectRouter) => void,
) {
  const server = financeServer(
    {
      transactions: [tx({}), review, salary],
      accounts,
      categories,
      summary: {
        income: { amount: '3400.00', currency: 'EUR' },
        expenses: { amount: '-609.99', currency: 'EUR' },
        net: { amount: '2790.01', currency: 'EUR' },
        transactions: 3,
        review: 1,
        tax_relevant: 1,
      },
      ...fx,
    },
    impl,
  )
  const transport = more
    ? createTestTransport((r) => {
        server.routes(r)
        more(r)
      })
    : server.transport
  return { ...renderApp({ path, transport }), calls: server.calls }
}

const search = (router: { state: { location: { search: string } } }) =>
  new URLSearchParams(router.state.location.search)

function setWidth(w: number) {
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: w })
  window.dispatchEvent(new Event('resize'))
}

afterEach(() => setWidth(1024))

describe('Транзакции', () => {
  it('shows the KPIs, the table by day with day sums, and the review count everywhere', async () => {
    render('/money')
    await waitFor(() => expect(screen.getByTestId('kpi-review')).toHaveTextContent('1'))
    expect(screen.getByTestId('money-kpis')).toHaveTextContent(/3\s400,00/)
    const days = await screen.findAllByTestId('tx-day')
    expect(days).toHaveLength(2)
    // Two payments on the first day: −480,00 and −129,99.
    expect(within(days[0] as HTMLElement).getByTestId('tx-day-sum')).toHaveTextContent(/609,99/)
    expect(within(days[1] as HTMLElement).getByTestId('tx-day-sum')).toHaveTextContent(
      /\+3\s400,00/,
    )
    const list = screen.getByTestId('tx-list')
    expect(list).toHaveTextContent('Ремонт и мастера')
    expect(list).toHaveTextContent('§35a Handwerker')
    expect(list).toHaveTextContent('не задана')
    expect(list).toHaveTextContent('Супермаркет?')
    // The badge is the queue's whole sum (review/queueSources.ts): here the one booking.
    await waitFor(() => expect(hubTab(/На проверке/)).toHaveTextContent('1'))
    // The keyboard hints under the table.
    expect(list).toHaveTextContent(/строка.*выбрать.*открыть.*поиск/)
  })

  it('reads its period and filters from the URL, rewrites old links and sends them to the API', async () => {
    const { calls, user, router } = render('/money?month=2026-10&tx=t1')
    await screen.findAllByTestId('tx-row')
    await waitFor(() => expect(search(router).get('period')).toBe('2026-10'))
    // ?tx= is the old form of ?open=transaction:<id>.
    expect(search(router).get('open')).toBe('transaction:t1')
    expect(search(router).has('tx')).toBe(false)
    expect(await screen.findByRole('dialog', { name: 'Muster GmbH' })).toBeInTheDocument()
    const last = () =>
      calls.listTransactions?.at(-1) as {
        from?: string
        to?: string
        scope?: number
        taxTag?: number
      }
    expect(last()).toMatchObject({ from: '2026-10-01', to: '2026-10-31', scope: ListScope.ALL })

    await user.keyboard('{Escape}')
    await chooseScope(user, 'Общие')
    await user.click(screen.getByTestId('filter-tag'))
    await user.click(await screen.findByTestId('tag-option-handwerker_35a'))
    await waitFor(() =>
      expect(last()).toMatchObject({ scope: ListScope.HOUSEHOLD, taxTag: TaxTag.HANDWERKER_35A }),
    )
    expect(screen.getByTestId('filter-tag')).toHaveTextContent('Тег: §35a Handwerker')
    // The KPIs follow the same filters.
    expect(calls.getSummary?.at(-1)).toMatchObject({ taxTag: TaxTag.HANDWERKER_35A })
  })

  it('filters by account, searches with /, steps the period with [ ] by physical key', async () => {
    const { calls, user, router } = render('/money')
    await screen.findAllByTestId('tx-row')
    await user.click(screen.getByTestId('filter-account'))
    await user.click(await screen.findByTestId('account-option-a1'))
    await waitFor(() => expect(search(router).get('account')).toBe('a1'))
    await waitFor(() => expect(calls.listTransactions?.at(-1)).toMatchObject({ accountId: 'a1' }))

    fireEvent.keyDown(document.body, { key: '.', code: 'Slash' })
    const field = screen.getByTestId('filter-search')
    expect(field).toHaveFocus()
    await user.type(field, 'Muster')
    await waitFor(() => expect(search(router).get('q')).toBe('Muster'))
    field.blur()

    const prev = stepPeriod(thisMonth(new Date()), -1)
    fireEvent.keyDown(document.body, { key: 'х', code: 'BracketLeft' })
    await waitFor(() => expect(search(router).get('period')).toBe(periodParam(prev)))
  })

  it('moves with J/K, selects with X, and categorises the selection in one undoable run', async () => {
    const { calls, user } = render('/money')
    const rows = await screen.findAllByTestId('tx-row')
    // Roving tabindex: one tab stop for the whole table.
    expect(rows.map((r) => r.tabIndex)).toEqual([0, -1, -1])
    await user.keyboard('j')
    expect(rows[0]).toHaveFocus()
    await user.keyboard('x')
    await user.keyboard('j')
    await user.keyboard('x')
    const bar = await screen.findByRole('toolbar', { name: 'Действия с выбранным' })
    expect(bar).toHaveTextContent('Выбрано 2')
    // The sum of the selection: −480,00 and −129,99.
    expect(bar).toHaveTextContent(/609,99/)

    await user.click(within(bar).getByRole('button', { name: 'Категория…' }))
    const dialog = await screen.findByRole('dialog', { name: /Категория для выбранных: 2/ })
    await user.selectOptions(within(dialog).getByTestId('bulk-category'), 'groceries.supermarket')
    await user.click(within(dialog).getByTestId('bulk-apply'))
    await waitFor(() =>
      expect(calls.bulkEditTransactions?.[0]).toMatchObject({
        ids: ['t1', 't2'],
        op: { kind: BulkOpKind.SET_CATEGORY, category: 'groceries.supermarket' },
      }),
    )
    // The selection is gone; the toast says what changed and undoes the whole run.
    await waitFor(() =>
      expect(screen.queryByRole('toolbar', { name: 'Действия с выбранным' })).toBeNull(),
    )
    expect(await screen.findByText('Изменено: 2')).toBeInTheDocument()
    const undo = await screen.findByRole('button', { name: 'Отменить' })
    await user.click(undo)
    await waitFor(() => expect(calls.undoBulkRun?.[0]).toMatchObject({ id: 'run-1' }))
  })

  it('marks the selection as transfers and removes a tax tag in bulk', async () => {
    const { calls, user } = render('/money')
    await screen.findAllByTestId('tx-row')
    await user.click(screen.getByTestId('tx-select-all'))
    const bar = await screen.findByRole('toolbar', { name: 'Действия с выбранным' })
    expect(bar).toHaveTextContent('Выбрано 3')
    await user.click(within(bar).getByRole('button', { name: 'Перевод между своими' }))
    await waitFor(() =>
      expect(calls.bulkEditTransactions?.[0]).toMatchObject({
        op: { kind: BulkOpKind.SET_CATEGORY, category: 'transfers.internal' },
      }),
    )
    const boxes = await screen.findAllByTestId('tx-select')
    await user.click(boxes[0] as HTMLElement)
    const bar2 = await screen.findByRole('toolbar', { name: 'Действия с выбранным' })
    await user.click(within(bar2).getByRole('button', { name: 'Налоговый тег…' }))
    const dialog = await screen.findByRole('dialog', { name: /Налоговый тег/ })
    await user.selectOptions(within(dialog).getByTestId('bulk-tag'), 'none')
    await user.click(within(dialog).getByTestId('bulk-apply'))
    await waitFor(() =>
      expect(calls.bulkEditTransactions?.[1]).toMatchObject({
        ids: ['t1'],
        op: { kind: BulkOpKind.REMOVE_TAX_TAG },
      }),
    )
  })

  it('switches the density for the whole app', async () => {
    const { user } = render('/money')
    await screen.findAllByTestId('tx-row')
    await user.click(screen.getByRole('radio', { name: 'Плотно' }))
    expect(document.documentElement.dataset.density).toBe('compact')
    await user.click(screen.getByRole('radio', { name: 'Комфортно' }))
    expect(document.documentElement.dataset.density).toBeUndefined()
  })

  it('opens a saved view from the views menu', async () => {
    const { user, router } = render('/money', {
      views: [
        {
          id: 'v1',
          module: 'bookings',
          name: 'Amazon > 50 €',
          filter: { counterparty: 'Amazon' },
          pinned: false,
          is_mine: true,
          visibility: 'private',
          created_at: '2026-11-01T00:00:00Z',
        },
      ],
    })
    await screen.findAllByTestId('tx-row')
    await user.click(screen.getByRole('button', { name: 'Виды' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Amazon > 50 €' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/money/views'))
    expect(search(router).get('view')).toBe('v1')
  })

  it('syncs the linked accounts from the header menu', async () => {
    const { calls, user } = render('/money')
    await user.click(await screen.findByTestId('add-data-menu'))
    await user.click(await screen.findByTestId('money-sync'))
    await waitFor(() => expect(calls.syncAccount).toEqual([expect.objectContaining({ id: 'a1' })]))
    expect(await screen.findByTestId('money-sync-result')).toHaveTextContent('2')
  })

  it('keeps old links working: params normalise, malformed ids are dropped', () => {
    const now = new Date(2026, 10, 20)
    const norm = (q: string) => normaliseTxParams(new URLSearchParams(q), now)?.toString() ?? q
    expect(norm('month=2026-10')).toBe('period=2026-10')
    expect(norm('tx=t1')).toBe('open=transaction%3At1')
    expect(norm('tx=a"b')).toBe('')
    expect(norm('open=transaction%3Aa%22b')).toBe('')
    // Another record kind is not Money's to drop.
    expect(norm('open=task%3At1')).toBe('open=task%3At1')
    expect(norm('tx=t1&open=transaction%3At2')).toBe('open=transaction%3At2')
  })
})

describe('the booking drawer', () => {
  it('edits the category with the tag following it, saves with ⌘↵ and turns the suggested rule on', async () => {
    const suggested = create(RuleSchema, {
      id: 'r1',
      category: 'groceries.supermarket',
      status: RuleStatus.SUGGESTED,
    })
    // The stored booking takes the new category, so the refetch after the save brings it
    // back: the offer to make it a rule must survive that.
    const stored = tx({})
    const { calls, user } = render(
      '/money?open=transaction:t1',
      { transactions: [stored, review, salary] },
      {
        transactions: {
          categorizeTransaction: (req) => {
            calls.categorizeTransaction = [...(calls.categorizeTransaction ?? []), req]
            stored.category = req.category
            stored.category_source = 'user'
            return { suggestedRule: suggested }
          },
        },
      },
    )
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(within(dialog).getByText('Транзакция')).toBeInTheDocument()
    expect(within(dialog).getByTestId('tx-source')).toHaveTextContent('правило · уверенность 95 %')
    expect(within(dialog).getByTestId('tx-tag')).toHaveValue('handwerker_35a')
    // A rule set this category: no offer to make another rule of it, until it is changed.
    expect(within(dialog).queryByTestId('tx-suggest-rule')).toBeNull()
    await user.selectOptions(within(dialog).getByTestId('tx-category'), 'groceries.supermarket')
    expect(within(dialog).getByTestId('tx-suggest-rule')).toBeInTheDocument()
    // The old category's tag does not follow a changed category.
    expect(within(dialog).getByTestId('tx-tag')).toHaveValue('')
    within(dialog).getByTestId('tx-category').focus()
    const listed = calls.listTransactions?.length ?? 0
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    await waitFor(() =>
      expect(calls.categorizeTransaction?.[0]).toMatchObject({
        id: 't1',
        category: 'groceries.supermarket',
        taxTag: '',
      }),
    )
    // The list refetches with the saved category; the offer is still there after it.
    await waitFor(() => expect(calls.listTransactions?.length ?? 0).toBeGreaterThan(listed))
    await waitFor(() =>
      expect(within(dialog).getByTestId('tx-source')).toHaveTextContent('вручную'),
    )
    await user.click(await within(dialog).findByTestId('tx-accept-rule'))
    await waitFor(() =>
      expect(calls.updateRule?.[0]).toMatchObject({ id: 'r1', status: RuleStatus.ACTIVE }),
    )
  })

  it('moves with J/K and the arrows, says the position, closes with Esc and Back', async () => {
    const { user, router } = render('/money')
    const rows = await screen.findAllByTestId('tx-row')
    expect(screen.queryByTestId('tx-detail')).toBeNull()
    await user.keyboard('j')
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(search(router).get('open')).toBe('transaction:t1')
    expect(within(dialog).getByText('1 из 3')).toBeInTheDocument()
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(within(dialog).getByText('Esc')).toBeInTheDocument()

    await user.keyboard('j')
    await waitFor(() => expect(search(router).get('open')).toBe('transaction:t2'))
    const d2 = await screen.findByRole('dialog', { name: 'Amazon' })
    // A booking in review starts without a category; the guess is a button, not a silent value.
    expect(within(d2).getByTestId('tx-category')).toHaveValue('')
    expect(within(d2).getByTestId('tx-save')).toBeDisabled()
    await user.click(within(d2).getByTestId('tx-take-suggestion'))
    expect(within(d2).getByTestId('tx-category')).toHaveValue('groceries.supermarket')
    await user.click(within(d2).getByRole('button', { name: 'Предыдущая запись' }))
    await waitFor(() => expect(search(router).get('open')).toBe('transaction:t1'))

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByTestId('tx-detail')).toBeNull())
    expect(router.state.location.search).toBe('')
    expect(rows[0]).toHaveFocus()

    await user.click(rows[1] as HTMLElement)
    await screen.findByRole('dialog', { name: 'Amazon' })
    await act(() => router.navigate(-1))
    await waitFor(() => expect(screen.queryByTestId('tx-detail')).toBeNull())
  })

  it('is docked beside the list from 1280px and keeps a search typed meanwhile', async () => {
    setWidth(1440)
    const { user, router } = render('/money')
    const rows = await screen.findAllByTestId('tx-row')
    await user.click(rows[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(dialog).toHaveAttribute('data-mode', 'docked')
    await user.type(screen.getByTestId('filter-search'), 'Muster')
    await waitFor(() => expect(search(router).get('q')).toBe('Muster'))
    await user.click(screen.getByTestId('tx-drawer-close'))
    await waitFor(() => expect(screen.queryByTestId('tx-detail')).toBeNull())
    expect(router.state.location.search).toBe('?q=Muster')
  })

  it('has its sections as tabs: receipts, split, history, comments', async () => {
    const history = (r: ConnectRouter) =>
      r.service(HistoryService, {
        getRecordHistory: () => ({
          items: [
            fromRest(ChangeSchema, {
              id: 1,
              table: 'transactions',
              row_id: 't1',
              op: 'update',
              fields: [
                { column: 'category_key', old: null, new: 'groceries.supermarket' },
                { column: 'category_source', old: null, new: 'merchant' },
                { column: 'category_confidence', old: null, new: 0.9 },
                { column: 'tax_tag', old: null, new: 'handwerker_35a' },
              ],
              actor_kind: 'pipeline',
              at: '2026-11-21T10:00:00Z',
            }),
          ],
        }),
      })
    const withReceipt = tx({ receipt_count: 1 })
    const { user } = render(
      '/money?open=transaction:t1',
      {
        transactions: [withReceipt, review, salary],
        txReceipts: {
          t1: [
            invoice({
              id: 'rc9',
              merchant: 'Muster GmbH',
              total: { amount: '480.00', currency: 'EUR' },
              status: 'matched',
              email_id: 'e1',
              transactions: [
                {
                  id: 't1',
                  booking_date: day1,
                  amount: { amount: '-480.00', currency: 'EUR' },
                  name: 'Muster',
                  account_name: 'Musterbank',
                  role: 'payment',
                },
              ],
              candidates: [],
            }),
          ],
        },
      },
      {},
      history,
    )
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const tabs = within(dialog)
      .getAllByRole('tab')
      .map((x) => x.textContent)
    expect(tabs).toEqual(['Основное', 'Чеки1', 'Разделение', 'История', 'Комментарии'])
    await user.click(within(dialog).getByRole('tab', { name: /Чеки/ }))
    const receipt = await within(dialog).findByTestId('tx-receipt')
    expect(receipt).toHaveTextContent('Muster GmbH')
    expect(within(receipt).getByTestId('tx-receipt-mail')).toHaveAttribute(
      'href',
      '/inbox/all?email=e1',
    )
    await user.click(within(dialog).getByRole('tab', { name: 'История' }))
    // The change in words: the category's name, its source, the confidence, the tag.
    const change = await within(dialog).findByTestId('history-change')
    expect(change).toHaveTextContent('Продукты · Супермаркет')
    expect(change).toHaveTextContent('мерчант')
    expect(change).toHaveTextContent('90 %')
    expect(change).not.toHaveTextContent('groceries.supermarket')
    await user.click(within(dialog).getByRole('tab', { name: 'Комментарии' }))
    // The form survives a trip through the tabs.
    await user.click(within(dialog).getByRole('tab', { name: 'Основное' }))
    expect(within(dialog).getByTestId('tx-category')).toHaveValue('housing.repairs')
  })

  it('suggests the matching invoice and links it, and makes a rule from the booking', async () => {
    const { calls, user } = render('/money?open=transaction:t2', { receipts: [invoice()] })
    const dialog = await screen.findByRole('dialog', { name: 'Amazon' })
    const hint = await within(dialog).findByTestId('tx-suggest-receipt')
    expect(hint).toHaveTextContent('Похоже на счёт: Amazon EU')
    await user.click(within(hint).getByTestId('tx-suggest-link'))
    await waitFor(() =>
      expect(calls.matchReceipt?.[0]).toMatchObject({ id: 'rc1', transactionIds: ['t2'] }),
    )
    expect(await within(hint).findByText('Привязано')).toBeInTheDocument()

    await user.selectOptions(within(dialog).getByTestId('tx-category'), 'groceries.supermarket')
    const rule = within(dialog).getByTestId('tx-suggest-rule')
    expect(rule).toHaveTextContent('«Amazon» → Продукты · Супермаркет')
    await user.click(within(rule).getByTestId('tx-rule-open'))
    const form = within(dialog).getByTestId('tx-rule-form')
    const value = within(form).getByRole('textbox', { name: 'Текст' })
    expect(value).toHaveValue('Amazon')
    expect(within(form).getByTestId('tx-rule-category')).toHaveValue('groceries.supermarket')
    // The request's own rules check the form: value is at most 120 characters.
    await user.clear(value)
    await user.click(value)
    await user.paste('x'.repeat(121))
    await user.click(within(form).getByTestId('tx-rule-create'))
    expect(await within(form).findByText('Слишком длинно')).toBeInTheDocument()
    expect(calls.createRule).toBeUndefined()
    await user.clear(value)
    await user.type(value, 'Amazon')
    await user.click(within(form).getByTestId('tx-rule-create'))
    await waitFor(() =>
      expect(calls.createRule?.[0]).toMatchObject({
        field: RuleField.MERCHANT,
        op: RuleOp.EQUALS,
        value: 'Amazon',
        category: 'groceries.supermarket',
      }),
    )
  })

  it('opens a cited booking outside the period and offers its month; an unknown one says so', async () => {
    const old = tx({ id: 'old', merchant: 'Bauhaus', booking_date: '2025-11-03' })
    const { user, router } = render('/money?open=transaction:old', { others: [old] })
    const dialog = await screen.findByRole('dialog', { name: 'Bauhaus' })
    const notice = within(dialog).getByTestId('tx-out-of-period')
    await user.click(within(notice).getByTestId('tx-show-month'))
    await waitFor(() => expect(search(router).get('period')).toBe('2025-11'))
    expect(search(router).get('open')).toBe('transaction:old')

    await act(() => router.navigate('/money?open=transaction:gone'))
    expect(await screen.findByTestId('tx-not-found')).toHaveTextContent('не найдена')
  })

  it('shows the reconciliation lock above the tabs and unlocks with a reason', async () => {
    const { calls, user } = render(
      '/money?open=transaction:t1',
      {},
      {
        transactions: {
          getTransactionLock: () => ({ lock: { locked: true, asOf: '2026-10-31', canEdit: true } }),
          unlockTransaction: (req) => {
            calls.unlockTransaction = [...(calls.unlockTransaction ?? []), req]
            return { lock: { locked: false, canEdit: true } }
          },
        },
      },
    )
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const lock = await within(dialog).findByTestId('tx-lock')
    await user.click(within(lock).getByTestId('tx-unlock'))
    await user.type(within(lock).getByTestId('tx-unlock-reason'), 'Fehler in der Kategorie')
    await user.click(within(lock).getByTestId('tx-unlock-confirm'))
    await waitFor(() =>
      expect(calls.unlockTransaction?.[0]).toMatchObject({
        id: 't1',
        reason: 'Fehler in der Kategorie',
      }),
    )
  })

  it('shows the paired booking and lets the owner overrule the pairing', async () => {
    const paired = tx({
      id: 't5',
      merchant: 'REWE',
      is_transfer: true,
      pair: {
        id: 'p1',
        kind: 'wallet_purchase',
        role: 'a',
        transaction_id: 't6',
        account_id: 'a3',
        account_name: 'PayPal',
        account_kind: 'wallet',
        booking_date: day1,
        amount: { amount: '-30.00', currency: 'EUR' },
        name: 'REWE',
      },
    })
    const { calls, user } = render('/money?open=transaction:t5', { transactions: [paired] })
    const dialog = await screen.findByRole('dialog', { name: 'REWE' })
    expect(within(dialog).getByTestId('tx-pair')).toHaveTextContent('Оплачено через PayPal: REWE')
    expect(within(dialog).getByTestId('tx-pair-open')).toHaveAttribute(
      'href',
      expect.stringContaining('open=transaction%3At6'),
    )
    await user.click(within(dialog).getByTestId('tx-mark-spending'))
    await waitFor(() =>
      expect(calls.setTransactionTransfer?.[0]).toMatchObject({
        id: 't5',
        mode: TransferMode.SPENDING,
      }),
    )
  })

  it('links to the same payee and account, keeping the scope', async () => {
    render('/money?open=transaction:t1&scope=household')
    const related = await screen.findByTestId('tx-related')
    expect(within(related).getByTestId('tx-same-counterparty')).toHaveAttribute(
      'href',
      '/money?period=all&q=Muster+GmbH&scope=household',
    )
    expect(within(related).getByTestId('tx-same-account')).toHaveAttribute(
      'href',
      '/money?account=a1&scope=household',
    )
  })
})

// The checks of the old transactions tab (MoneyPage.test.tsx), on finance.v1.
describe('Транзакции: navigation', () => {
  const lastList = (calls: Record<string, unknown[]>) =>
    calls.listTransactions?.at(-1) as Record<string, unknown> | undefined

  it('steps the period with the arrows, [ ] and presets; the URL keeps it and Back restores it', async () => {
    const { calls, user, router } = render('/money')
    await screen.findAllByTestId('tx-row')
    const now = new Date()
    const prev = stepPeriod(thisMonth(now), -1)
    expect(screen.getByTestId('period-next')).toBeDisabled()
    await user.click(screen.getByTestId('period-prev'))
    await waitFor(() =>
      expect(router.state.location.search).toBe(`?period=${periodParam(prev, now)}`),
    )
    await waitFor(() => expect(lastList(calls)?.from).toBe(periodRange(prev, now).from))
    await user.keyboard(']')
    await waitFor(() => expect(router.state.location.search).toBe(''))
    await user.click(screen.getByTestId('period-picker'))
    await user.click(await screen.findByTestId('period-preset-all'))
    await waitFor(() => expect(router.state.location.search).toBe('?period=all'))
    await waitFor(() => expect(lastList(calls)?.from).toBe('2000-01-01'))
    await act(() => router.navigate(-1))
    await waitFor(() => expect(router.state.location.search).toBe(''))
    await waitFor(() =>
      expect(screen.getByTestId('period-picker')).toHaveTextContent(String(now.getFullYear())),
    )
  })

  it('applies a custom range and a month from the grid', async () => {
    const { user, router } = render('/money?period=2026-03')
    await screen.findByTestId('tx-list')
    expect(screen.getByTestId('period-picker')).toHaveTextContent('Март 2026')
    await user.click(screen.getByTestId('period-picker'))
    await user.click(await screen.findByTestId('period-month-2026-01'))
    await waitFor(() => expect(router.state.location.search).toBe('?period=2026-01'))
    await user.click(screen.getByTestId('period-picker'))
    await user.click(await screen.findByTestId('period-preset-custom'))
    // The kit's date fields: day, month and year segments typed in order.
    for (const [id, typed] of [
      ['period-from', '10022026'],
      ['period-to', '05032026'],
    ] as const) {
      const [day] = within(screen.getByTestId(id)).getAllByRole('spinbutton')
      await user.click(day as HTMLElement)
      await user.keyboard(typed)
    }
    await user.click(screen.getByTestId('period-apply'))
    await waitFor(() => expect(router.state.location.search).toBe('?period=2026-02-10..2026-03-05'))
  })

  it('filters by account and category chips, removes one with × and resets all', async () => {
    const { calls, user, router } = render('/money?q=Muster')
    await screen.findAllByTestId('tx-row')
    await user.click(screen.getByTestId('filter-account'))
    await user.click(await screen.findByTestId('account-option-a2'))
    await waitFor(() => expect(lastList(calls)?.accountId).toBe('a2'))
    expect(screen.getByTestId('filter-account')).toHaveTextContent('Счёт: …4931')
    await user.click(screen.getByRole('button', { name: 'Убрать фильтр: Счёт' }))
    await waitFor(() => expect(router.state.location.search).not.toContain('account'))
    await waitFor(() => expect(lastList(calls)?.accountId).toBeUndefined())
    await user.click(screen.getByTestId('filter-category'))
    await user.type(screen.getByPlaceholderText('Найти…'), 'супер')
    await user.click(await screen.findByTestId('category-option-groceries.supermarket'))
    await waitFor(() => expect(lastList(calls)?.category).toBe('groceries.supermarket'))
    await user.click(screen.getByTestId('filters-reset'))
    await waitFor(() => expect(router.state.location.search).toBe(''))
    expect(screen.getByTestId('filter-search')).toHaveValue('')
  })

  it('narrows the KPI totals by the same filters as the table; the review count stays total', async () => {
    const { calls } = render('/money?category=housing&account=a1&q=Muster')
    await waitFor(() => expect(screen.getByTestId('kpi-review')).toHaveTextContent('1'))
    expect(calls.getSummary).toContainEqual(
      expect.objectContaining({ category: 'housing', accountId: 'a1', q: 'Muster' }),
    )
    expect(screen.getByTestId('kpi-period')).toHaveTextContent('по фильтрам')
    // The sidebar count reads the unfiltered summary of this month.
    expect(calls.getSummary).toContainEqual(
      expect.not.objectContaining({ category: expect.anything() }),
    )
  })

  it('shows the true review count in the tab, the KPI and the sidebar', async () => {
    render('/money', { summary: { review: 256 } })
    await waitFor(() => expect(screen.getByTestId('kpi-review')).toHaveTextContent('256'))
    expect(hubTab(/На проверке/)).toHaveTextContent('256')
    expect(screen.getByTestId('hub-count-money')).toHaveTextContent('256')
  })

  it('goes to the review queue with g r and to the rules with g c', async () => {
    const { user, router } = render('/money')
    await screen.findAllByTestId('tx-row')
    await user.keyboard('gc')
    // The rules are in «⚙ Настроить», a drawer over Транзакции.
    await waitFor(() =>
      expect(router.state.location.pathname + router.state.location.search).toBe(
        '/money?configure=rules',
      ),
    )
    expect(await screen.findByTestId('money-configure')).toBeInTheDocument()
    await act(() => router.navigate('/money'))
    await screen.findAllByTestId('tx-row')
    await user.keyboard('gr')
    await waitFor(() => expect(router.state.location.pathname).toBe('/money/review'))
  })

  it('does not move focus out of the modal drawer with /', async () => {
    const { user } = render('/money?open=transaction:t1')
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    dialog.focus()
    await user.keyboard('/')
    expect(screen.getByTestId('filter-search')).not.toHaveFocus()
  })

  it('clears the search with Esc, then leaves the field', async () => {
    const { user, router } = render('/money?q=Muster')
    await screen.findAllByTestId('tx-row')
    const field = screen.getByTestId('filter-search')
    await user.click(field)
    await user.keyboard('{Escape}')
    expect(field).toHaveValue('')
    await waitFor(() => expect(router.state.location.search).toBe(''))
    await user.keyboard('{Escape}')
    expect(field).not.toHaveFocus()
  })

  it('counts «1 из 3+» while more pages exist, loads them, names the source and the account', async () => {
    const { user } = render('/money?open=transaction:t1', {
      pageSize: 3,
      transactions: [tx({}), review, salary, tx({ id: 't4', booking_date: day2 })],
      accounts: [account({ name: 'Konto …2051' })],
    })
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    await waitFor(() => expect(dialog).toHaveTextContent('1 из 3+'))
    expect(dialog).toHaveTextContent('выписка CAMT.053')
    expect(within(dialog).getByTestId('tx-same-account')).toHaveTextContent(
      /Только счёт Konto …2051$/,
    )
    expect(accountLabel({ name: 'Musterbank общий', iban: 'DE02120300000000202051' })).toBe(
      'Musterbank общий …2051',
    )
    await user.keyboard('{Escape}')
    // The last loaded day may go on on the next page: its count and sum say «so far».
    const sums = screen.getAllByTestId('tx-day-sum')
    expect(sums[sums.length - 1]).toHaveTextContent('пока загружено')
    await user.click(screen.getByTestId('tx-more'))
    await waitFor(() => expect(screen.getAllByTestId('tx-row')).toHaveLength(4))
    for (const sum of screen.getAllByTestId('tx-day-sum'))
      expect(sum).not.toHaveTextContent('пока загружено')
  })

  it('makes a failed sync a menu item that closes the menu; a good sync shows its time', async () => {
    const { user, router } = render('/money', {
      accounts: [account({ last_sync_error: 'consent_expired' })],
    })
    await user.click(await screen.findByTestId('add-data-menu'))
    const menu = await screen.findByRole('menu')
    expect(within(menu).queryByTestId('add-data-menu-header')).toBeNull()
    await user.click(within(menu).getByTestId('money-sync-problem-item'))
    await waitFor(() => expect(router.state.location.pathname).toBe('/money/accounts'))
  })

  it('shows the sync time as the menu header when all is well', async () => {
    const { user } = render('/money')
    await user.click(await screen.findByTestId('add-data-menu'))
    const menu = await screen.findByRole('menu')
    await waitFor(() =>
      expect(within(menu).getByTestId('add-data-menu-header')).toHaveTextContent('обновлено'),
    )
  })
})

describe('the booking drawer: links between accounts', () => {
  it('says when a card settlement has no connected card', async () => {
    const settlement = tx({
      id: 'ax1',
      counterparty: 'AMERICAN EXPRESS EUROPE S.A.',
      display_name: 'AMERICAN EXPRESS EUROPE S.A.',
      merchant: '',
      amount: { amount: '-1234.56', currency: 'EUR' },
      pair_hint: 'card_not_connected',
    })
    render('/money?open=transaction:ax1', { transactions: [settlement] })
    expect(await screen.findByTestId('tx-pair-hint')).toHaveTextContent(
      'кредитной карты, а её счёт не подключён',
    )
    expect(screen.getByTestId('tx-mark-internal')).toBeInTheDocument()
  })

  it('shows a broker link and undoes it', async () => {
    const ibkr = tx({
      id: 'ib1',
      counterparty: 'Interactive Brokers Ireland',
      display_name: 'Interactive Brokers Ireland',
      merchant: '',
      amount: { amount: '-1000.00', currency: 'EUR' },
      is_transfer: true,
      category: 'transfers.internal',
      category_source: 'pair',
      broker_link: {
        id: 'l1',
        event_id: 'ev1',
        manual: false,
        broker: 'ibkr',
        account_label: 'IBKR U1234567',
        date: '2026-11-04',
        amount: { amount: '1000.00', currency: 'EUR' },
      },
    })
    const { calls, user } = render('/money?open=transaction:ib1', { transactions: [ibkr] })
    expect(await screen.findByTestId('tx-broker-link')).toHaveTextContent(
      'Пополнение брокерского счёта IBKR U1234567',
    )
    await user.click(screen.getByTestId('tx-broker-unlink'))
    await waitFor(() =>
      expect(calls.rejectLink?.[0]).toMatchObject({
        kind: LinkKind.BROKER,
        aId: 'ib1',
        bId: 'ev1',
      }),
    )
  })

  it('undoes a duplicate from the hidden copy', async () => {
    const copy = tx({
      id: 'd1',
      is_transfer: true,
      category: 'transfers.internal',
      category_source: 'pair',
      pair: {
        id: 'p9',
        kind: 'duplicate',
        role: 'a',
        transaction_id: 'd2',
        account_id: 'a1',
        account_name: 'Musterbank общий',
        account_kind: 'checking',
        booking_date: day1,
        amount: { amount: '-480.00', currency: 'EUR' },
        name: 'Muster GmbH',
        manual: true,
      },
    })
    const { calls, user } = render('/money?open=transaction:d1', { transactions: [copy] })
    expect(await screen.findByTestId('tx-pair')).toHaveTextContent(
      'Дубль операции на Musterbank общий',
    )
    expect(screen.getByTestId('tx-pair-manual')).toBeInTheDocument()
    await user.click(screen.getByTestId('tx-pair-unlink'))
    await waitFor(() =>
      expect(calls.rejectLink?.[0]).toMatchObject({
        kind: LinkKind.DUPLICATE,
        aId: 'd1',
        bId: 'd2',
      }),
    )
  })

  it('hides the owner’s shared booking from the spouse and shows it again', async () => {
    const { calls, user } = render('/money?open=transaction:t1')
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const section = await within(dialog).findByTestId('tx-hide')
    expect(within(section).getByTestId('tx-hide-one')).toHaveTextContent('Скрыть от Олега')
    expect(within(section).getByTestId('tx-hide-rule')).toHaveTextContent(
      'Скрывать всё от «Muster GmbH»',
    )
    await user.click(within(section).getByTestId('tx-hide-one'))
    await waitFor(() =>
      expect(calls.setTransactionHidden?.[0]).toMatchObject({ id: 't1', hidden: true }),
    )
    await user.click(within(section).getByTestId('tx-hide-rule'))
    await waitFor(() =>
      expect(calls.createHideRule?.[0]).toMatchObject({
        transactionId: 't1',
        label: 'Muster GmbH',
      }),
    )
  })

  it('marks a hidden booking in the list and the drawer and offers «Показать снова»', async () => {
    const hidden = tx({ visibility: 'private', hidden_by: 'user' })
    const { calls, user } = render('/money?open=transaction:t1', { transactions: [hidden] })
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(within(dialog).getByTestId('tx-hidden-chip')).toHaveTextContent('скрыто от Олега')
    expect(await screen.findByTestId('tx-hidden-mark')).toHaveTextContent('скрыто от Олега')
    const notice = within(dialog).getByTestId('tx-hidden')
    expect(notice).toHaveTextContent('Скрыто от Олега')
    expect(within(dialog).queryByTestId('tx-hide-one')).toBeNull()
    await user.click(within(notice).getByTestId('tx-unhide'))
    await waitFor(() =>
      expect(calls.setTransactionHidden?.[0]).toMatchObject({ id: 't1', hidden: false }),
    )
  })

  it('offers no hiding for a private account’s or the spouse’s booking', async () => {
    const spouses = tx({ id: 't7', is_mine: false, owner_id: 'other', merchant: 'Bäckerei' })
    render('/money?open=transaction:t2', { transactions: [tx({}), review, spouses] })
    const dialog = await screen.findByRole('dialog', { name: 'Amazon' })
    await within(dialog).findByTestId('tx-category')
    expect(within(dialog).queryByTestId('tx-hide')).toBeNull()
  })

  it('offers no hiding of the spouse’s shared booking', async () => {
    const spouses = tx({ id: 't7', is_mine: false, owner_id: 'other', merchant: 'Bäckerei' })
    render('/money?open=transaction:t7', { transactions: [spouses] })
    const dialog = await screen.findByRole('dialog', { name: 'Bäckerei' })
    await within(dialog).findByTestId('tx-category')
    expect(within(dialog).queryByTestId('tx-hide')).toBeNull()
  })
})
