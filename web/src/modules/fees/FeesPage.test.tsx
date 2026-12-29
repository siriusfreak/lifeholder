import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { MoneySchema } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  type AccountTotal,
  FeeKind,
  FeeService,
  type GetFeesResponse,
  GetFeesResponseSchema,
  type Hint,
  HintCode,
  HintSchema,
  type Item,
  ItemSchema,
  SourceKind,
} from '../../gen/lifeholder/fees/v1/fees_pb.ts'
import { meInEnglish } from '../../test/identity.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { chooseScope } from '../../test/shell.ts'
import { createTestTransport } from '../../test/transport.ts'
import { hintLink, sourceLink } from './api.ts'

const eur = (amount: string) => create(MoneySchema, { amount, currency: 'EUR' })
const totals = (paid: string, count: number) => ({
  paid: eur(paid),
  estimated: eur('0.00'),
  claimed: eur('0.00'),
  count,
})

const item = (over: MessageInitShape<typeof ItemSchema>): Item =>
  create(ItemSchema, {
    id: 'i1',
    kind: FeeKind.ACCOUNT,
    sourceKind: SourceKind.TRANSACTION,
    sourceId: 't1',
    accountKey: 'account:a1',
    accountLabel: 'Sparkasse Giro',
    counterparty: 'Sparkasse',
    bookedOn: '2026-10-30',
    amount: eur('15.00'),
    estimated: false,
    claimed: false,
    detail: 'keyword',
    dismissed: false,
    mine: true,
    shared: false,
    ...over,
  })

const hint = (over: MessageInitShape<typeof HintSchema>): Hint =>
  create(HintSchema, {
    id: 'h1',
    code: HintCode.FREE_ACCOUNT,
    accountKey: 'account:a1',
    accountLabel: 'Sparkasse Giro',
    paid: eur('60.00'),
    saving: eur('60.00'),
    count: 4,
    altKey: '',
    altLabel: '',
    dismissed: false,
    mine: true,
    shared: false,
    hasTask: true,
    ...over,
  })

const accounts: MessageInitShape<typeof GetFeesResponseSchema>['accounts'] = [
  {
    key: 'account:a1',
    label: 'Sparkasse Giro',
    shared: false,
    ...totals('15.00', 1),
    kinds: [{ kind: FeeKind.ACCOUNT, ...totals('15.00', 1) }],
  },
  {
    key: 'account:j1',
    label: 'Joint Visa',
    shared: true,
    ...totals('3.09', 1),
    kinds: [{ kind: FeeKind.FX_MARKUP, ...totals('3.09', 1) }],
  },
]

const overview: GetFeesResponse = create(GetFeesResponseSchema, {
  from: '2025-11-22',
  to: '2026-11-21',
  total: { paid: eur('18.09'), estimated: eur('24.00'), claimed: eur('7.50'), count: 4 },
  categories: [],
  accounts,
  items: [
    item({}),
    item({
      id: 'i2',
      kind: FeeKind.FX_MARKUP,
      accountKey: 'account:j1',
      accountLabel: 'Joint Visa',
      counterparty: 'SHOP NYC',
      amount: eur('3.09'),
      shared: true,
      fx: {
        currency: 'USD',
        amount: { amount: '100.00', currency: 'USD' },
        ecbRate: '1.1',
        ecbDay: '2026-06-02',
      },
    }),
    item({
      id: 'i3',
      kind: FeeKind.INSTALMENT,
      sourceKind: SourceKind.SUBSCRIPTION,
      sourceId: 's1',
      accountKey: 'subscription:s1',
      accountLabel: 'Kfz HUK',
      counterparty: 'Kfz HUK',
      amount: eur('24.00'),
      estimated: true,
      shared: true,
    }),
    item({
      id: 'i4',
      kind: FeeKind.DUNNING,
      sourceKind: SourceKind.DUNNING_LETTER,
      sourceId: 'l1',
      accountKey: 'dunning',
      accountLabel: '',
      counterparty: 'Stadtwerke',
      amount: eur('7.50'),
      claimed: true,
    }),
  ],
  hints: [
    hint({}),
    hint({
      id: 'h2',
      code: HintCode.FX_CARD,
      accountKey: 'account:j1',
      accountLabel: 'Joint Visa',
      paid: eur('3.09'),
      saving: eur('3.09'),
      altKey: 'account:v1',
      altLabel: 'Musterkarte',
      shared: true,
      hasTask: false,
    }),
    hint({ id: 'h3', code: HintCode.BROKER, dismissed: true, hasTask: false }),
  ],
  accountFees: true,
  checkedAt: timestampFromDate(new Date('2026-11-21T08:40:00Z')),
})

// An in-memory FeeService answering the overview.
function fees(o: GetFeesResponse, impl: Partial<Parameters<typeof serve>[0]> = {}) {
  return serve({ getFees: () => o, ...impl })
}
function serve(impl: {
  getFees: () => GetFeesResponse
  checkFees?: () => object
  setFeeItemDismissed?: (req: { id: string; dismissed: boolean }) => object
  setFeeHintDismissed?: (req: { id: string; dismissed: boolean }) => object
}) {
  return createTestTransport((router) => router.service(FeeService, impl))
}

const noAccounts: AccountTotal[] = []

