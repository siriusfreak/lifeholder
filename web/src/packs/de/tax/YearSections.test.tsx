import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  Assessment,
  TaxSimulationReasons,
  type TaxSimulationSchema,
} from '../../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  Assessment as NoticeAssessment,
  TaxNoticeKind,
  TaxNoticePaymentKind,
  TaxNoticePaymentStatus,
  type TaxNoticeSchema,
} from '../../../gen/lifeholder/taxbescheid/v1/taxbescheid_pb.ts'
import {
  eur,
  ME,
  preloadViews,
  SPOUSE,
  taxTransport,
} from '../../../modules/tax/fixtures.test-utils.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'

// The German pack's sections of «Год» (pack.ts): the Steuerbescheid check and the simulator, in
// the tax page of a year whose catalogue is the German one.

setupMswServer()
preloadViews()

const notice: MessageInitShape<typeof TaxNoticeSchema> = {
  id: '00000000-0000-4000-8000-0000000000a1',
  documentId: 'd1',
  kind: TaxNoticeKind.ASSESSMENT,
  taxYear: 2025,
  title: 'Bescheid 2025',
  issuedOn: '2026-11-02',
  bekanntgabe: '2026-11-06',
  appealUntil: '2026-12-07',
  appealOpen: true,
  joint: true,
  refund: eur('1260.00'),
  provisional: true,
  provisions: 'der Verfassungsmäßigkeit des Solidaritätszuschlags.',
  deviation: true,
  deviationText: 'Die Aufwendungen für das Arbeitszimmer wurden nicht anerkannt.',
  finanzamt: 'Finanzamt Musterstadt',
  figures: [{ key: 'brutto', label: 'Bruttoarbeitslohn', values: ['62000.00', '41500.00'] }],
  prepayments: [{ due: '2026-12-10', amount: eur('250.00') }],
  payments: [
    {
      kind: TaxNoticePaymentKind.SETTLEMENT,
      due: '2026-11-02',
      expected: eur('1260.00'),
      status: TaxNoticePaymentStatus.MATCHED,
      transactionId: 't1',
      paid: eur('1260.00'),
      paidOn: '2026-11-10',
      visibility: Visibility.PRIVATE,
    },
    {
      kind: TaxNoticePaymentKind.PREPAYMENT,
      due: '2026-12-10',
      expected: eur('-250.00'),
      status: TaxNoticePaymentStatus.PENDING,
      visibility: Visibility.PRIVATE,
    },
  ],
  comparison: {
    assessment: NoticeAssessment.JOINT,
    hasTax: true,
    oursTax: eur('14020.00'),
    theirsTax: eur('14320.00'),
    taxDiff: eur('300.00'),
    rows: [
      {
        key: 'werbungskosten',
        label: 'Werbungskosten (Einkünfte aus nichtselbständiger Arbeit)',
        personUserId: SPOUSE,
        ours: eur('2140.00'),
        theirs: eur('1230.00'),
        diff: eur('-910.00'),
        unfavourable: true,
        effect: eur('309.00'),
      },
    ],
  },
  visibility: Visibility.PRIVATE,
  isMine: true,
}

describe('Год и Bescheid → Bescheid', () => {
  it('shows the comparison, the deadline, the payments and the Einspruch draft', async () => {
    let refreshed = 0
    const { transport } = taxTransport({
      notices: {
        listTaxNotices: (req) => ({ list: { year: req.year, notices: [notice] } }),
        refreshTaxNotices: () => {
          refreshed++
          return { refresh: { queued: true } }
        },
        getTaxEinspruchDraft: () => ({
          draft: { text: 'Einspruch gegen den Bescheid für 2025 …', deadline: '2026-12-07' },
        }),
      },
    })
    const { user } = renderApp({ path: '/papers/tax/2025/year/bescheid', transport })
    const card = await screen.findByTestId('tax-notice')
    expect(within(card).getByTestId('tax-notice-appeal')).toHaveTextContent('07.12.2026')
    expect(within(card).getByTestId('tax-notice-refund')).toHaveTextContent(
      /Erstattung\s*1\s260,00\s€/,
    )
    const row = within(card).getByTestId('tax-notice-row')
    expect(row).toHaveTextContent('Boris')
    expect(row).toHaveTextContent('не в нашу пользу')
    expect(row).toHaveTextContent(/309,00\s€/)
    expect(within(card).getByTestId('tax-notice-total')).toHaveTextContent(/300,00\s€/)
    expect(within(card).getByTestId('tax-notice-deviation')).toHaveTextContent('Arbeitszimmer')
    const pays = within(card).getAllByTestId('tax-notice-payment')
    expect(pays[0]).toHaveTextContent('найдено')
    expect(pays[1]).toHaveTextContent('ожидается')
    await user.click(within(card).getByTestId('tax-einspruch-toggle'))
    expect(await screen.findByTestId('tax-einspruch')).toHaveTextContent(
      'Einspruch gegen den Bescheid',
    )
    const bescheid = screen.getByTestId('tax-bescheid')
    expect(bescheid).not.toHaveTextContent('tax_notice')
    expect(within(bescheid).getByRole('link', { name: '«Декларация → Проверки»' })).toHaveAttribute(
      'href',
      '/papers/tax/2025/declaration/checks',
    )
    await user.click(screen.getByTestId('tax-bescheid-refresh'))
    await screen.findByRole('status')
    expect(refreshed).toBe(1)
  })

  it('says where a Bescheid comes from when there is none', async () => {
    const { transport } = taxTransport()
    renderApp({ path: '/papers/tax/2025/year/bescheid', transport })
    const empty = await screen.findByTestId('tax-bescheid-empty')
    expect(within(empty).getByRole('link')).toHaveAttribute('href', '/papers/documents')
  })
})

