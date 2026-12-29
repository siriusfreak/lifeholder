import { screen, waitFor } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/rent.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Аренда», written before the page moves to the record tracker (stage 4):
// the tenancy and its Kaltmiete, the landlord's Mieterhöhung answered with a partial consent and
// its letter, the Nebenkosten statement with its Heizkosten cut and objection day, and a tenancy
// entered by hand. The backend is the REST API's MSW handlers and every step reads the screen as a
// person does (texts, labels, buttons), so it holds for the old page and the rewritten one alike;
// ?view= picks the rewritten page's tab and is ignored by the old one.

setupMswServer()

type S = components['schemas']

const lease: S['Lease'] = {
  id: '00000000-0000-4000-8000-0000000000a1',
  status: 'active',
  title: 'Lindenstraße 12',
  landlord: 'Hausverwaltung Muster',
  landlord_address: '',
  landlord_iban: 'DE89370400440532013000',
  tenant_names: 'Anna Muster, Boris Muster',
  property_address: 'Lindenstraße 12, 10969 Berlin',
  city: 'berlin',
  start_on: '2022-03-01',
  area_m2: '70.00',
  rent_kind: 'standard',
  prepay_operating: '160.00',
  prepay_heating: '70.00',
  mietspiegel: { edition: 'Berliner Mietspiegel 2026', field: 'H4', mid: '13.50' },
  new_build: false,
  modernised: false,
  source: 'manual',
  note: '',
  is_shared: true,
  is_mine: true,
  steps: [
    {
      id: '00000000-0000-4000-8000-0000000000b1',
      lease_id: '00000000-0000-4000-8000-0000000000a1',
      from: '2022-03-01',
      net: '880.00',
      kind: 'start',
      status: 'confirmed',
      source: 'manual',
      note: '',
      is_shared: true,
      is_mine: true,
    },
  ],
  requests: [
    {
      id: '00000000-0000-4000-8000-0000000000c1',
      lease_id: '00000000-0000-4000-8000-0000000000a1',
      kind: '558',
      received_on: '2025-11-20',
      requested_rent: '960.00',
      basis: 'mietspiegel',
      decision: 'open',
      note: '',
      is_mine: true,
      check: {
        kind: '558',
        current: '880.00',
        requested: '960.00',
        increase: '80.00',
        increase_pct: '9.1',
        reply_by: '2026-01-31',
        owed_from: '2026-02-01',
        cap_pct: '15',
        cap_reduced: true,
        cap_base: '800.00',
        cap_base_date: '2023-02-01',
        cap_limit: '920.00',
        ref_source: 'mid',
        allowed: '920.00',
        void: false,
        issues: ['over_cap'],
      },
    },
  ],
  outlook: { current: '880.00', per_m2: '12.57', cap_pct: '15', issues: [] },
  mpb: { applies: false, reason: 'no_start', over: false, issues: [] },
}

const statement: S['Statement'] = {
  id: '00000000-0000-4000-8000-0000000000d1',
  lease_id: '00000000-0000-4000-8000-0000000000a1',
  source: 'manual',
  title: 'Betriebskostenabrechnung 2024',
  period_from: '2024-01-01',
  period_to: '2024-12-31',
  received_on: '2025-09-15',
  lines: [{ cat: 'heizung', label: 'Heizkosten', amount: '1400.00' }],
  lines_manual: true,
  heating_mode: 'flat',
  heating_manual: true,
  remote_readable: 'unknown',
  monthly_info: 'unknown',
  balance: '234.00',
  is_shared: true,
  is_mine: true,
  check: {
    months: 12,
    area: '70.00',
    benchmark: 'Berliner Betriebskostenübersicht 2026',
    cats: [{ cat: 'heizung', amount: '1400.00', per_m2_month: '1.67', flag: '' }],
    total: '1400.00',
    heating_total: '1400.00',
    heat_cut_pct: '15',
    heat_cut: '210.00',
    heat_cut_maybe: false,
    not_allowed: '0.00',
    objection_by: '2026-09-15',
    flags: [],
  },
}

describe('Аренда: main scenario', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2025-11-25T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the tenancy, answers a Mieterhöhung, checks Nebenkosten and adds a tenancy', async () => {
    const decided: Record<string, unknown>[] = []
    const created: Record<string, unknown>[] = []
    let letterKind = ''
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [lease], statements: [statement], unmatched: [] }),
      ),
      http.put('*/api/rent/requests/:id', async ({ request }) => {
        decided.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json(lease.requests[0])
      }),
      http.get('*/api/rent/requests/:id/letter', ({ request }) => {
        letterKind = new URL(request.url).searchParams.get('kind') ?? ''
        return HttpResponse.json({
          kind: letterKind,
          subject: 'Ihr Mieterhöhungsverlangen',
          body: 'Sehr geehrte Damen und Herren,\nwir stimmen der Erhöhung teilweise zu.',
          explanation: 'Ответить нужно до 31.01.2026',
        })
      }),
      http.post('*/api/rent/leases', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json(lease, { status: 201 })
      }),
    )

    // The tenancy: its landlord and the Kaltmiete now.
    const first = renderApp({ path: '/obligations/rent' })
    expect((await screen.findAllByText(/Hausverwaltung Muster/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/880,00/).length).toBeGreaterThan(0)
    first.unmount()

    // The Mieterhöhung: the Kappungsgrenze leaves 920 €, consent to that much and get the letter.
    const second = renderApp({ path: '/obligations/rent?view=increases' })
    expect((await screen.findAllByText(/Ответить до 31\.01\.2026/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Выше Kappungsgrenze/).length).toBeGreaterThan(0)
    await second.user.click(screen.getByRole('button', { name: /^Частично на 920,00/ }))
    await waitFor(() =>
      expect(decided.at(-1)).toMatchObject({
        decision: 'partial',
        agreed_rent: '920.00',
        requested_rent: '960.00',
      }),
    )
    await second.user.click(screen.getByRole('button', { name: 'частичное согласие' }))
    expect(await screen.findByDisplayValue(/teilweise zu/)).toBeInTheDocument()
    expect(letterKind).toBe('partial')
    second.unmount()

    // Nebenkosten: the statement, the 15 % cut of the flat-rate Heizkosten and the objection day.
    const third = renderApp({ path: '/obligations/rent?view=nk' })
    await third.user.click(await screen.findByText('Betriebskostenabrechnung 2024'))
    expect((await screen.findAllByText(/Можно вычесть 15 %/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Возражения до 15\.09\.2026/).length).toBeGreaterThan(0)
    third.unmount()

    // A tenancy entered by hand.
    const fourth = renderApp({ path: '/obligations/rent' })
    await screen.findAllByText(/Hausverwaltung Muster/)
    await fourth.user.click(screen.getByRole('button', { name: 'Добавить аренду' }))
    await fourth.user.type(await screen.findByLabelText(/^Название/), 'Gartenweg 3')
    await fourth.user.type(screen.getByLabelText(/^Kaltmiete на начало/), '1050')
    await fourth.user.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({ title: 'Gartenweg 3', start_rent: '1050' }),
    )
  })
})
