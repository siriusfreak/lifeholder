import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  Depreciation,
  LineDecision,
  LineFlag,
  ListTaxPurchasesRequestDecision,
  PurchaseLineFxSource,
  PurchaseLinePaymentChannel,
  type PurchaseLineSchema,
  PurchaseOverviewBackfillState,
  type PurchaseOverviewSchema,
  PurchasePersonItemizingBeats,
  type PurchasePersonSchema,
} from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { rpcError } from '../../test/transport.ts'
import {
  type Call,
  eur,
  ME,
  preloadViews,
  recorder,
  SPOUSE,
  taxTransport,
} from './fixtures.test-utils.ts'
import { messages } from './i18n.ts'

setupMswServer()
preloadViews()

type LineInit = MessageInitShape<typeof PurchaseLineSchema>
type OverviewInit = MessageInitShape<typeof PurchaseOverviewSchema>
type PersonInit = MessageInitShape<typeof PurchasePersonSchema>

const TX = '00000000-0000-4000-8000-0000000000c1'
const EXT = '00000000-0000-4000-8000-0000000000e1'
const L1 = '00000000-0000-4000-8000-000000000401'
const L2 = '00000000-0000-4000-8000-000000000402'
const L3 = '00000000-0000-4000-8000-000000000403'
const L4 = '00000000-0000-4000-8000-000000000404'
const L5 = '00000000-0000-4000-8000-000000000405'

const mac: LineInit = {
  id: L1,
  purchaseId: 'p1',
  merchant: 'Apple',
  merchantNorm: 'apple',
  description: 'MacBook Air 13',
  amountEur: eur('2499.00'),
  currency: 'EUR',
  paidOn: '2025-04-01',
  acquiredOn: '2025-04-03',
  paymentChannel: PurchaseLinePaymentChannel.CARD,
  category: 'wk.arbeitsmittel',
  subcategory: 'computer',
  confidence: 0.82,
  classifier: 'llm:model',
  reason: 'it_equipment',
  decision: LineDecision.PENDING,
  personUserId: ME,
  workShare: '0.5000',
  workShareDefault: true,
  deductibleThisYearEur: eur('1249.50'),
  taxYear: 2025,
  gwgStatus: { unitNet: eur('2100.00'), method: Depreciation.ONE_YEAR },
  visibility: Visibility.PRIVATE,
  isMine: true,
  evidence: [
    {
      id: 'ev1',
      subjectKind: 'mail_extraction',
      subjectId: EXT,
      role: 'receipt',
      title: 'Apple',
      amount: '2499.00',
      currency: 'EUR',
      url: `/inbox?open=mail_extraction:${EXT}`,
    },
    { id: 'ev2', subjectKind: 'transaction', subjectId: TX, role: 'payment' },
  ],
}

const klarnaCleaning: LineInit = {
  ...mac,
  id: L2,
  purchaseId: 'p2',
  merchant: 'Helpling',
  merchantNorm: 'helpling',
  description: 'Fensterreinigung',
  amountEur: eur('90.00'),
  category: '35a.haushaltsnah',
  subcategory: 'cleaning',
  paymentChannel: PurchaseLinePaymentChannel.KLARNA,
  personUserId: undefined,
  workShare: '1.0000',
  deductibleThisYearEur: eur('0.00'),
  gwgStatus: undefined,
  visibility: Visibility.HOUSEHOLD,
  isMine: false,
  flags: [LineFlag.KLARNA_CHECK],
  evidence: [{ subjectKind: 'mail_extraction', role: 'receipt', hidden: true, ownerName: 'Олег' }],
}

function person(over: Partial<PersonInit> = {}): PersonInit {
  return {
    userId: ME,
    wkConfirmedEur: eur('0.00'),
    wkSuggestedEur: eur('1249.50'),
    commuteEur: eur('600.00'),
    homeofficeEur: eur('300.00'),
    pauschbetragEur: eur('1230.00'),
    itemizingBeats: PurchasePersonItemizingBeats.IF_ACCEPTED,
    gainEur: eur('0.00'),
    gainIfAcceptedEur: eur('275.00'),
    ...over,
  } as PersonInit
}

function register(lines: LineInit[], persons: PersonInit[] = [person()]): OverviewInit {
  const byCat = new Map<string, LineInit[]>()
  for (const l of lines) byCat.set(l.category ?? '', [...(byCat.get(l.category ?? '') ?? []), l])
  return {
    year: 2025,
    groups: [...byCat.entries()].map(([category, ls]) => ({
      category,
      count: ls.length,
      deductibleEur: ls[0]?.deductibleThisYearEur ?? eur('0.00'),
      lines: ls,
    })),
    persons,
    backfill: { state: PurchaseOverviewBackfillState.READY },
  }
}

