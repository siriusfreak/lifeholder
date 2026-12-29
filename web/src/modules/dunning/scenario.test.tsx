import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/dunning.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Mahnungen», written before the page moves to the record tracker
// (stage 4): the open claims with their totals and what the checks found, a claim disputed, the
// reply letter built (nothing is sent), and a letter entered by hand. The backend is the REST API's
// MSW handlers, so the scenario holds for the old page and the rewritten one alike.

setupMswServer()

type Letter = components['schemas']['Letter']

function letter(over: Partial<Letter>): Letter {
  return {
    id: 'l1',
    source: 'document',
    stage: 'inkasso',
    level: 0,
    title: 'Zahlungsaufforderung',
    creditor: 'Muster Telekom GmbH',
    collector: 'Muster Inkasso GmbH',
    reference: 'IK-2026-1',
    invoice_refs: ['4711'],
    customer_refs: [],
    iban: '',
    letter_date: '2026-11-03',
    claim_date: '2023-03-15',
    principal: '89.90',
    collection_fees: '91.26',
    dunning_fees: '5.00',
    total: '198.50',
    currency: 'EUR',
    flat_fee_40: false,
    public_law: false,
    facts_manual: false,
    status: 'open',
    status_auto: false,
    note: '',
    case_id: over.id ?? 'l1',
    case_size: 1,
    latest: true,
    deadline: '2026-11-17',
    deadline_kind: 'pay_by',
    limitation_end: '2026-12-31',
    findings: [
      {
        code: 'paid_before',
        severity: 'critical',
        params: { date: '2023-03-28', amount: '89.90', name: 'MUSTER TELEKOM', account: '' },
        sources: [{ label: '§ 362 BGB', url: 'https://www.gesetze-im-internet.de/bgb/__362.html' }],
      },
    ],
    replies: ['paid', 'disputed'],
    ...over,
  }
}

describe('Mahnungen: main scenario', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows a claim with its checks, disputes it, builds a reply and adds a letter', async () => {
    const statuses: unknown[] = []
    const replies: unknown[] = []
    const created: Record<string, unknown>[] = []
    server.use(
      http.get('*/api/dunning', () =>
        HttpResponse.json({
          items: [letter({})],
          summary: {
            open: 1,
            court: 0,
            paid_before: 1,
            time_barred: 0,
            stale: 0,
            open_total: '198.50',
            next_deadline: '2026-11-17',
          },
        }),
      ),
      http.get('*/api/dunning/:id', ({ params }) =>
        HttpResponse.json(letter({ id: String(params.id) })),
      ),
      http.post('*/api/dunning/:id/status', async ({ request, params }) => {
        statuses.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(letter({ status: 'disputed' }))
      }),
      http.post('*/api/dunning/:id/reply', async ({ request, params }) => {
        replies.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json({
          kind: 'paid',
          sender: 'Anna Muster',
          recipient: 'Muster Inkasso GmbH',
          place_date: 'Berlin, 21.11.2026',
          subject: 'Ihr Schreiben vom 03.11.2026',
          body: 'Sehr geehrte Damen und Herren, … bereits am 28.03.2023 beglichen …',
          law: ['§ 362 Abs. 1 BGB'],
          sources: [],
        })
      }),
      http.post('*/api/dunning', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json(letter({ id: 'n1', source: 'manual' }), { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/dunning' })
    const rows = await screen.findAllByTestId('dun-row', {}, { timeout: 5000 })
    const row = rows[0] as HTMLElement
    expect(row).toHaveTextContent('Muster Inkasso GmbH')
    expect(row).toHaveTextContent('198,50')
    // The rewritten page shows a claim's checks in its drawer (one step added after the rewrite).
    await user.click(within(row).getByRole('button', { name: /Muster Inkasso GmbH/ }))
    expect(screen.getByTestId('dun-f-paid_before')).toHaveTextContent('Уже оплачено: 28.03.2023')

    await user.click(screen.getByRole('button', { name: 'Оспорено' }))
    await waitFor(() => expect(statuses).toContainEqual({ id: 'l1', action: 'dispute' }))

    await user.click(screen.getByRole('button', { name: 'Письмо-ответ' }))
    const sheet = await screen.findByTestId('dun-reply-sheet')
    expect(sheet).toHaveTextContent('Muster Inkasso GmbH')
    await waitFor(() =>
      expect(replies).toContainEqual(expect.objectContaining({ id: 'l1', kind: 'paid' })),
    )
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByTestId('dun-reply-sheet')).toBeNull())

    await user.click(screen.getByRole('button', { name: 'Добавить письмо' }))
    await user.type(await screen.findByLabelText(/^Кредитор/), 'Muster Strom GmbH')
    await user.type(screen.getByLabelText(/^Всего, €/), '45,10')
    await user.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({ creditor: 'Muster Strom GmbH', total: '45.10' }),
    )
  })
})