describe('FeesPage', () => {
  it('shows totals, hints with links, the tax link and every fee; filters and dismisses', async () => {
    const puts: { url: string; body: unknown }[] = []
    let checks = 0
    const transport = fees(overview, {
      checkFees: () => {
        checks++
        return {}
      },
      setFeeItemDismissed: (req) => {
        puts.push({ url: `items/${req.id}`, body: { dismissed: req.dismissed } })
        return {}
      },
      setFeeHintDismissed: (req) => {
        puts.push({ url: `hints/${req.id}`, body: { dismissed: req.dismissed } })
        return {}
      },
    })
    const { user } = renderApp({ path: '/fees', transport })
    expect(await screen.findByTestId('fee-paid')).toHaveTextContent('18,09')
    expect(screen.getByTestId('fee-estimated')).toHaveTextContent('24,00')
    expect(screen.getByTestId('fee-claimed')).toHaveTextContent('7,50')

    const hints = screen.getAllByTestId('fee-hint')
    expect(hints).toHaveLength(2)
    expect(hints[0]).toHaveTextContent('Kontoführung')
    expect(hints[0]).toHaveTextContent('Задача создана')
    expect(within(hints[0] as HTMLElement).getByRole('link')).toHaveAttribute('href', '/tax')
    expect(hints[1]).toHaveTextContent('картой «Musterkarte»')
    expect(screen.getByText('Скрытые советы (1)')).toBeInTheDocument()
    expect(screen.getByTestId('fee-tax-note')).toHaveTextContent('Kontoführungspauschale 16 €')

    const rows = screen.getAllByTestId('fee-item')
    expect(rows).toHaveLength(4)
    expect(within(rows[1] as HTMLElement).getByTestId('fee-fx')).toHaveTextContent('100,00 USD')
    expect(within(rows[1] as HTMLElement).getByRole('link')).toHaveAttribute('href', '/money?tx=t1')
    expect(rows[2]).toHaveTextContent('оценка')
    expect(rows[3]).toHaveTextContent('требуют')

    // A click on a kind filters the list.
    await user.click(screen.getByTestId('fee-kind-fx_markup'))
    expect(screen.getAllByTestId('fee-item')).toHaveLength(1)
    await user.click(screen.getByText('Показать все'))

    // The header's «Общие» keeps shared rows only and recomputes the totals.
    await chooseScope(user, 'Общие')
    expect(screen.getAllByTestId('fee-item')).toHaveLength(2)
    expect(screen.getByTestId('fee-paid')).toHaveTextContent('3,09')
    expect(screen.queryByTestId('fee-tax-note')).not.toBeInTheDocument()
    await chooseScope(user, 'Все')

    const fresh = screen.getAllByTestId('fee-item')
    await user.click(within(fresh[0] as HTMLElement).getByTestId('fee-item-toggle'))
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0]).toEqual({ url: 'items/i1', body: { dismissed: true } })
    await user.click(
      within(screen.getAllByTestId('fee-hint')[0] as HTMLElement).getByTestId('fee-hint-toggle'),
    )
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts[1]?.url).toBe('hints/h1')

    await user.click(screen.getByTestId('fee-check'))
    await waitFor(() => expect(checks).toBe(1))
  })

  it('says when there is nothing, in English', async () => {
    const transport = fees({
      ...overview,
      total: create(GetFeesResponseSchema, { total: totals('0.00', 0) }).total,
      accounts: noAccounts,
      items: [],
      hints: [],
      accountFees: false,
    })
    meInEnglish()
    renderApp({ path: '/fees', locale: 'en', transport })
    expect(await screen.findByTestId('fee-empty')).toHaveTextContent('No fees found')
    expect(screen.getByTestId('fee-hints')).toHaveTextContent('Nothing to suggest yet')
    expect(screen.queryByTestId('fee-claimed')).not.toBeInTheDocument()
  })

  it('names a broker fee instead of the broker booking line and counts charges with plurals', async () => {
    const transport = fees({
      ...overview,
      items: [
        item({
          id: 'b1',
          kind: FeeKind.BROKER,
          sourceKind: SourceKind.BROKER_EVENT,
          detail: 'trade',
          counterparty: 'Sell trade XX0000000000 EXAMPLE FUND, quantity: 1.5',
        }),
      ],
      hints: [],
    })
    renderApp({ path: '/fees?scope=mine', transport })
    const row = await screen.findByTestId('fee-item')
    const link = within(row).getByRole('link')
    expect(link).toHaveTextContent('Комиссия за сделку')
    expect(link).toHaveAttribute('title', 'Sell trade XX0000000000 EXAMPLE FUND, quantity: 1.5')
    expect(screen.getByTestId('fee-kpis')).toHaveTextContent('1 списание')
  })

  it('formats a single amount from its decimal string, not a float', async () => {
    const transport = fees({
      ...overview,
      items: [item({ id: 'big', amount: eur('12345678901234.57') })],
      hints: [hint({ saving: eur('9007199254740993.01') })],
    })
    renderApp({ path: '/fees?scope=mine', transport })
    const row = await screen.findByTestId('fee-item')
    // As a float, 12345678901234.57 prints …234,56 and 9007199254740993.01 …992,00.
    expect(row.textContent?.replace(/\s/g, ' ')).toContain('12 345 678 901 234,57')
    expect((await screen.findByText(/9 007 199 254 740 993,01/)).textContent).toBeTruthy()
  })

  it('links sources and hints', () => {
    expect(sourceLink(item({ sourceKind: SourceKind.SUBSCRIPTION, sourceId: 's9' }))).toBe(
      '/subscriptions?sub=s9',
    )
    expect(sourceLink(item({ sourceKind: SourceKind.DUNNING_LETTER }))).toBe('/dunning')
    expect(sourceLink(item({ sourceKind: SourceKind.BROKER_EVENT }))).toBe('/invest')
    expect(hintLink(hint({ code: HintCode.PAY_YEARLY, accountKey: 'subscription:s9' })).to).toBe(
      '/subscriptions?sub=s9',
    )
    expect(hintLink(hint({ code: HintCode.ATM })).to).toBe('/money/accounts')
  })
})
