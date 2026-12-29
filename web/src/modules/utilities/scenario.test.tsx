import { screen, waitFor } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/utilities.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Коммуналка», written before the page moves to the record tracker
// (stage 4): the meter with its supplier, the projected Nachzahlung and the Abschlag that would
// cover it, and a reading taken from a photo of the meter, checked and saved. The backend is the
// REST API's MSW handlers and every step reads the screen as a person does, so it holds for the
// old page and the rewritten one alike.

setupMswServer()

type S = components['schemas']
const METER = '00000000-0000-4000-8000-0000000000e1'
const CONTRACT = '00000000-0000-4000-8000-0000000000e2'

const readings: S['Reading'][] = [
  {
    id: '00000000-0000-4000-8000-0000000000f1',
    read_on: '2026-01-01',
    value: '10000',
    source: 'manual',
    kind: 'actual',
    meter_id: METER,
    by_me: true,
  },
  {
    id: '00000000-0000-4000-8000-0000000000f2',
    read_on: '2026-03-15',
    value: '10584',
    source: 'photo',
    kind: 'actual',
    meter_id: METER,
    by_me: false,
  },
]

const overview: S['Overview'] = {
  today: '2026-03-20',
  contracts: [
    {
      contract: {
        id: CONTRACT,
        kind: 'electricity',
        provider: 'Stadtwerke Muster',
        payee: '',
        customer_number: '',
        meter_number: '1EMH0041',
        unit: 'kwh',
        unit_price_ct: '32',
        base_price_year: '120',
        abschlag: '50',
        period_start: '2026-01-01',
        reminders: true,
        notes: '',
        mine: true,
        shared: true,
        meter_id: METER,
        supply_type: 'normal',
        status: 'active',
        contract_number: '',
        notice: { month_end: false, anytime: false },
        bonus: {},
        final_bill: {},
        origin: 'manual',
      },
      readings,
      prices: [],
      findings: [],
      payments: [{ month: '2026-01-01', amount: '50.00', count: 1, mine: true }],
      projection: {
        period_from: '2026-01-01',
        period_to: '2027-01-01',
        from: '2026-01-01',
        to: '2026-03-15',
        units: '584',
        daily_units: '8',
        annual_units: '2922',
        annual_billed: '2922',
        conversion_estimated: false,
        cost: '1055.04',
        paid_so_far: '100.00',
        paid_months: 2,
        planned: false,
        abschlaege: '600.00',
        balance: '-455.04',
        gap_pct: '43.1',
        over_threshold: true,
        suggested_abschlag: '88',
      },
      bills: [],
    },
  ],
  meters: [
    {
      meter: {
        id: METER,
        kind: 'electricity',
        meter_number: '1EMH0041',
        malo_present: false,
        unit: 'kwh',
        label: '',
        mine: true,
        shared: true,
      },
      readings,
      years: [],
      contract_ids: [CONTRACT],
    },
  ],
  switches: [],
  letters: [],
  alerts: [],
  scan_ready: true,
  letters_ready: false,
}

describe('Коммуналка: main scenario', () => {
  it('shows the meter and its projection, and saves a reading read from a photo', async () => {
    const posted: { meter: string; body: unknown }[] = []
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json(overview)),
      http.post('*/api/utilities/scan', () =>
        HttpResponse.json({
          readable: true,
          value: '10650.5',
          meter_number: '1EMH0041',
          unit: 'kwh',
          contract_id: CONTRACT,
          meter_id: METER,
        }),
      ),
      http.post('*/api/utilities/meters/:id/readings', async ({ request, params }) => {
        posted.push({ meter: String(params.id), body: await request.json() })
        return HttpResponse.json({ ...readings[1], id: 'r9', value: '10650.5' }, { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/obligations/utilities' })
    expect((await screen.findAllByText(/Stadtwerke Muster/)).length).toBeGreaterThan(0)
    // The row's forecast: the amount over «Nachzahlung», the whole sentence as its title.
    expect(screen.getAllByTitle(/Nachzahlung ≈ 455,04/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/1EMH0041/).length).toBeGreaterThan(0)

    const photo = new File([new Uint8Array([0xff, 0xd8, 0xff])], 'meter.jpg', {
      type: 'image/jpeg',
    })
    await user.upload(screen.getByLabelText('Показание по фото'), photo)
    expect(await screen.findByDisplayValue('10650.5')).toBeInTheDocument()
    expect(screen.getAllByText(/Счётчик № 1EMH0041/).length).toBeGreaterThan(0)
    await user.click(screen.getByRole('button', { name: 'Сохранить показание' }))
    await waitFor(() =>
      expect(posted).toContainEqual({
        meter: METER,
        body: expect.objectContaining({ value: '10650.5', source: 'photo' }),
      }),
    )
  })
})
