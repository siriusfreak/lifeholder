import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/receivables.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Долги нам», written before the page moves to the record tracker
// (stage 4): what is still expected and its total, a proposal confirmed, a debt closed by the
// booking that paid it, and a new debt entered by hand. The backend is the REST API's MSW handlers,
// so the scenario holds for the old page and the rewritten one alike.

setupMswServer()

type Receivable = components['schemas']['Receivable']

function rec(over: Partial<Receivable>): Receivable {
  return {
    id: 'r1',
    kind: 'loan_to_person',
    status: 'open',
    title: 'Борис',
    counterparty: 'Boris Muster',
    counterparty_iban: '',
    reference: '',
    amount: '300.00',
    currency: 'EUR',
    received: '0.00',
    outstanding: '300.00',
    event_estimated: false,
    dates_manual: false,
    settle_manual: false,
    source: 'manual',
    note: '',
    is_shared: false,
    is_mine: true,
    overdue: false,
    links: [],
    ...over,
  }
}

const items: Receivable[] = [
  rec({
    id: 'k1',
    kind: 'deposit',
    status: 'proposed',
    title: 'Muster Hausverwaltung GmbH',
    counterparty: 'Muster Hausverwaltung GmbH',
    amount: '2700.00',
    outstanding: '2700.00',
    expected_by: '2026-09-30',
    source: 'bookings',
  }),
  rec({ id: 'r1', overdue: true, expected_by: '2026-11-01' }),
]

describe('Долги нам: main scenario', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows what is owed, confirms a proposal, settles a debt and adds one', async () => {
    const statuses: unknown[] = []
    const settled: unknown[] = []
    const created: Record<string, unknown>[] = []
    server.use(
      http.get('*/api/receivables', () =>
        HttpResponse.json({
          items,
          summary: {
            outstanding: '300.00',
            expected: 1,
            unknown_amount: 0,
            overdue: 1,
            proposed: 1,
            claim_soon: 0,
          },
        }),
      ),
      http.get('*/api/receivables/origin-candidates', () => HttpResponse.json([])),
      http.post('*/api/receivables/:id/status', async ({ request, params }) => {
        statuses.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(rec({ id: String(params.id) }))
      }),
      http.get('*/api/receivables/:id/candidates', () =>
        HttpResponse.json([
          {
            booking: {
              id: 'tx9',
              date: '2026-11-20',
              amount: '300.00',
              currency: 'EUR',
              name: 'BORIS MUSTER',
              account_name: 'Girokonto',
              is_shared: false,
            },
            evidence: 3,
            fits: true,
          },
        ]),
      ),
      http.put('*/api/receivables/:id/settle', async ({ request, params }) => {
        settled.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(rec({ status: 'paid' }))
      }),
      http.post('*/api/receivables', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json(rec({ id: 'n1', title: 'Muster Reisen' }), { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/receivables' })
    const rows = await screen.findAllByTestId('rcv-row', {}, { timeout: 5000 })
    const proposal = rows.find((r) => r.textContent?.includes('Muster Hausverwaltung'))
    const debt = rows.find((r) => r.textContent?.includes('Boris Muster'))
    if (!proposal || !debt) throw new Error('rows missing')
    expect(proposal).toHaveTextContent('Kaution')
    expect(debt).toHaveTextContent('просрочено')
    expect(screen.getAllByText(/300,00/).length).toBeGreaterThan(0)

    await user.click(within(proposal).getByRole('button', { name: 'Подтвердить' }))
    await waitFor(() => expect(statuses).toContainEqual({ id: 'k1', action: 'confirm' }))

    await user.click(within(debt).getByRole('button', { name: 'Выбрать поступление' }))
    const cand = await screen.findByTestId('rcv-candidate')
    expect(cand).toHaveTextContent('BORIS MUSTER')
    await user.click(within(cand).getByRole('button', { name: 'Закрыть этим' }))
    await waitFor(() => expect(settled).toContainEqual({ id: 'r1', transaction_ids: ['tx9'] }))

    await user.click(screen.getByRole('button', { name: 'Добавить' }))
    await user.type(await screen.findByLabelText(/^Название/), 'Muster Reisen')
    await user.type(screen.getByLabelText(/^Сумма, €/), '120,50')
    await user.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({
        kind: 'loan_to_person',
        title: 'Muster Reisen',
        amount: '120.50',
      }),
    )
  })
})
