import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { Promo, Subscription, SubscriptionDetail } from './testTypes.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'

const sub: Subscription = {
  id: 's1',
  owner_id: ME,
  owner_name: 'Вера',
  is_mine: true,
  editable: true,
  visibility: 'household',
  status: 'active',
  origin: 'bank',
  name: 'Telekom Deutschland GmbH',
  display_name: 'Telekom Deutschland GmbH',
  merchant: 'Telekom',
  category: 'telecom',
  amount: '19.95',
  currency: 'EUR',
  monthly: '19.95',
  cadence: 'monthly',
  variable: false,
  confidence: 0.95,
  terms: {
    min_term_months: 0,
    notice_value: 0,
    notice_month_end: false,
    renewal_months: 0,
    consumer_rules: true,
  },
  cancel_anytime: false,
  reminder_days: 14,
  calendar_reminder: false,
  notes: '',
  open_events: 0,
  created_at: '2026-11-01T10:00:00Z',
  updated_at: '2026-11-01T10:00:00Z',
  is_contract: true,
  contract: false,
  contract_docs: 0,
  pending_terms: 0,
}

const detail: SubscriptionDetail = {
  subscription: sub,
  charges: [],
  events: [],
  signals: [],
  documents: [],
  terms_suggestions: [],
}

const mailPromo: Promo = {
  id: 'p1',
  subscription_id: 's1',
  source: 'email',
  status: 'running',
  visibility: 'private',
  is_mine: true,
  promo_until: '2027-02-28',
  promo_price: '19.95',
  regular_price: '49.95',
  yearly_increase: '360.00',
  cancel_by: '2027-01-31',
  term_end: '2027-02-28',
  cancel_anytime: false,
}

function backend(promos: Promo[]) {
  const writes: { method: string; url: string; body: unknown }[] = []
  server.use(
    http.get('*/api/subscriptions', () => HttpResponse.json({ items: [sub] })),
    http.get('*/api/subscriptions/s1', () => HttpResponse.json(detail)),
    http.get('*/api/subscriptions/s1/promos', () => HttpResponse.json({ items: promos })),
    http.put('*/api/subscriptions/s1/promo', async ({ request }) => {
      const body = await request.json()
      writes.push({ method: 'PUT', url: new URL(request.url).pathname, body })
      return HttpResponse.json({
        ...mailPromo,
        id: 'p2',
        source: 'manual',
        visibility: 'household',
      })
    }),
    http.delete('*/api/subscriptions/s1/promos/:pid', ({ request }) => {
      writes.push({ method: 'DELETE', url: new URL(request.url).pathname, body: null })
      return new HttpResponse(null, { status: 204 })
    }),
  )
  return writes
}

describe('PromoSection', () => {
  it('shows a promo from the mail with the yearly increase and the Kündigung deadline', async () => {
    const writes = backend([mailPromo])
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await screen.findByTestId('subs-promo')
    const item = await within(sec).findByTestId('subs-promo-item')
    expect(item).toHaveTextContent('из вашей почты')
    expect(item).toHaveTextContent('видно только вам')
    expect(item).toHaveTextContent('28.02.2027')
    expect(item).toHaveTextContent('360,00')
    expect(item).toHaveTextContent('31.01.2027')
    await user.click(within(item).getByTestId('subs-promo-dismiss'))
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]).toMatchObject({ method: 'DELETE', url: '/api/subscriptions/s1/promos/p1' })
  })

  it('adds a promo by hand in a FormDrawer, kept private on a shared subscription when asked', async () => {
    const writes = backend([])
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await screen.findByTestId('subs-promo')
    expect(sec).toHaveTextContent('Акций не найдено')
    await user.click(within(sec).getByTestId('subs-promo-add'))
    // A FormDrawer: nothing to save until there is an end date or a bonus.
    const form = await screen.findByRole('dialog', { name: 'Акционная цена и бонус' })
    const save = within(form).getByRole('button', { name: /^Сохранить/ })
    expect(save).toBeDisabled()
    await user.type(within(form).getByLabelText(/^Акционная цена, €/), '19,95')
    await user.type(within(form).getByLabelText(/^Потом, €/), '49,95')
    await user.type(within(form).getByLabelText(/^Neukundenbonus/), '100')
    await user.click(within(form).getByRole('checkbox', { name: 'Только для меня' }))
    await user.click(save)
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]?.body).toEqual({
      promo_price: '19.95',
      regular_price: '49.95',
      bonus_amount: '100',
      private: true,
    })
  })
})
