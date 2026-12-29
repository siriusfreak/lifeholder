import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/receivables.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import receivablesModule from './index.ts'

setupMswServer()

type Receivable = components['schemas']['Receivable']
type ReceivableList = components['schemas']['ReceivableList']

function rec(over: Partial<Receivable>): Receivable {
  return {
    id: 'r1',
    kind: 'loan_to_person',
    status: 'open',
    title: 'Anna',
    counterparty: 'Anna Schäfer',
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

function list(): ReceivableList {
  return {
    items: [
      rec({
        id: 'k1',
        kind: 'deposit',
        status: 'proposed',
        title: 'Hausverwaltung Schmidt',
        counterparty: 'Hausverwaltung Schmidt',
        amount: '2700.00',
        outstanding: '2700.00',
        origin_on: '2024-01-10',
        event_on: '2026-03-31',
        expected_by: '2026-09-30',
        claim_deadline: '2029-12-31',
        source: 'bookings',
        is_shared: true,
      }),
      rec({ id: 'r1', overdue: true, expected_by: '2026-11-01', claim_deadline: '2029-12-31' }),
      rec({
        id: 't1',
        kind: 'rail_comp',
        title: 'ICE 1234 Berlin → München',
        counterparty: 'DB Fernverkehr',
        amount: null,
        outstanding: null,
        origin_on: '2026-11-19',
        claim_deadline: '2027-02-19',
        source: 'calendar',
      }),
      rec({ id: 'p1', title: 'Spouse loan', is_mine: false, is_shared: true }),
    ],
    summary: {
      outstanding: '600.00',
      expected: 3,
      unknown_amount: 1,
      overdue: 1,
      proposed: 1,
      claim_soon: 0,
    },
  }
}

describe('ReceivablesPage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('lists proposals and receivables and acts on them', async () => {
    const statuses: unknown[] = []
    const settled: unknown[] = []
    let asked = ''
    server.use(
      http.get('*/api/receivables', ({ request }) => {
        asked = new URL(request.url).search
        return HttpResponse.json(list())
      }),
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
              name: 'ANNA SCHAEFER',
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
    )
    const { user } = renderApp({ modules: [receivablesModule], path: '/receivables' })
    const kpis = await screen.findByTestId('rcv-kpis')
    expect(asked).toContain('status=active')
    expect(within(kpis).getByTestId('rcv-outstanding')).toHaveTextContent('600,00')
    expect(kpis).toHaveTextContent('без суммы: 1')
    expect(within(kpis).getByTestId('rcv-overdue')).toHaveTextContent('1')

    const rows = screen.getAllByTestId('rcv-row')
    const row = (id: string) => rows.find((r) => r.dataset.id === id) as HTMLElement
    // Proposals first, with their decision; the hint and dates are in the drawer.
    expect(rows[0]).toBe(row('k1'))
    expect(row('k1')).toHaveTextContent('Kaution')
    expect(row('k1')).toHaveTextContent('Ждём до 30.09.2026')
    expect(row('k1')).toHaveTextContent('общее')
    expect(screen.getByTestId('rcv-actions')).toHaveTextContent('Kaution: Hausverwaltung Schmidt')
    await user.click(within(row('k1')).getByTestId('rcv-confirm'))
    await waitFor(() => expect(statuses).toContainEqual({ id: 'k1', action: 'confirm' }))

    expect(row('r1')).toHaveTextContent('просрочено')
    expect(row('t1')).toHaveTextContent('Заявить до 19.02.2027')
    expect(row('t1')).toHaveTextContent('сумма неизвестна')
    // The partner's shared entry is shown without actions.
    expect(row('p1')).toHaveTextContent('партнёра')
    expect(within(row('p1')).queryByTestId('rcv-pick')).toBeNull()

    // The drawer: the claim, then the booking that settles it.
    await user.click(within(row('t1')).getByRole('button', { name: /^ICE 1234/ }))
    const drawer = await screen.findByTestId('rcv-drawer')
    await user.click(within(drawer).getByRole('tab', { name: 'Основное' }))
    expect(drawer).toHaveTextContent('Fahrgastrechte')
    await user.click(within(drawer).getByTestId('rcv-claim'))
    await waitFor(() => expect(statuses).toContainEqual({ id: 't1', action: 'claim' }))

    await user.click(within(row('r1')).getByTestId('rcv-pick'))
    const cand = await screen.findByTestId('rcv-candidate')
    expect(cand).toHaveTextContent('ANNA SCHAEFER')
    expect(cand).toHaveTextContent('тот же IBAN')
    await user.click(within(cand).getByTestId('rcv-settle'))
    await waitFor(() => expect(settled).toContainEqual({ id: 'r1', transaction_ids: ['tx9'] }))
  })

  it('deletes a receivable only after the dialog', async () => {
    const deleted: string[] = []
    server.use(
      http.get('*/api/receivables', () => HttpResponse.json({ ...list(), items: [rec({})] })),
      http.delete('*/api/receivables/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ modules: [receivablesModule], path: '/receivables?item=r1' })
    const button = await screen.findByRole('button', { name: 'Удалить' })
    await user.click(button)
    await cancelIn(user, 'Удалить «Anna»?')
    expect(deleted).toEqual([])
    await user.click(button)
    await confirmIn(user, 'Удалить «Anna»?', 'Удалить', 'Связанные платежи и документы останутся.')
    await waitFor(() => expect(deleted).toEqual(['r1']))
  })

  it('hides the open totals on the closed tab and explains an empty one', async () => {
    const summary = {
      outstanding: '300.00',
      expected: 1,
      unknown_amount: 0,
      overdue: 0,
      proposed: 0,
      claim_soon: 0,
    }
    server.use(
      http.get('*/api/receivables', ({ request }) => {
        const closed = new URL(request.url).searchParams.get('status') === 'closed'
        return HttpResponse.json({ items: closed ? [] : [rec({})], summary })
      }),
    )
    const { user } = renderApp({ modules: [receivablesModule], path: '/receivables' })
    expect(await screen.findByTestId('rcv-kpis')).toBeInTheDocument()
    await user.click(screen.getByRole('radio', { name: 'Закрытые' }))
    expect(await screen.findByTestId('rcv-empty')).toHaveTextContent('Закрытых записей пока нет')
    expect(screen.queryByTestId('rcv-kpis')).toBeNull()
  })

  it('creates a loan from an outgoing booking in English', async () => {
    let created: unknown
    meInEnglish()
    server.use(
      http.get('*/api/receivables', () =>
        HttpResponse.json({
          items: [],
          summary: {
            outstanding: '0.00',
            expected: 0,
            unknown_amount: 0,
            overdue: 0,
            proposed: 0,
            claim_soon: 0,
          },
        }),
      ),
      http.get('*/api/receivables/origin-candidates', () =>
        HttpResponse.json([
          {
            id: 'c1111111-1111-4111-8111-111111111111',
            date: '2026-11-01',
            amount: '-300.00',
            currency: 'EUR',
            name: 'Anna Schäfer',
            account_name: 'Girokonto',
            is_shared: false,
          },
        ]),
      ),
      http.post('*/api/receivables', async ({ request }) => {
        created = await request.json()
        return HttpResponse.json(rec({}), { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [receivablesModule], path: '/receivables', locale: 'en' })
    expect(await screen.findByTestId('rcv-empty')).toHaveTextContent(
      'Nothing is expected right now.',
    )
    await user.click(screen.getByTestId('rcv-add'))
    const form = await screen.findByRole('dialog', { name: 'New entry' })
    await user.type(within(form).getByLabelText(/^Who owes it/), 'Anna')
    await user.type(within(form).getByLabelText(/^Amount, €/), '300,00')
    await user.click(within(form).getByRole('button', { name: /Outgoing booking/ }))
    await user.click(await screen.findByRole('option', { name: /Anna Schäfer/ }))
    expect(form).toHaveTextContent('instalments add up')
    await user.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(created).toMatchObject({
        kind: 'loan_to_person',
        title: '',
        counterparty: 'Anna',
        counterparty_iban: '',
        reference: '',
        note: '',
        amount: '300.00',
        origin_tx_id: 'c1111111-1111-4111-8111-111111111111',
      }),
    )
  })

  it('does not send a German-typed «1.200» as 1,20 €', async () => {
    let posted = 0
    server.use(
      http.get('*/api/receivables', () =>
        HttpResponse.json({
          items: [],
          summary: {
            outstanding: '0.00',
            expected: 0,
            unknown_amount: 0,
            overdue: 0,
            proposed: 0,
            claim_soon: 0,
          },
        }),
      ),
      http.post('*/api/receivables', () => {
        posted++
        return HttpResponse.json(rec({}), { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [receivablesModule], path: '/receivables' })
    await screen.findByTestId('rcv-empty')
    await user.click(screen.getByTestId('rcv-add'))
    const form = await screen.findByRole('dialog', { name: 'Новая запись' })
    await user.type(within(form).getByLabelText(/^Кто должен/), 'Boris')
    await user.type(within(form).getByLabelText(/^Сумма, €/), '1.200')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Проверьте значение')).toBeInTheDocument()
    expect(posted).toBe(0)
  })

  it('keeps the stored claim deadline when only the note is edited', async () => {
    let updated: unknown
    server.use(
      http.get('*/api/receivables', () =>
        HttpResponse.json({
          items: [rec({ id: 'b1', kind: 'bonus', title: 'Bonus', claim_deadline: '2027-01-31' })],
          summary: {
            outstanding: '300.00',
            expected: 1,
            unknown_amount: 0,
            overdue: 0,
            proposed: 0,
            claim_soon: 0,
          },
        }),
      ),
      http.get('*/api/receivables/origin-candidates', () => HttpResponse.json([])),
      http.put('*/api/receivables/:id', async ({ request }) => {
        updated = await request.json()
        return HttpResponse.json(rec({}))
      }),
    )
    const { user } = renderApp({ modules: [receivablesModule], path: '/receivables' })
    const row = await screen.findByTestId('rcv-row')
    await user.click(within(row).getByRole('button', { name: /^Bonus/ }))
    await user.click(await screen.findByRole('tab', { name: 'Основное' }))
    await user.click(await screen.findByTestId('rcv-edit'))
    const form = await screen.findByRole('dialog', { name: 'Изменить запись' })
    expect(within(form).getByRole('group', { name: /Заявить до/ })).toHaveTextContent('31.01.2027')
    await user.type(within(form).getByLabelText(/^Заметка/), 'x')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(updated).toMatchObject({ note: 'x', claim_deadline: '2027-01-31' }))
  })
})
