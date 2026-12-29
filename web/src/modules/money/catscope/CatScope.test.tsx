import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import {
  CategorizeScopedRequestSchema,
  CategorizeScopedResponseSchema,
  PreviewCategoryScopeResponseSchema,
} from '../../../gen/lifeholder/finance/v1/categories_pb.ts'
import { server, setupMswServer, testMe } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { fromRest, toRest } from '../../../test/rest.ts'
import type { Category, ImportPreview, Transaction } from '../../../test/restTypes.ts'
import { financeServer } from '../financeTestServer.ts'
import type { ScopePreview } from './api.ts'

setupMswServer()

const eur = (amount: string) => ({ amount, currency: 'EUR' })

function reweTx(over: Partial<Transaction> = {}): Transaction {
  return {
    id: 'rw',
    owner_id: testMe.id,
    is_mine: true,
    visibility: 'private',
    account_id: 'a1',
    account_name: 'Giro',
    booking_date: '2026-11-10',
    amount: eur('-23.40'),
    counterparty: 'REWE Markt GmbH',
    display_name: 'REWE Markt GmbH',
    purpose: 'Kartenzahlung',
    merchant: 'REWE',
    category: 'shopping',
    category_source: 'llm',
    category_confidence: 0.7,
    needs_review: false,
    is_transfer: false,
    source: 'enablebanking',
    created_at: '2026-11-10T10:00:00Z',
    ...over,
  }
}

const cat = (key: string, ru: string, parent?: string): Category => ({
  key,
  kind: 'expense',
  name_de: ru,
  name_ru: ru,
  name_en: ru,
  ...(parent ? { parent } : {}),
})
const categories: Category[] = [
  cat('groceries', 'Продукты'),
  cat('groceries.supermarket', 'Супермаркет', 'groceries'),
  cat('shopping', 'Покупки'),
]

function base() {
  server.use(
    http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
    http.get('*/api/finance/transactions', () =>
      HttpResponse.json({ items: [], next_cursor: null }),
    ),
    http.get('*/api/finance/accounts', () => HttpResponse.json([])),
    http.get('*/api/finance/imports', () => HttpResponse.json([])),
    http.get('*/api/finance/transactions/:id/story', () =>
      HttpResponse.json({ candidates: [], can_edit: false }),
    ),
    http.get('*/api/finance/transactions/:id/split', () =>
      HttpResponse.json({
        can_edit: true,
        parts: [],
        labels_mine: false,
        labels_shared: false,
        labels_hidden: false,
        suggestions: [],
      }),
    ),
  )
}

const scopePreview: ScopePreview = {
  key: { field: 'merchant', value: 'rewe', label: 'REWE', intermediary: false },
  no_auto: false,
  future: 2,
  retro: 7,
  locked: 1,
  protected: 3,
  shadowed: 0,
  same: 0,
  auto: 9,
  sample: [
    {
      id: 'x1',
      booking_date: '2026-10-02',
      amount: eur('-11.00'),
      name: 'REWE',
      account_name: 'Giro',
      category: 'shopping',
      category_source: 'llm',
      needs_review: false,
      outcome: 'change',
    },
  ],
}

// The drawer is on finance.v1: the booking, the scope preview and the scoped save answer from the
// in-memory server; the requests come back in the REST shape for comparison.
function scoped(t: Transaction, preview: ScopePreview, result: unknown) {
  const previews: string[] = []
  const bodies: unknown[] = []
  const server = financeServer(
    { transactions: [t], categories },
    {
      categories: {
        previewCategoryScope: (req) => {
          previews.push(req.category)
          return fromRest(PreviewCategoryScopeResponseSchema, preview)
        },
        categorizeScoped: (req) => {
          bodies.push(toRest(CategorizeScopedRequestSchema, req))
          return fromRest(CategorizeScopedResponseSchema, result)
        },
      },
    },
  )
  return { previews, bodies, transport: server.transport }
}