// The purchases service of one register: a decision changes the line (the share sets its amount),
// L2 answers already_in_return, the bulk answers two changed and one skipped.
function serve(reg: OverviewInit) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const lists: string[] = []
  const all = () => (reg.groups ?? []).flatMap((g) => g.lines ?? [])
  const { transport } = taxTransport({
    purchases: {
      listTaxPurchases: (req) => {
        lists.push(ListTaxPurchasesRequestDecision[req.decision ?? 0] ?? '')
        return { overview: reg }
      },
      updateTaxPurchaseLine: rec((req) => {
        if (req.id === L2) throw rpcError(AppError.ALREADY_IN_RETURN, 'already_in_return')
        const cur = all().find((l) => l.id === req.id) ?? mac
        const share = req.workShare ?? cur.workShare
        const next = {
          ...cur,
          decision: req.privateUse
            ? LineDecision.PRIVATE
            : (req.decision ?? cur.decision ?? LineDecision.PENDING),
          workShare: share ?? '1',
          workShareDefault: req.workShare === undefined && cur.workShareDefault === true,
          deductibleThisYearEur: eur(share === '1.0000' ? '2499.00' : '1249.50'),
        } as LineInit
        for (const g of reg.groups ?? []) {
          g.lines = (g.lines ?? []).map((l) => (l.id === next.id ? next : l))
        }
        return { line: next }
      }),
      bulkTaxPurchases: rec(() => ({ result: { changed: 2, skipped: ['l9'] } })),
      getTaxPurchaseBackfill: () => ({
        estimate: { year: 2025, lines: 40, linesNeedingLlm: 12, estUsd: 0.04 },
      }),
      startTaxPurchaseBackfill: rec(() => ({ started: {} })),
      listTaxPurchasePrefs: () => ({ prefs: [] }),
    },
  })
  return { calls, lists, transport }
}

const PATH = '/papers/tax/2025/expenses/purchases'
const rows = () => screen.getAllByTestId('tax-purchase-line')