const simulation: MessageInitShape<typeof TaxSimulationSchema> = {
  year: 2025,
  best: Assessment.JOINT,
  jointTotal: eur('14020.00'),
  separateTotal: eur('14610.00'),
  capitalTaxable: eur('0.00'),
  abgeltungTotal: eur('14020.00'),
  tariffTotal: eur('14020.00'),
  current: 'III/V',
  obliged: true,
  reasons: [TaxSimulationReasons.CLASSES_V],
  persons: [
    { userId: ME, name: 'Anna', gross: eur('62000.00') },
    { userId: SPOUSE, name: 'Boris', gross: eur('41500.00') },
  ],
  classes: [
    {
      class: 'IV/IV',
      label: 'IV/IV',
      withheld: eur('14100.00'),
      final: eur('14020.00'),
      settlement: eur('80.00'),
      monthlyNet: eur('7450.00'),
    },
    {
      class: 'III/V',
      label: 'III/V',
      withheld: eur('13500.00'),
      final: eur('14020.00'),
      settlement: eur('-520.00'),
      monthlyNet: eur('7500.00'),
      mandatory: true,
      persons: [{ userId: ME, class: 'III', zve: eur('50000.00'), lohnsteuer: eur('6000.00') }],
    },
  ],
}

describe('Год и Bescheid → симулятор', () => {
  function serveSim() {
    const asked: unknown[] = []
    const { transport } = taxTransport({
      tax: {
        simulateTaxYear: (req) => {
          asked.push(req.gross.map((g) => ({ userId: g.userId, gross: g.gross })))
          return { simulation }
        },
      },
    })
    return { asked, transport }
  }

  it('runs the simulator and recomputes with another gross wage', async () => {
    const { asked, transport } = serveSim()
    const { user } = renderApp({ path: '/papers/tax/2025/year/simulator', transport })
    const rows = await screen.findAllByTestId('tax-sim-class')
    expect(rows[1]).toHaveTextContent('сейчас')
    expect(rows[1]).toHaveTextContent(/доплата 520,00\s€/)
    expect(rows[0]).toHaveTextContent(/возврат 80,00\s€/)
    expect(screen.getByTestId('tax-sim-obliged')).toHaveTextContent('Steuerklasse V')
    expect(screen.getByTestId('tax-sim-assessment')).toHaveTextContent('выгоднее')
    expect(screen.getByTestId('tax-sim-guenstiger')).toHaveTextContent('Sparer-Pauschbetrag')
    const spouse = within(screen.getAllByTestId('tax-sim-gross')[1] as HTMLElement).getByRole(
      'textbox',
    )
    await user.clear(spouse)
    await user.type(spouse, '50000')
    await user.click(screen.getByTestId('tax-sim-apply'))
    await waitFor(() => expect(asked.at(-1)).toEqual([{ userId: SPOUSE, gross: '50000' }]))
  })

  it('reads the gross wage with the kit amount parser', async () => {
    // «1,234» is not an amount (three fraction digits): nothing is sent for it; «41.500,50» is.
    const { asked, transport } = serveSim()
    const { user } = renderApp({ path: '/papers/tax/2025/year/simulator', transport })
    await screen.findAllByTestId('tax-sim-class')
    const spouse = within(screen.getAllByTestId('tax-sim-gross')[1] as HTMLElement).getByRole(
      'textbox',
    )
    await user.clear(spouse)
    await user.type(spouse, '1,234')
    await user.click(screen.getByTestId('tax-sim-apply'))
    await user.clear(spouse)
    await user.type(spouse, '41.500,50')
    await user.click(screen.getByTestId('tax-sim-apply'))
    await waitFor(() => expect(asked.at(-1)).toEqual([{ userId: SPOUSE, gross: '41500.50' }]))
    expect(JSON.stringify(asked)).not.toContain('1234')
  })
})