describe('Category correction scope (§9.66)', () => {
  it('previews the scopes and saves retroactively with «never guess»', async () => {
    const result = {
      transaction: reweTx({ category: 'groceries.supermarket', category_source: 'user' }),
      rule: {
        id: 'r1',
        owner_id: testMe.id,
        is_mine: true,
        visibility: 'private',
        field: 'merchant',
        op: 'equals',
        value: 'rewe',
        direction: 'any',
        category: 'groceries.supermarket',
        status: 'active',
        priority: 0,
        hits: 0,
        created_at: '2026-11-20T10:00:00Z',
      },
      applied: 7,
      locked: 1,
      no_auto: true,
    }
    const { previews, bodies, transport } = scoped(reweTx(), scopePreview, result)
    const { user } = renderApp({ path: '/money?open=transaction:rw', transport })
    const detail = await screen.findByTestId('tx-detail')
    await waitFor(() => expect(detail).toHaveTextContent('REWE'))
    await user.selectOptions(within(detail).getByTestId('tx-category'), 'groceries.supermarket')
    await user.click(within(detail).getByTestId('tx-scope-open'))
    const box = await within(detail).findByTestId('tx-scope')
    await waitFor(() => expect(box).toHaveTextContent('сейчас в проверке: 2'))
    expect(previews).toEqual(['groceries.supermarket'])
    expect(box).toHaveTextContent('Изменится операций: 7')
    expect(box).toHaveTextContent('закреплено сверкой: 1')
    expect(box).toHaveTextContent('задано вручную: 3')
    expect(within(box).getByTestId('tx-scope-one')).toBeChecked()
    await user.click(within(box).getByTestId('tx-scope-retroactive'))
    expect(within(box).getByTestId('tx-scope-sample')).toHaveTextContent(
      'Покупки → Продукты · Супермаркет',
    )
    await user.click(within(box).getByTestId('tx-scope-never'))
    expect(box).toHaveTextContent('Сейчас угадано автоматически: 9')
    await user.click(screen.getByTestId('tx-save'))
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toEqual({
      id: 'rw',
      category: 'groceries.supermarket',
      scope: 'retroactive',
      never_auto: true,
      tax_tag: '',
    })
    expect(await within(detail).findByTestId('tx-scope-done')).toHaveTextContent(
      'правило для «REWE» включено; изменено ещё: 7. Не тронуто из-за сверки: 1.',
    )
  })

  it('does not carry the old category tax tag into a merchant-wide correction', async () => {
    const { bodies, transport } = scoped(
      reweTx({ category: 'groceries', category_source: 'llm', tax_tag: 'werbungskosten' }),
      scopePreview,
      {
        transaction: reweTx({ category: 'groceries.supermarket', category_source: 'user' }),
        applied: 0,
        locked: 0,
        no_auto: false,
      },
    )
    const { user } = renderApp({ path: '/money?open=transaction:rw', transport })
    const detail = await screen.findByTestId('tx-detail')
    await waitFor(() => expect(within(detail).getByTestId('tx-tag')).toHaveValue('werbungskosten'))
    await user.selectOptions(within(detail).getByTestId('tx-category'), 'groceries.supermarket')
    expect(within(detail).getByTestId('tx-tag')).toHaveValue('')
    await user.click(within(detail).getByTestId('tx-scope-open'))
    const box = await within(detail).findByTestId('tx-scope')
    await user.click(within(box).getByTestId('tx-scope-retroactive'))
    await user.click(screen.getByTestId('tx-save'))
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect((bodies[0] as { tax_tag?: string }).tax_tag).toBe('')
  })

  it('offers only this booking for a payment intermediary', async () => {
    const { transport } = scoped(
      reweTx({ merchant: 'PayPal', counterparty: 'PayPal Europe' }),
      {
        ...scopePreview,
        key: { field: 'merchant', value: 'paypal', label: 'PayPal', intermediary: true },
      },
      { applied: 0, locked: 0, no_auto: false },
    )
    const { user } = renderApp({ path: '/money?open=transaction:rw', transport })
    const detail = await screen.findByTestId('tx-detail')
    await user.click(await within(detail).findByTestId('tx-scope-open'))
    expect(await within(detail).findByTestId('tx-scope-intermediary')).toHaveTextContent(
      'платёжный посредник',
    )
    expect(within(detail).queryByTestId('tx-scope-merchant')).toBeNull()
    expect(within(detail).getByTestId('tx-scope-never')).toBeInTheDocument()
  })

  it('lists and removes merchants without automatic guesses', async () => {
    base()
    let list = [
      {
        id: 'n1',
        field: 'merchant',
        value: 'rewe',
        label: 'REWE',
        created_at: '2026-11-20T10:00:00Z',
      },
    ]
    server.use(
      http.get('*/api/finance/rules', () => HttpResponse.json([])),
      http.get('*/api/finance/merchant-noauto', () => HttpResponse.json(list)),
      http.delete('*/api/finance/merchant-noauto/n1', () => {
        list = []
        return new HttpResponse(null, { status: 204 })
      }),
    )
    // A part of «⚙ Настроить».
    const { user } = renderApp({ path: '/money?configure=noauto' })
    const card = await screen.findByTestId('noauto-card')
    expect(await within(card).findByTestId('noauto-row')).toHaveTextContent('REWE · продавец')
    await user.click(within(card).getByTestId('noauto-remove'))
    expect(await within(card).findByTestId('noauto-empty')).toBeInTheDocument()
  })
})

