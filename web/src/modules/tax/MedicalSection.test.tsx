import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  ItemStatus,
  LineDecision,
  type MedicalOverviewSchema,
  type PurchaseLineSchema,
} from '../../gen/lifeholder/taxextras/v1/taxextras_pb.ts'
import { confirmIn } from '../../test/confirm.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import {
  type Call,
  eur,
  ME,
  overview,
  preloadViews,
  recorder,
  SPOUSE,
  taxTransport,
} from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

const L1 = '00000000-0000-4000-8000-000000000201'
const C1 = '00000000-0000-4000-8000-000000000202'

const line: MessageInitShape<typeof PurchaseLineSchema> = {
  id: L1,
  purchaseId: 'p1',
  merchant: 'Apotheke am Markt',
  merchantNorm: 'apotheke-am-markt',
  description: 'Rezept',
  amountEur: eur('86.40'),
  currency: 'EUR',
  paidOn: '2025-03-02',
  acquiredOn: '2025-03-02',
  category: 'agb.krankheit',
  decision: LineDecision.PENDING,
  workShare: '1',
  deductibleThisYearEur: eur('86.40'),
  taxYear: 2025,
  itemId: 'it1',
  itemStatus: ItemStatus.SUGGESTED,
  visibility: Visibility.PRIVATE,
  isMine: true,
}

const care = {
  id: C1,
  year: 2025,
  caredName: 'Мама',
  pflegegrad: 3,
  carers: 1,
  amount: eur('1100.00'),
}

type MedicalInit = MessageInitShape<typeof MedicalOverviewSchema>

function medical(
  over: Pick<MedicalInit, 'costs' | 'deductible' | 'gap' | 'saving' | 'care'> = {},
): MedicalInit {
  return {
    year: 2025,
    joint: true,
    gde: eur('97540.00'),
    costs: eur('1000.00'),
    zumutbar: eur('5187.70'),
    deductible: eur('0.00'),
    pflege: eur('0.00'),
    gap: eur('4187.70'),
    pending: eur('86.40'),
    saving: eur('0.00'),
    rates: ['0.04', '0.05', '0.06'],
    persons: [
      { userId: ME, name: 'Вера', private: eur('1000.00') },
      { userId: SPOUSE, name: 'Олег', private: eur('0.00') },
    ],
    lines: [line],
    ...over,
  }
}

function serve(m: MessageInitShape<typeof MedicalOverviewSchema>) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const { transport } = taxTransport({
    medical: {
      getTaxMedical: () => ({ overview: m }),
      shareTaxMedical: rec(() => ({ overview: m })),
      createTaxCare: rec(() => ({ entry: care })),
      updateTaxCare: rec(() => ({ entry: care })),
      deleteTaxCare: rec(() => ({})),
    },
    purchases: { updateTaxPurchaseLine: rec(() => ({ line: {} })) },
  })
  return { calls, transport }
}

const PATH = '/papers/tax/2025/expenses/medical'

describe('Расходы → Медицина', () => {
  it('shows the gap to the stepwise threshold and keeps it private', async () => {
    const { transport } = serve(medical())
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-med-verdict')).toHaveTextContent(
      /До порога не хватает 4\s187,70\s€/,
    )
    expect(screen.getByTestId('tax-med-threshold')).toHaveAttribute('data-state', 'below')
    expect(screen.getByTestId('tax-med-threshold')).toHaveTextContent('4/5/6 % ступенчато')
    expect(screen.getByTestId('tax-med-private')).toHaveTextContent('Видно только вам')
    expect(screen.getByTestId('tax-expenses-medical')).toHaveAttribute('aria-current', 'page')
  })

  it('accepts a line in its row and moves the total into the joint return', async () => {
    const { calls, transport } = serve(medical())
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('tax-med-accept'))
    await waitFor(() => expect(calls).toHaveLength(1))
    await user.click(screen.getByTestId(`tax-med-share-${ME}`))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls).toEqual([
      { method: 'updateTaxPurchaseLine', req: { id: L1, decision: 'LINE_DECISION_ACCEPTED' } },
      { method: 'shareTaxMedical', req: { year: 2025, personUserId: ME, share: true } },
    ])
  })

  it('opens a bill in a drawer from its link', async () => {
    const { transport } = serve(medical())
    renderApp({ path: `${PATH}?open=tax_purchase_line:${L1}`, transport })
    const drawer = await screen.findByTestId('tax-med-drawer')
    expect(drawer).toHaveTextContent('Apotheke am Markt')
    expect(drawer).toHaveTextContent('Rezept')
  })

  it('shows the deduction above the threshold', async () => {
    const { transport } = serve(
      medical({
        costs: eur('7500.00'),
        deductible: eur('2312.30'),
        gap: eur('0.00'),
        saving: eur('728.00'),
      }),
    )
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-med-verdict')).toHaveTextContent(
      /К вычету 2\s312,30\s€, экономия налога около 728,00\s€/,
    )
  })

  it('deletes a care entry only after the dialog', async () => {
    const { calls, transport } = serve(medical({ care: [care] }))
    const { user } = renderApp({ path: PATH, transport })
    const entry = await screen.findByTestId('tax-med-care-entry')
    await user.click(within(entry).getByRole('button', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить Pflege-Pauschbetrag для «Мама»?', 'Удалить')
    await waitFor(() => expect(calls).toEqual([{ method: 'deleteTaxCare', req: { id: C1 } }]))
  })

  it('adds care in a form drawer only with both confirmations', async () => {
    const { calls, transport } = serve(medical({ care: [care] }))
    const { user } = renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-med-care-entry')).toHaveTextContent(
      /Мама, PG 3: 1\s100,00\s€ в год/,
    )
    await user.click(screen.getByTestId('tax-med-care-new'))
    const form = await screen.findByTestId('tax-med-care-form')
    await user.type(within(form).getByRole('textbox', { name: /За кем/ }), 'Папа')
    await user.click(within(form).getByRole('button', { name: 'Подтвердить уход' }))
    expect(await within(form).findByText(/подтвердите оба условия/)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
    await user.click(within(form).getByRole('checkbox', { name: /дома/ }))
    await user.click(within(form).getByRole('checkbox', { name: /оплату/ }))
    await user.click(within(form).getByRole('button', { name: 'Подтвердить уход' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'createTaxCare',
      req: { year: 2025, caredName: 'Папа', pflegegrad: 2, carers: 1, atHome: true, unpaid: true },
    })
  })

  it('shows no sharing for a single person', async () => {
    const single = overview()
    single.persons = (single.persons ?? []).slice(0, 1)
    const { transport } = taxTransport({
      overview: single,
      medical: { getTaxMedical: () => ({ overview: medical() }) },
    })
    renderApp({ path: PATH, transport })
    await screen.findByTestId('tax-med-verdict')
    expect(screen.queryByTestId('tax-med-persons')).toBeNull()
  })
})