describe('Расходы → Покупки', () => {
  it('lists the register by category with totals, badges and the Pauschbetrag card', async () => {
    const { transport } = serve(register([mac, klarnaCleaning]))
    renderApp({ path: PATH, transport })
    const [first, second] = (await screen.findAllByTestId('tax-purchase-line')) as HTMLElement[]
    const list = screen.getByTestId('tax-purchases-list')
    expect(
      [...list.querySelectorAll('tbody[data-group]')].map((g) => g.getAttribute('data-group')),
    ).toEqual(['wk.arbeitsmittel', '35a.haushaltsnah'])
    expect(within(list).getAllByTestId('tax-group-sum')[0]).toHaveTextContent(/1\s249,50\s€/)
    expect(first).toHaveTextContent('MacBook Air 13')
    expect(first).toHaveAttribute('data-decision', 'pending')
    expect(within(first as HTMLElement).getByTestId('tax-line-method')).toHaveTextContent(
      'AfA 1 Jahr',
    )
    expect(second).toHaveTextContent('Klarna — проверить')
    expect(screen.getByTestId('tax-pausch')).toHaveAttribute('data-state', 'if_accepted')
    expect(screen.getByTestId('tax-pausch-verdict')).toHaveTextContent(
      /Если принять предложенное — выгоднее на 275,00\s€/,
    )
    expect(screen.getByTestId('tax-expenses-purchases')).toHaveAttribute('aria-current', 'page')
  })

  it('links a receipt chip to the inbox, a payment to Money, and greys out a hidden one', async () => {
    const { transport } = serve(register([mac, klarnaCleaning]))
    renderApp({ path: PATH, transport })
    const [first, second] = (await screen.findAllByTestId('tax-purchase-line')) as HTMLElement[]
    expect(within(first as HTMLElement).getByRole('link', { name: 'чек' })).toHaveAttribute(
      'href',
      `/inbox?open=mail_extraction:${EXT}`,
    )
    expect(
      within(first as HTMLElement)
        .getByRole('link', { name: 'платёж' })
        .getAttribute('href'),
    ).toContain(TX)
    const hidden = within(second as HTMLElement).getByTestId('tax-evidence-hidden')
    expect(hidden).toHaveTextContent('из почты Олег')
    expect(within(hidden).queryByRole('link')).not.toBeInTheDocument()
  })

  it('says the purchases are collected when only their classification waits', async () => {
    const reg = register([mac])
    reg.backfill = { state: PurchaseOverviewBackfillState.PENDING, unclassified: 7 }
    const { calls, transport } = serve(reg)
    const { user } = renderApp({ path: PATH, transport })
    const banner = await screen.findByTestId('tax-backfill')
    expect(banner).toHaveTextContent('собраны')
    expect(banner).toHaveTextContent('осталось 7')
    expect(banner).not.toHaveTextContent('ещё не собраны')
    await user.click(within(banner).getByTestId('tax-backfill-check'))
    await user.click(await within(banner).findByTestId('tax-backfill-start'))
    await waitFor(() =>
      expect(calls).toEqual([
        { method: 'startTaxPurchaseBackfill', req: { year: 2025, confirm: true } },
      ]),
    )
  })

  it('offers to collect only when nothing is collected yet', async () => {
    const reg = register([])
    reg.backfill = { state: PurchaseOverviewBackfillState.NONE }
    const { transport } = serve(reg)
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-backfill')).toHaveTextContent('ещё не собраны')
  })

  it('changes the share in the drawer, accepts in the row; a conflict is explained', async () => {
    const { calls, transport } = serve(register([mac, klarnaCleaning]))
    const { user } = renderApp({ path: `${PATH}?open=tax_purchase_line:${L1}`, transport })
    const drawer = await screen.findByTestId('tax-line-drawer')
    await user.click(await within(drawer).findByRole('radio', { name: '100 %' }))
    await waitFor(() =>
      expect(within(rows()[0] as HTMLElement).getByTestId('tax-line-deductible')).toHaveTextContent(
        /2\s499,00\s€/,
      ),
    )
    await user.click(within(drawer).getByTestId('tax-line-drawer-close'))
    await user.click(within(rows()[0] as HTMLElement).getByTestId('tax-line-accept'))
    await waitFor(() => expect(rows()[0]).toHaveAttribute('data-decision', 'accepted'))
    await user.click(within(rows()[1] as HTMLElement).getByTestId('tax-line-reject'))
    expect(await screen.findByTestId('tax-purchases-error')).toHaveTextContent(
      'этот платёж уже есть в декларации',
    )
    expect(calls.map((c) => c.req)).toEqual([
      { id: L1, workShare: '1.0000' },
      { id: L1, decision: 'LINE_DECISION_ACCEPTED' },
      { id: L2, decision: 'LINE_DECISION_REJECTED' },
    ])
  })

  it('sets the work share and opens the merchant form from the row menu; a pending row has no agent tone', async () => {
    const { calls, transport } = serve(
      register([mac, { ...mac, id: L4, description: 'Magic Mouse', classifier: 'rule:R013' }]),
    )
    const { user } = renderApp({ path: PATH, transport })
    const [row] = (await screen.findAllByTestId('tax-purchase-line')) as HTMLElement[]
    if (!row) throw new Error('rows')
    // A suggestion of the register (a rule, the classifier) waits in the neutral tone.
    for (const r of rows()) expect(r).not.toHaveAttribute('data-tone', 'agent')
    await user.click(within(row).getByRole('button', { name: /^Ещё: MacBook/ }))
    await user.click(await screen.findByRole('menuitem', { name: '20 %' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({ id: L1, workShare: '0.2000' })
    await user.click(within(row).getByRole('button', { name: /^Ещё: MacBook/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Принять все от Apple' }))
    expect(await screen.findByTestId('tax-bulk')).toBeVisible()
  })

  it('marks private use and asks for the work-use confirmation before 100 %', async () => {
    const chair: LineInit = {
      ...mac,
      id: L3,
      description: 'Bürostuhl',
      subcategory: 'furniture',
      workShare: '1.0000',
      confirmWorkUse: true,
      gwgStatus: { unitNet: eur('1000.00'), method: Depreciation.LINEAR },
      usefulLifeMonths: 156,
    }
    const { calls, transport } = serve(
      register([chair, { ...mac, id: L5, description: 'Kopfhörer' }]),
    )
    const { user } = renderApp({ path: PATH, transport })
    const [row, other] = (await screen.findAllByTestId('tax-purchase-line')) as HTMLElement[]
    if (!row || !other) throw new Error('rows')
    expect(within(row).getByTestId('tax-line-method')).toHaveTextContent('AfA 13 J.')
    const accept = within(row).getByTestId('tax-line-accept')
    expect(accept).toBeDisabled()
    expect(within(row).getByTestId('tax-line-confirm-work')).toBeVisible()
    await user.click(within(row).getByRole('checkbox', { name: /для работы/ }))
    await user.click(accept)
    await waitFor(() => expect(calls).toHaveLength(1))
    // Private use is in the row's «⋯» menu.
    await user.click(
      within(rows()[1] as HTMLElement).getByRole('button', { name: /^Ещё: Kopfhörer/ }),
    )
    await user.click(await screen.findByRole('menuitem', { name: 'частное использование' }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls.map((c) => c.req)).toEqual([
      { id: L3, decision: 'LINE_DECISION_ACCEPTED', workShare: '1.0000' },
      { id: L5, privateUse: true },
    ])
  })

  it('accepts all lines of a merchant in a form drawer, remembers it and reports the skipped ones', async () => {
    const { calls, transport } = serve(
      register([mac, { ...mac, id: L4, description: 'Magic Mouse' }]),
    )
    const { user } = renderApp({ path: `${PATH}?open=tax_purchase_line:${L1}`, transport })
    const drawer = await screen.findByTestId('tax-line-drawer')
    await user.click(await within(drawer).findByTestId('tax-bulk-open'))
    const form = await screen.findByTestId('tax-bulk')
    await user.type(within(form).getByRole('textbox', { name: /Доля/ }), '100')
    // Remembering is opt-in (auto-accept needs it).
    expect(within(form).queryByRole('checkbox', { name: /автоматически/ })).toBeNull()
    await user.click(within(form).getByRole('checkbox', { name: /запомнить/i }))
    await user.click(within(form).getByRole('checkbox', { name: /автоматически/ }))
    await user.click(within(form).getByRole('button', { name: /^Принять все/ }))
    expect(await within(form).findByTestId('tax-bulk-result')).toHaveTextContent(
      'Изменено: 2 · пропущено (нужна проверка): 1',
    )
    expect(calls).toEqual([
      {
        method: 'bulkTaxPurchases',
        req: {
          year: 2025,
          merchantNorm: 'apple',
          action: 'BULK_TAX_PURCHASES_REQUEST_ACTION_ACCEPT',
          remember: true,
          workShare: '1.0000',
          autoAcceptFuture: true,
        },
      },
    ])
  })

  it('rejects all of a merchant without remembering it', async () => {
    const { calls, transport } = serve(
      register([mac, { ...mac, id: L4, description: 'Magic Mouse' }]),
    )
    const { user } = renderApp({ path: `${PATH}?bulk=apple`, transport })
    const form = await screen.findByTestId('tax-bulk')
    await user.click(within(form).getByRole('checkbox', { name: /запомнить/i }))
    await user.click(within(form).getByRole('button', { name: 'Отклонить все' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      year: 2025,
      merchantNorm: 'apple',
      action: 'BULK_TAX_PURCHASES_REQUEST_ACTION_REJECT',
      remember: false,
    })
  })

  it('offers no Accept on lines the server refuses and says why', async () => {
    const { transport } = serve(
      register([
        { ...mac, id: L3, category: 'none', description: 'Kaffee' },
        { ...mac, id: L4, description: 'Kurs', flags: [LineFlag.NEEDS_FX] },
      ]),
    )
    renderApp({ path: PATH, transport })
    for (const row of await screen.findAllByTestId('tax-purchase-line')) {
      expect(within(row).queryByTestId('tax-line-accept')).toBeNull()
    }
    expect(screen.getByTestId('tax-line-blocked')).toHaveTextContent('сначала сумма в €')
  })

  it('a Krankheitskosten line can be accepted; the spouse’s offers no decision (§9.36)', async () => {
    const { transport } = serve(
      register([
        { ...mac, id: L3, category: 'agb.krankheit', description: 'Ibuprofen' },
        { ...mac, id: L4, category: 'agb.krankheit', description: 'Zahnarzt', isMine: false },
        {
          ...mac,
          id: L5,
          category: 'agb.krankheit',
          description: 'Brille',
          isMine: false,
          decision: LineDecision.ACCEPTED,
        },
      ]),
    )
    renderApp({ path: `${PATH}?decision=all`, transport })
    const [own, ...spouse] = (await screen.findAllByTestId('tax-purchase-line')) as HTMLElement[]
    expect(within(own as HTMLElement).getByTestId('tax-line-accept')).toBeInTheDocument()
    for (const row of spouse) {
      expect(within(row).queryByTestId('tax-line-accept')).toBeNull()
      expect(within(row).queryByTestId('tax-line-reject')).toBeNull()
      expect(within(row).queryByTestId('tax-line-undo')).toBeNull()
    }
  })

  it('putting a ≥ 90 % peripheral into the joint return needs the work-use confirmation', async () => {
    const monitor: LineInit = {
      ...mac,
      id: L3,
      description: 'Monitor',
      subcategory: 'peripheral',
      workShare: '1.0000',
      workShareDefault: true,
      confirmWorkUse: true,
    }
    const { calls, transport } = serve(register([monitor]))
    const { user } = renderApp({ path: `${PATH}?edit=${L3}`, transport })
    const form = await screen.findByTestId('tax-line-form')
    await user.click(within(form).getByRole('checkbox', { name: /общую декларацию/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(within(form).getByText(/Сначала подтвердите/)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
    await user.click(within(form).getByRole('checkbox', { name: /для работы/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      id: L3,
      shareToHousehold: true,
      decision: 'LINE_DECISION_ACCEPTED',
      workShare: '1.0000',
    })
  })

  it('shows the ECB rate of a converted foreign line and lets the owner enter the paid amount', async () => {
    const usd: LineInit = {
      ...mac,
      description: 'Team plan',
      amountEur: eur('46.35'),
      amountOrig: '50.00',
      currency: 'USD',
      fxSource: PurchaseLineFxSource.ECB,
      fxRate: '1.0788',
      fxRateDay: '2025-03-26',
      gwgStatus: undefined,
    }
    const { calls, transport } = serve(register([usd]))
    const { user } = renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-line-orig')).toHaveTextContent(
      /50\.00 USD · курс ЕЦБ 1,0788 \(26\.03\.2025\)/,
    )
    await user.click(screen.getByRole('button', { name: /^Team plan/ }))
    await user.click(await screen.findByTestId('tax-line-edit'))
    const form = await screen.findByTestId('tax-line-form')
    const amount = within(form).getByRole('textbox', { name: /Сумма в евро/ })
    expect(form).toHaveTextContent('50.00 USD')
    await user.type(amount, '47,10')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({ id: L1, amountEur: '47.10' })
  })

  it('names each evidence record in the drawer, not only its role', async () => {
    const { transport } = serve(register([mac]))
    const { user } = renderApp({ path: `${PATH}?open=tax_purchase_line:${L1}`, transport })
    const drawer = await screen.findByTestId('tax-line-drawer')
    await user.click(await within(drawer).findByRole('tab', { name: /Доказательства/ }))
    expect(await within(drawer).findByText(/^чек: .*Apple/)).toBeInTheDocument()
  })

  it('a deep link opens the line drawer even when the filter hides the line', async () => {
    const { lists, transport } = serve(register([{ ...mac, decision: LineDecision.ACCEPTED }]))
    // The pending filter answers no line; the link asks for every decision.
    const { router } = renderApp({ path: `${PATH}?open=tax_purchase_line:${L1}`, transport })
    expect(await screen.findByTestId('tax-line-drawer')).toBeInTheDocument()
    await waitFor(() => expect(lists).toContain('PENDING'))
    void router
  })

  it('shows the three Pauschbetrag states and filters by decision', async () => {
    const { lists, transport } = serve(
      register(
        [mac],
        [
          person({
            itemizingBeats: PurchasePersonItemizingBeats.NONE,
            wkSuggestedEur: eur('0.00'),
          }),
          person({
            userId: SPOUSE,
            itemizingBeats: PurchasePersonItemizingBeats.YES,
            gainEur: eur('120.00'),
          }),
        ],
      ),
    )
    const { user, router } = renderApp({ path: PATH, transport })
    const cards = await screen.findAllByTestId('tax-pausch-verdict')
    expect(cards[0]).toHaveTextContent(/Сейчас выгоднее Pauschbetrag \(не хватает 330,00\s€\)/)
    expect(cards[1]).toHaveTextContent(/Свои расходы выгоднее на 120,00\s€/)
    await user.click(screen.getByRole('radio', { name: /Принято/ }))
    await waitFor(() => expect(lists).toContain('ACCEPTED'))
    expect(lists[0]).toBe('PENDING')
    expect(new URLSearchParams(router.state.location.search).get('decision')).toBe('accepted')
  })

  it('names a share that is no percentage in the line form and the bulk form', async () => {
    const { calls, transport } = serve(
      register([mac, { ...mac, id: L4, description: 'Magic Mouse' }]),
    )
    const { user } = renderApp({ path: `${PATH}?edit=${L1}`, transport })
    const form = await screen.findByTestId('tax-line-form')
    const share = within(form).getByRole('textbox', { name: /Доля работы/ })
    await user.clear(share)
    await user.type(share, '150')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Доля — число от 0 до 100')).toBeInTheDocument()
    await user.click(within(form).getByRole('button', { name: 'Отмена' }))
    await user.click(
      within(rows()[0] as HTMLElement).getByRole('button', { name: /^Ещё: MacBook/ }),
    )
    await user.click(await screen.findByRole('menuitem', { name: 'Принять все от Apple' }))
    const bulk = await screen.findByTestId('tax-bulk')
    await user.type(within(bulk).getByRole('textbox', { name: /Доля/ }), 'abc')
    await user.click(within(bulk).getByRole('button', { name: /^Принять все/ }))
    expect(await within(bulk).findByText('Доля — число от 0 до 100')).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('puts the subcategory back to «as classified» when the category changes', async () => {
    const { transport } = serve(register([mac]))
    const { user } = renderApp({ path: `${PATH}?edit=${L1}`, transport })
    const form = await screen.findByTestId('tax-line-form')
    const sub = () => within(form).getByRole('button', { name: /Подкатегория/ })
    expect(sub()).not.toHaveTextContent('—')
    for (const name of ['Fortbildungskosten', 'Arbeitsmittel']) {
      await user.click(within(form).getByRole('button', { name: /Категория/ }))
      await user.click(await screen.findByRole('option', { name }))
    }
    await waitFor(() => expect(sub()).toHaveTextContent('—'))
  })

  it('saves a custom share and household sharing in the line form', async () => {
    const { calls, transport } = serve(register([mac]))
    const { user } = renderApp({ path: `${PATH}?open=tax_purchase_line:${L1}`, transport })
    const drawer = await screen.findByTestId('tax-line-drawer')
    expect(await within(drawer).findByText(/Почему: IT-техника/)).toBeInTheDocument()
    await user.click(within(drawer).getByTestId('tax-line-edit'))
    const form = await screen.findByTestId('tax-line-form')
    const share = within(form).getByRole('textbox', { name: /Доля работы/ })
    await user.clear(share)
    await user.type(share, '80')
    await user.click(within(form).getByRole('checkbox', { name: /общую декларацию/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      id: L1,
      workShare: '0.8000',
      shareToHousehold: true,
      decision: 'LINE_DECISION_ACCEPTED',
    })
  })

  it('shows the §35a credit of a labour line and one chip for hidden records of one owner', async () => {
    const painter: LineInit = {
      ...klarnaCleaning,
      id: L3,
      merchant: 'Malermeister Schulz',
      merchantNorm: 'malermeister-schulz',
      description: 'Arbeitskosten Malerarbeiten',
      amountEur: eur('600.00'),
      category: '35a.handwerker',
      labourEur: eur('600.00'),
      deductibleThisYearEur: eur('600.00'),
      flags: [],
      evidence: [
        { subjectKind: 'document', role: 'invoice', hidden: true, ownerName: 'Олег' },
        { subjectKind: 'transaction', role: 'payment', hidden: true, ownerName: 'Олег' },
      ],
    }
    const material: LineInit = {
      ...painter,
      id: L4,
      description: 'Material',
      amountEur: eur('400.00'),
      labourEur: eur('0.00'),
      deductibleThisYearEur: eur('0.00'),
    }
    const { transport } = serve(register([painter, material]))
    renderApp({ path: PATH, transport })
    const [labourRow, materialRow] = (await screen.findAllByTestId(
      'tax-purchase-line',
    )) as HTMLElement[]
    expect(within(labourRow as HTMLElement).getByTestId('tax-line-35a-credit')).toHaveTextContent(
      /§35a: 20 % от работ =\s*120,00\s€/,
    )
    expect(
      within(materialRow as HTMLElement).queryByTestId('tax-line-35a-credit'),
    ).not.toBeInTheDocument()
    expect(within(labourRow as HTMLElement).getAllByTestId('tax-evidence-hidden')).toHaveLength(1)
  })

  it('has every purchase key in both languages', () => {
    const keys = Object.keys(messages.ru).filter(
      (k) => k.startsWith('purchases.') || k.startsWith('pausch.') || k.startsWith('bulk.'),
    )
    for (const k of keys) expect(messages.en).toHaveProperty(k)
    expect(messages.en['expenses.purchases']).toBe('Purchases')
  })
})