const preview: ImportPreview = {
  format: 'csv:amex',
  bank: 'American Express',
  filename: 'activity.csv',
  account: { name: 'American Express …10001', kind: 'card', source: 'file', new: true },
  cards: ['10001', '20002'],
  from: '2026-11-13',
  to: '2026-12-20',
  counts: { new: 3, excluded: 0, duplicate: 1, other_source: 0, too_old: 0, possible: 1, pairs: 0 },
  total: 4,
  rows: [
    {
      index: 0,
      booking_date: '2026-12-20',
      amount: eur('-58.40'),
      counterparty: 'MUSTERMARKT 0815 MUSTERSTADT',
      purpose: '',
      status: 'new',
    },
    {
      index: 1,
      booking_date: '2026-12-19',
      amount: eur('-17.90'),
      counterparty: 'BUCHHANDLUNG BEISPIEL MUSTERSTADT',
      purpose: '',
      status: 'new',
      possible: {
        id: 'p1',
        booking_date: '2026-12-17',
        amount: eur('-17.90'),
        name: 'BUCHHANDLUNG BSP',
        account_name: 'Amex Karte',
        source: 'enablebanking',
        reason: 'near_day_amount',
      },
    },
    {
      index: 2,
      booking_date: '2026-12-15',
      amount: eur('-26.38'),
      counterparty: 'DEMO GAMES',
      purpose: '',
      status: 'new',
    },
    {
      index: 3,
      booking_date: '2026-12-10',
      amount: eur('29.99'),
      counterparty: 'AMAZON.DE',
      purpose: '',
      status: 'duplicate',
      match: { reason: 'repeated_reference' },
    },
  ],
  overlaps: [
    { account_id: 'eb1', account_name: 'Amex Karte', source: 'enablebanking', matches: 4 },
  ],
}

