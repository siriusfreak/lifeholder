import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/inventory.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Страхование» (inventory and the Hausrat check), written before the page
// moves to the record tracker (stage 4): the things at home with their Neuwert, the
// Versicherungssumme below it (Unterversicherung) and what the insurer would pay, and a thing
// entered by hand. The backend is the REST API's MSW handlers and every step reads the screen as a
// person does, so it holds for the old page and the rewritten one alike.

setupMswServer()

type S = components['schemas']

function item(over: Partial<S['Item']>): S['Item'] {
  return {
    id: '00000000-0000-4000-8000-000000000101',
    mine: true,
    visibility: 'household',
    name: 'OLED TV',
    room: 'Wohnzimmer',
    category: 'electronics',
    valuable: false,
    quantity: 1,
    merchant: 'Muster Markt',
    brand: 'Muster',
    model: 'S95',
    serial_no: 'SN123',
    purchased_on: '2026-03-02',
    purchase_price: '1299.00',
    value: '1299.00',
    total: '1299.00',
    warranty_active: true,
    notes: '',
    source_kind: 'manual',
    order_returned: false,
    attachments: [],
    created_at: '2026-03-03T10:00:00Z',
    ...over,
  }
}

const hausrat: S['Hausrat'] = {
  configured: true,
  insured_sum: '30000.00',
  living_area_m2: '80.0',
  per_m2: '650.00',
  verzicht: false,
  valuables_cap_pct: '20.00',
  items_count: 2,
  household_total: '40000.00',
  shared_private_total: '0.00',
  shared_private_members: 0,
  own_private_total: '0.00',
  own_private_count: 0,
  own_share_private: false,
  total: '40000.00',
  valuables_total: '900.00',
  recommended_sum: '52000.00',
  suggested_sum: '52000.00',
  ratio: '0.7500',
  findings: [{ code: 'below_items', severity: 'critical', amount: '40000.00', limit: '30000.00' }],
  policies: [],
  suggestions: [],
}

describe('Страхование: main scenario', () => {
  it('shows the things, the Unterversicherung and adds a thing', async () => {
    const created: Record<string, unknown>[] = []
    const items = [
      item({}),
      item({
        id: '00000000-0000-4000-8000-000000000102',
        name: 'Ring',
        room: 'Schlafzimmer',
        category: 'jewellery',
        valuable: true,
        purchase_price: '900.00',
        value: '900.00',
        total: '900.00',
      }),
    ]
    server.use(
      http.get('*/api/inventory/items', () =>
        HttpResponse.json({
          items,
          rooms: ['Schlafzimmer', 'Wohnzimmer'],
          count: 2,
          total: '2199.00',
          valuables_total: '900.00',
          unvalued: 0,
        }),
      ),
      http.get('*/api/inventory/hausrat', () => HttpResponse.json(hausrat)),
      http.post('*/api/inventory/items', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json(item({ id: '00000000-0000-4000-8000-000000000103' }), {
          status: 201,
        })
      }),
    )
    const { user } = renderApp({ path: '/obligations/inventory' })
    expect((await screen.findAllByText('OLED TV')).length).toBeGreaterThan(0)
    expect(screen.getAllByText('Ring').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/1\s?299,00/).length).toBeGreaterThan(0)
    expect(
      (
        await screen.findAllByText(
          /Versicherungssumme 30\s?000,00 € ниже Neuwert вещей 40\s?000,00 €/,
        )
      ).length,
    ).toBeGreaterThan(0)
    expect(screen.getAllByText(/около 75 % ущерба/).length).toBeGreaterThan(0)

    await user.click(screen.getByRole('button', { name: 'Добавить вещь' }))
    // The form opens over the page, the newest dialog.
    await screen.findByLabelText(/^Название/)
    const form = screen.getAllByRole('dialog').at(-1) as HTMLElement
    await user.type(within(form).getByLabelText(/^Название/), 'Kaffeemaschine')
    await user.type(within(form).getByLabelText(/^Цена покупки за шт\., €/), '499')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({ name: 'Kaffeemaschine', purchase_price: '499' }),
    )
  })
})
