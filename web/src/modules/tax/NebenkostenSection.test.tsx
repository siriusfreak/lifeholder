import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  NebenkostenClass,
  NebenkostenLineSource,
  NebenkostenStatementAllocation,
  NebenkostenStatementLateness,
  type NebenkostenStatementSchema,
} from '../../gen/lifeholder/taxextras/v1/taxextras_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { rpcError } from '../../test/transport.ts'
import { type Call, eur, preloadViews, recorder, taxTransport } from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

type StatementInit = MessageInitShape<typeof NebenkostenStatementSchema>

const S1 = '00000000-0000-4000-8000-000000000301'
const D1 = '00000000-0000-4000-8000-000000000302'

const statement: StatementInit = {
  id: S1,
  documentId: D1,
  title: 'Betriebskostenabrechnung 2025',
  landlord: 'HV Muster',
  visibility: Visibility.PRIVATE,
  isMine: true,
  periodLabel: '01.01.2025–31.12.2025',
  periodFrom: '2025-01-01',
  periodTo: '2025-12-31',
  issuedOn: '2026-03-15',
  receivedOn: '2026-03-18',
  balanceEur: eur('150.48'),
  advancesEur: eur('1320.00'),
  needsCertificate: true,
  allocation: NebenkostenStatementAllocation.ABRECHNUNG,
  abrechnungDue: '2026-12-31',
  objectionDue: '2027-03-15',
  lateness: NebenkostenStatementLateness.ON_TIME,
  lines: [
    {
      desc: 'Hausmeister',
      kind: 'hausmeister',
      class: NebenkostenClass.HAUSHALTSNAH,
      amountEur: eur('362.50'),
      recurring: true,
      source: NebenkostenLineSource.STATEMENT,
    },
  ],
  years: [
    {
      year: 2026,
      haushaltsnahEur: eur('0.00'),
      handwerkerEur: eur('0.00'),
      unknownEur: eur('362.50'),
      creditEur: eur('0.00'),
    },
  ],
}

function serve(statements: StatementInit[], fail = false) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const { transport } = taxTransport({
    nebenkosten: {
      listTaxNebenkosten: () => ({ list: { statements } }),
      refreshTaxNebenkosten: rec(() => ({ list: { statements } })),
      updateTaxNebenkosten: rec(() => {
        if (fail) throw rpcError(AppError.NK_ITEMS_CONFIRMED, 'nk_items_confirmed')
        return { statement }
      }),
      getTaxNebenkostenLetter: () => ({
        letter: {
          subject: 'Bitte um Bescheinigung nach § 35a EStG',
          body: 'Sehr geehrte Damen und Herren,\nHausmeister (362,50 €)',
          explanation: 'Письмо арендодателю',
        },
      }),
    },
  })
  return { calls, transport }
}

const PATH = '/papers/tax/2026/expenses/nebenkosten'

describe('Расходы → Nebenkosten', () => {
  it('opens from /nebenkosten on the default year', async () => {
    const { transport } = serve([statement])
    const { router } = renderApp({ path: '/nebenkosten', transport })
    expect(await screen.findByTestId('tax-nk-statement')).toBeInTheDocument()
    expect(router.state.location.pathname).toMatch(/^\/papers\/tax\/\d{4}\/expenses\/nebenkosten$/)
    expect(router.state.location.search).toBe('')
    expect(screen.getByTestId('tax-expenses-nebenkosten')).toHaveAttribute('aria-current', 'page')
  })

  it('shows the statement, its deadlines, the missing labour share and the letter', async () => {
    const { calls, transport } = serve([statement])
    const { user } = renderApp({ path: PATH, transport })
    const row = await screen.findByTestId('tax-nk-statement')
    expect(within(row).getByTestId('tax-nk-cert')).toHaveTextContent(/нет доли работ/)
    await user.click(within(row).getByRole('button', { name: /Betriebskostenabrechnung 2025/ }))
    const drawer = await screen.findByTestId('tax-nk-drawer')
    expect(within(drawer).getByTestId('tax-nk-objection')).toHaveTextContent('15.03.2027')
    await user.click(within(drawer).getByRole('tab', { name: /Строки/ }))
    expect(within(drawer).getByTestId('tax-nk-lines')).toHaveTextContent(/не указана/)
    await user.click(within(drawer).getByRole('tab', { name: /Письмо/ }))
    expect(await within(drawer).findByTestId('tax-nk-letter')).toHaveTextContent(
      /Sehr geehrte Damen und Herren/,
    )
    await user.click(within(drawer).getByTestId('tax-nk-edit'))
    const form = await screen.findByTestId('tax-nk-form')
    await user.click(within(form).getByRole('button', { name: /Распределение/ }))
    await user.click(await screen.findByRole('option', { name: /по Vorauszahlungen/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxNebenkosten',
      req: { id: S1, allocation: 'UPDATE_TAX_NEBENKOSTEN_REQUEST_ALLOCATION_VORAUSZAHLUNG' },
    })
  })

  it('lets only the owner change a shared statement', async () => {
    const { transport } = serve([
      {
        ...statement,
        isMine: false,
        visibility: Visibility.HOUSEHOLD,
        lateness: NebenkostenStatementLateness.LATE,
      },
    ])
    renderApp({ path: `${PATH}?open=tax_nebenkosten:${S1}`, transport })
    const drawer = await screen.findByTestId('tax-nk-drawer')
    expect(await within(drawer).findByText('Менять может только владелец документа.')).toBeTruthy()
    expect(within(drawer).queryByTestId('tax-nk-edit')).toBeNull()
    expect(within(screen.getByTestId('tax-nk-statement')).getByTestId('tax-nk-late')).toBeTruthy()
  })

  it('names where the labour share comes from', async () => {
    const base = statement.lines?.[0] ?? {}
    const { transport } = serve([
      { ...statement, id: `${S1.slice(0, -1)}a`, hasCertificate: true, needsCertificate: false },
      {
        ...statement,
        id: `${S1.slice(0, -1)}b`,
        needsCertificate: false,
        lines: [{ ...base, source: NebenkostenLineSource.EINVOICE }],
      },
      { ...statement, id: `${S1.slice(0, -1)}c`, needsCertificate: false, lines: [] },
    ])
    renderApp({ path: PATH, transport })
    await waitFor(() => expect(screen.getAllByTestId('tax-nk-statement')).toHaveLength(3))
    const [a, b, c] = screen.getAllByTestId('tax-nk-statement') as [
      HTMLElement,
      HTMLElement,
      HTMLElement,
    ]
    expect(within(a).getByTestId('tax-nk-cert')).toHaveTextContent(/Bescheinigung §35a есть/)
    expect(within(b).getByTestId('tax-nk-cert')).toHaveTextContent(/e-Rechnung/)
    expect(within(c).queryByTestId('tax-nk-cert')).toBeNull()
  })

  it('explains why the years cannot change once items are confirmed', async () => {
    const { transport } = serve([statement], true)
    const { user } = renderApp({ path: `${PATH}?edit=${S1}`, transport })
    const form = await screen.findByTestId('tax-nk-form')
    await user.click(within(form).getByRole('button', { name: /Распределение/ }))
    await user.click(await screen.findByRole('option', { name: /по Vorauszahlungen/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText(/уже подтверждены/)).toBeTruthy()
  })

  it('says how to get a statement in when there is none', async () => {
    const { transport } = serve([])
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-nk-empty')).toBeTruthy()
  })
})