describe('Import preview (§9.66)', () => {
  it('shows the file before importing, unticks possible duplicates and commits the rest', async () => {
    base()
    const previewed: (string | null)[] = []
    const imports: FormData[] = []
    server.use(
      http.post('*/api/finance/imports/preview', async ({ request }) => {
        const form = await request.formData()
        previewed.push(form.get('account_id') as string | null)
        return HttpResponse.json(
          form.get('account_id')
            ? {
                ...preview,
                account: {
                  id: 'eb1',
                  name: 'Amex Karte',
                  kind: 'card',
                  source: 'enablebanking',
                  new: false,
                },
                overlaps: [],
              }
            : preview,
        )
      }),
      http.post('*/api/finance/imports', async ({ request }) => {
        imports.push(await request.formData())
        return HttpResponse.json(
          {
            id: 'i1',
            account_id: 'eb1',
            account_name: 'Amex Karte',
            format: 'csv:amex',
            filename: 'activity.csv',
            imported: 2,
            duplicates: 1,
            skipped_old: 0,
            created_at: '2026-11-20T10:00:00Z',
          },
          { status: 201 },
        )
      }),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const card = await screen.findByTestId('import-card')
    expect(within(card).getByTestId('import-preview-toggle')).toBeChecked()
    await user.upload(
      within(card).getByTestId('import-file'),
      new File(['Datum,Beschreibung'], 'activity.csv', { type: 'text/csv' }),
    )
    const pv = await within(card).findByTestId('import-preview')
    expect(within(pv).getByTestId('pv-account')).toHaveTextContent(
      'Будет создан счёт «American Express …10001»',
    )
    expect(pv).toHaveTextContent('Карты в файле: …10001, …20002')
    expect(within(pv).getByTestId('pv-counts')).toHaveTextContent('Новых: 3 · уже есть: 1')
    expect(within(pv).getByTestId('pv-overlap')).toHaveTextContent('«Amex Karte» (банк онлайн)')
    const boxes = within(pv).getAllByTestId('pv-include')
    expect(boxes).toHaveLength(3)
    expect(boxes[1]).not.toBeChecked()
    expect(within(pv).getByTestId('pv-possible-why')).toHaveTextContent(
      'та же сумма в пределах 3 дней',
    )
    expect(within(pv).getByTestId('pv-commit')).toHaveTextContent('Импортировать 2')

    // Into the connected card instead: previewed again with that account.
    await user.click(within(pv).getByTestId('pv-use-account'))
    await waitFor(() => expect(previewed).toEqual([null, 'eb1']))
    const pv2 = await within(card).findByTestId('import-preview')
    await waitFor(() =>
      expect(within(pv2).getByTestId('pv-account')).toHaveTextContent('Счёт: Amex Karte'),
    )
    await user.click(within(pv2).getAllByTestId('pv-include')[2] as HTMLElement)
    await user.click(within(pv2).getByTestId('pv-commit'))
    await waitFor(() => expect(imports).toHaveLength(1))
    const form = imports[0] as FormData
    expect(form.get('account_id')).toBe('eb1')
    expect(form.get('skip_rows')).toBe('1,2')
    expect(await within(card).findByTestId('import-results')).toHaveTextContent(
      'activity.csv: новых 2, уже было 1',
    )
    expect(within(card).queryByTestId('import-preview')).toBeNull()
  })

  it('keeps rows left out at an earlier import unticked', async () => {
    base()
    const imports: FormData[] = []
    const again: ImportPreview = {
      ...preview,
      counts: { ...preview.counts, excluded: 1 },
      overlaps: [],
      again: {
        id: 'i0',
        account_id: 'eb1',
        account_name: 'Amex Karte',
        format: 'csv:amex',
        filename: 'activity.csv',
        imported: 1,
        duplicates: 1,
        skipped_old: 0,
        created_at: '2026-11-20T10:00:00Z',
      },
      rows: preview.rows.map((r) => (r.index === 2 ? { ...r, excluded: true } : r)),
    }
    server.use(
      http.post('*/api/finance/imports/preview', () => HttpResponse.json(again)),
      http.post('*/api/finance/imports', async ({ request }) => {
        imports.push(await request.formData())
        return HttpResponse.json(again.again, { status: 200 })
      }),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const card = await screen.findByTestId('import-card')
    await user.upload(
      within(card).getByTestId('import-file'),
      new File(['Datum,Beschreibung'], 'activity.csv', { type: 'text/csv' }),
    )
    const pv = await within(card).findByTestId('import-preview')
    expect(within(pv).getByTestId('pv-excluded')).toHaveTextContent(
      'Строк, исключённых при прошлом импорте: 1',
    )
    const boxes = within(pv).getAllByTestId('pv-include')
    expect(boxes[2]).not.toBeChecked()
    expect(within(pv).getByTestId('pv-excluded-why')).toHaveTextContent('исключена в прошлый раз')
    expect(within(pv).getByTestId('pv-commit')).toHaveTextContent('Импортировать 1')
    // Ticking both back sends an empty list: it replaces the earlier choice.
    await user.click(boxes[1] as HTMLElement)
    await user.click(boxes[2] as HTMLElement)
    await user.click(within(pv).getByTestId('pv-commit'))
    await waitFor(() => expect(imports).toHaveLength(1))
    expect((imports[0] as FormData).get('skip_rows')).toBe('')
  })

  it('reports a file the preview refuses', async () => {
    base()
    server.use(
      http.post('*/api/finance/imports/preview', () =>
        HttpResponse.json(
          { type: 'about:blank', title: 'x', status: 415, code: 'unknown_format' },
          { status: 415 },
        ),
      ),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const card = await screen.findByTestId('import-card')
    await user.upload(within(card).getByTestId('import-file'), new File(['x'], 'x.txt'))
    expect(await within(card).findByTestId('import-results')).toHaveTextContent('x.txt')
    expect(within(card).queryByTestId('import-preview')).toBeNull()
  })
})
