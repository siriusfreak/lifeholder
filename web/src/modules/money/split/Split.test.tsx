import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import {
  SetTransactionSplitRequestSchema,
  TxSplitSchema,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { testSpouseId } from '../../../test/identity.ts'
import { setupMswServer, testMe } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { fromRest, toRest } from '../../../test/rest.ts'
import type { Category, Transaction } from '../../../test/restTypes.ts'
import { financeServer } from '../financeTestServer.ts'
import { fromCents, inputCents, type SplitRequest, type TxSplit, toCents } from './splitApi.ts'

setupMswServer()

const ME = testMe.id
const SPOUSE = testSpouseId
const eur = (amount: string) => ({ amount, currency: 'EUR' })

function dmTx(over: Partial<Transaction> = {}): Transaction {
  return {
    id: 'dm',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    account_id: 'a1',
    account_name: 'Gemeinschaftskonto',
    booking_date: '2026-11-10',
    amount: eur('-30.00'),
    counterparty: 'DM DROGERIE MARKT',
    display_name: 'DM DROGERIE MARKT',
    purpose: '',
    merchant: 'dm',
    category: 'groceries.drugstore',
    category_source: 'user',
    needs_review: false,
    is_transfer: false,
    source: 'enablebanking',
    created_at: '2026-11-10T10:00:00Z',
    ...over,
  }
}

const suggestion: TxSplit = {
  can_edit: true,
  parts: [],
  labels_mine: false,
  labels_shared: false,
  labels_hidden: false,
  suggestions: [
    {
      source: 'mail',
      source_id: 'rc1',
      merchant: 'dm-drogerie markt',
      is_mine: true,
      items_total: eur('27.50'),
      exceeds: false,
      net_lines: 0,
      parts: [
        {
          category: 'groceries.drugstore',
          amount: eur('-3.45'),
          label: 'Balea Shampoo',
          item_index: 0,
          remainder: false,
        },
        {
          category: 'work.equipment',
          amount: eur('-19.95'),
          label: 'Druckerpapier A4',
          item_index: 1,
          tax_tag: 'werbungskosten',
          remainder: false,
        },
        {
          category: 'groceries.supermarket',
          amount: eur('-4.10'),
          label: 'Schokolade',
          item_index: 2,
          remainder: false,
        },
        { category: 'groceries.drugstore', amount: eur('-2.50'), remainder: true },
      ],
    },
  ],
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
  cat('groceries.drugstore', 'Дрогери', 'groceries'),
  cat('groceries.supermarket', 'Супермаркет', 'groceries'),
  cat('work', 'Работа'),
  cat('work.equipment', 'Рабочие принадлежности', 'work'),
]

// The drawer is on finance.v1: the split operations answer from the in-memory server with the
// REST-shaped handlers of each test (requests and answers converted like the contract tests do).
function rig(
  t: Transaction,
  h: { get: () => TxSplit; put?: (body: SplitRequest) => TxSplit; del?: () => TxSplit },
) {
  const split = (x: TxSplit | undefined) => fromRest(TxSplitSchema, x ?? h.get())
  return financeServer(
    { transactions: [t], categories },
    {
      transactions: {
        getTransactionSplit: () => ({ split: split(h.get()) }),
        setTransactionSplit: (req) => {
          const { id: _, ...body } = toRest(SetTransactionSplitRequestSchema, req, {
            emitDefaults: true,
          }) as SplitRequest & { id: string }
          return { split: split(h.put?.(body)) }
        },
        deleteTransactionSplit: () => ({ split: split(h.del?.()) }),
      },
    },
  ).transport
}

// The split lives in the drawer's «Разделение» tab.
async function splitTab(user: UserEvent): Promise<HTMLElement> {
  const drawer = await screen.findByTestId('tx-detail')
  await user.click(await within(drawer).findByRole('tab', { name: 'Разделение' }))
  return within(drawer).findByTestId('tx-split')
}

describe('cents', () => {
  it('parses and formats without floats', () => {
    expect(toCents('3,45')).toBe(345)
    expect(toCents('-1.5')).toBe(-150)
    expect(toCents('12')).toBe(1200)
    expect(toCents('1.234')).toBeNull()
    expect(toCents('abc')).toBeNull()
    expect(fromCents(-1995)).toBe('-19.95')
    expect(fromCents(5)).toBe('0.05')
    expect(inputCents(1995, true)).toBe('19,95')
  })
})

describe('Split a purchase', () => {
  it('pre-fills the parts from the receipt, keeps the remainder live and saves once', async () => {
    const puts: SplitRequest[] = []
    let current = suggestion
    const transport = rig(dmTx(), {
      get: () => current,
      put: (body) => {
        puts.push(body)
        current = {
          ...suggestion,
          suggestions: [],
          by_me: true,
          labels_mine: true,
          previous_category: 'groceries.drugstore',
          parts: body.parts.map((p) => ({
            category: p.category,
            amount: eur(p.amount),
            remainder: p.remainder ?? false,
            ...(p.label ? { label: p.label } : {}),
            ...(p.person_id ? { person_id: p.person_id } : {}),
          })),
        }
        return current
      },
      del: () => {
        current = suggestion
        return current
      },
    })
    const { user } = renderApp({ path: '/money?open=transaction:dm', transport })
    const section = await splitTab(user)
    await user.click(await within(section).findByTestId('split-from-receipt'))
    const rows = within(section).getAllByTestId('split-row')
    expect(rows).toHaveLength(3)
    expect(within(rows[1] as HTMLElement).getByTestId('split-row-amount')).toHaveValue('19,95')
    expect(within(section).getByTestId('split-remainder')).toHaveTextContent('2,50')

    // The chocolate was the partner's; a cent more on the paper leaves less remainder.
    await user.selectOptions(within(rows[2] as HTMLElement).getByTestId('split-row-person'), SPOUSE)
    const paper = within(rows[1] as HTMLElement).getByTestId('split-row-amount')
    await user.clear(paper)
    await user.type(paper, '20,95')
    expect(within(section).getByTestId('split-remainder')).toHaveTextContent('1,50')
    await user.click(within(section).getByTestId('split-save'))
    await waitFor(() => expect(puts).toHaveLength(1))
    const body = puts[0] as SplitRequest
    expect(body.source).toBe('mail')
    expect(body.source_id).toBe('rc1')
    expect(body.share_labels).toBe(false)
    expect(body.parts.map((p) => p.amount)).toEqual(['-3.45', '-20.95', '-4.10', '-1.50'])
    expect(body.parts[2]?.person_id).toBe(SPOUSE)
    expect(body.parts[3]?.remainder).toBe(true)
    expect(body.parts[1]?.label).toBe('Druckerpapier A4')

    const parts = await within(section).findAllByTestId('split-part')
    expect(parts).toHaveLength(4)
    expect(parts[2]).toHaveTextContent('Олег')
    expect(within(section).getByTestId('split-labels-state')).toHaveTextContent(
      'Названия позиций видите только вы.',
    )
    // Undo of the save removes the split.
    await user.click(within(section).getByTestId('split-revert'))
    await within(section).findByTestId('split-from-receipt')
  })

  it('shows the partner only the categories of a split with private names', async () => {
    const hidden: TxSplit = {
      can_edit: true,
      by_me: false,
      labels_mine: false,
      labels_shared: false,
      labels_hidden: true,
      previous_category: 'groceries.drugstore',
      suggestions: [],
      parts: [
        { category: 'groceries.drugstore', amount: eur('-10.05'), remainder: false },
        { category: 'work.equipment', amount: eur('-19.95'), remainder: false },
      ],
    }
    let deleted = false
    const transport = rig(
      dmTx({
        owner_id: SPOUSE,
        is_mine: false,
        category: 'work.equipment',
        category_source: 'split',
      }),
      {
        get: () => hidden,
        del: () => {
          deleted = true
          return { ...hidden, parts: [], labels_hidden: false }
        },
      },
    )
    const { user } = renderApp({ path: '/money?open=transaction:dm', transport })
    // «Confirm» would replace the parts with the largest part's category: not offered.
    await waitFor(() => expect(screen.getByTestId('tx-save')).toBeDisabled())
    const section = await splitTab(user)
    const parts = await within(section).findAllByTestId('split-part')
    expect(parts).toHaveLength(2)
    expect(parts[1]).toHaveTextContent('—')
    expect(within(section).getByTestId('split-labels-hidden')).toBeInTheDocument()
    expect(within(section).queryByTestId('split-share')).toBeNull()
    await user.click(within(section).getByTestId('split-undo'))
    await waitFor(() => expect(deleted).toBe(true))
    expect(await within(section).findByTestId('split-done')).toHaveTextContent(
      'Разделение отменено.',
    )
  })

  it('keeps the other member’s shared names shared when the partner restores the split', async () => {
    const shared: TxSplit = {
      can_edit: true,
      by_me: false,
      labels_mine: false,
      labels_shared: false,
      labels_hidden: false,
      previous_category: 'groceries.drugstore',
      suggestions: [],
      parts: [
        {
          category: 'groceries.drugstore',
          amount: eur('-10.05'),
          label: 'Balea Shampoo',
          source: 'mail',
          source_id: 'rc1',
          item_index: 0,
          remainder: false,
        },
        {
          category: 'work.equipment',
          amount: eur('-19.95'),
          label: 'Druckerpapier A4',
          source: 'mail',
          source_id: 'rc1',
          item_index: 1,
          remainder: false,
        },
      ],
    }
    let body: SplitRequest | undefined
    const transport = rig(
      dmTx({
        owner_id: SPOUSE,
        is_mine: false,
        category: 'work.equipment',
        category_source: 'split',
      }),
      {
        get: () => shared,
        del: () => ({ ...shared, parts: [] }),
        put: (b) => {
          body = b
          return shared
        },
      },
    )
    const { user } = renderApp({ path: '/money?open=transaction:dm', transport })
    const section = await splitTab(user)
    expect(await within(section).findAllByTestId('split-part')).toHaveLength(2)
    await user.click(within(section).getByTestId('split-undo'))
    await user.click(await within(section).findByTestId('split-revert'))
    await waitFor(() => expect(body).toBeDefined())
    expect(body?.share_labels).toBe(true)
    expect(body?.parts[1]?.label).toBe('Druckerpapier A4')
  })

  it('splits by hand and refuses parts larger than the payment', async () => {
    const puts: SplitRequest[] = []
    const transport = rig(dmTx({ visibility: 'private' }), {
      get: () => ({ ...suggestion, suggestions: [] }),
      put: (b) => {
        puts.push(b)
        return { ...suggestion, suggestions: [] }
      },
    })
    const { user } = renderApp({ path: '/money?open=transaction:dm', transport })
    const section = await splitTab(user)
    await user.click(await within(section).findByTestId('split-manual'))
    const rows = within(section).getAllByTestId('split-row')
    // A private booking: no «whose» choice.
    expect(within(section).queryByTestId('split-row-person')).toBeNull()
    await user.type(within(rows[0] as HTMLElement).getByTestId('split-row-amount'), '40')
    await user.selectOptions(
      within(rows[1] as HTMLElement).getByTestId('split-row-category'),
      'work.equipment',
    )
    await user.type(within(rows[1] as HTMLElement).getByTestId('split-row-amount'), '1')
    expect(within(section).getByTestId('split-over')).toBeInTheDocument()
    expect(within(section).getByTestId('split-save')).toBeDisabled()
    const first = within(rows[0] as HTMLElement).getByTestId('split-row-amount')
    await user.clear(first)
    await user.type(first, '20')
    await user.click(within(section).getByTestId('split-save'))
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0]?.parts.map((p) => [p.category, p.amount, p.remainder ?? false])).toEqual([
      ['groceries.drugstore', '-20.00', false],
      ['work.equipment', '-1.00', false],
      ['groceries.drugstore', '-9.00', true],
    ])
    expect(puts[0]?.source).toBeUndefined()
  })
})
