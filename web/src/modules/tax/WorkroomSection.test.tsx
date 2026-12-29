import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { PRIVACY_KEY } from '../../app/privacy.tsx'
import {
  ArbeitszimmerCostKind,
  ArbeitszimmerLineReason,
  ArbeitszimmerLineSource,
  ArbeitszimmerStatusChosen,
  type ArbeitszimmerStatusSchema,
  ArbeitszimmerVariantKey,
} from '../../gen/lifeholder/taxworkroom/v1/taxworkroom_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { type Call, eur, preloadViews, recorder, taxTransport } from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

afterEach(() => {
  localStorage.clear()
  delete document.documentElement.dataset.privacy
})

const lease = '11111111-1111-4111-8111-111111111111'
const kautionTx = '22222222-2222-4222-8222-222222222222'
const rentTx = '33333333-3333-4333-8333-333333333333'

type StatusInit = MessageInitShape<typeof ArbeitszimmerStatusSchema>

const tages = {
  key: ArbeitszimmerVariantKey.TAGESPAUSCHALE,
  allowed: true,
  arbeitszimmer: eur('0.00'),
  tagesDays: 180,
  tages: eur('1080.00'),
  total: eur('1080.00'),
}

const base: StatusInit = {
  year: 2025,
  evidence: {
    known: true,
    supports: true,
    homeDays: 180,
    officeDays: 48,
    homeShare: '0.7895',
  },
  variants: [tages],
  chosen: ArbeitszimmerStatusChosen.TAGESPAUSCHALE,
  effectEur: eur('0.00'),
  potentialEur: eur('0.00'),
  leases: [{ id: lease, title: 'Wohnung Mitte', areaM2: '60.00' }],
  suggested: [{ fromMonth: 1, toMonth: 12, roomM2: '0.00', flatM2: '60.00', leaseId: lease }],
  jahrespauschale: eur('1260.00'),
  tagesPerDay: eur('6.00'),
  tagesMaxDays: 210,
  kz: '325',
  kzVerified: true,
}

const ready: StatusInit = {
  ...base,
  setup: {
    periods: [{ fromMonth: 1, toMonth: 12, roomM2: '12.00', flatM2: '60.00', leaseId: lease }],
    exclusiveUse: true,
    notPassage: true,
    sameWork: true,
    mittelpunkt: 'yes',
    sharedPct: 50,
  },
  ready: true,
  lines: [
    {
      key: `transaction:${rentTx}`,
      source: ArbeitszimmerLineSource.TRANSACTION,
      sourceId: rentTx,
      kind: ArbeitszimmerCostKind.RENT,
      date: '2025-01-01',
      description: 'Hausverwaltung · Miete',
      amount: eur('1500.00'),
      share: '1.00',
      default: true,
      include: true,
      deductible: eur('300.00'),
      evidence: [{ kind: 'transaction', id: rentTx }],
    },
    {
      key: `transaction:${kautionTx}`,
      source: ArbeitszimmerLineSource.TRANSACTION,
      sourceId: kautionTx,
      kind: ArbeitszimmerCostKind.RENT,
      date: '2025-01-05',
      description: 'Mietkaution',
      amount: eur('4500.00'),
      share: '1.00',
      default: false,
      reason: ArbeitszimmerLineReason.DEPOSIT,
      deductible: eur('900.00'),
      evidence: [{ kind: 'transaction', id: kautionTx }],
    },
  ],
  variants: [
    tages,
    {
      key: ArbeitszimmerVariantKey.ACTUAL,
      allowed: true,
      arbeitszimmer: eur('3600.00'),
      tages: eur('0.00'),
      total: eur('3600.00'),
    },
    {
      key: ArbeitszimmerVariantKey.PAUSCHALE,
      allowed: true,
      arbeitszimmer: eur('1260.00'),
      tages: eur('0.00'),
      total: eur('1260.00'),
    },
  ],
  chosen: ArbeitszimmerStatusChosen.ACTUAL,
  effectEur: eur('1012.00'),
}

function serve(status: StatusInit) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const { transport } = taxTransport({
    workroom: {
      getTaxArbeitszimmer: () => ({ status }),
      putTaxArbeitszimmer: rec(() => ({ status })),
      deleteTaxArbeitszimmer: rec(() => ({})),
    },
  })
  return { calls, transport }
}

const PATH = '/papers/tax/2025/expenses/workroom'

describe('Расходы → Кабинет', () => {
  it('starts a setup from the tenancy in a form drawer and saves the answers', async () => {
    const { calls, transport } = serve(base)
    const { user } = renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-az-variant-tagespauschale')).toHaveTextContent(/1\s?080/)
    await user.click(screen.getByTestId('tax-az-start'))
    const form = await screen.findByTestId('tax-az-form')
    const period = within(form).getByTestId('tax-az-form-period')
    expect(within(period).getByRole('textbox', { name: /Квартира/ })).toHaveValue('60,00')
    await user.type(within(period).getByRole('textbox', { name: /Комната/ }), '12,5')
    await user.click(within(form).getByRole('button', { name: /Mittelpunkt/ }))
    await user.click(await screen.findByRole('option', { name: 'да' }))
    await user.click(within(form).getByRole('button', { name: /почти полностью/ }))
    await user.click(await screen.findByRole('option', { name: 'да' }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'putTaxArbeitszimmer',
      req: {
        year: 2025,
        periods: [{ fromMonth: 1, toMonth: 12, roomM2: '12.5', flatM2: '60.00', leaseId: lease }],
        exclusiveUse: true,
        mittelpunkt: 'yes',
        sharedPct: 50,
      },
    })
  })

  it('fills the flat’s area from the tenancy picked for a period without one', async () => {
    const { transport } = serve({
      ...base,
      suggested: [{ fromMonth: 1, toMonth: 12, roomM2: '0.00', flatM2: '0.00' }],
    })
    const { user } = renderApp({ path: `${PATH}?setup=1`, transport })
    const form = await screen.findByTestId('tax-az-form')
    const flat = () => within(form).getByRole('textbox', { name: /Квартира/ })
    expect(flat()).toHaveValue('')
    await user.click(within(form).getByRole('button', { name: /Договор аренды/ }))
    await user.click(await screen.findByRole('option', { name: 'Wohnung Mitte' }))
    await waitFor(() => expect(flat()).toHaveValue('60,00'))
  })

  it('names a missing area instead of saving', async () => {
    const { calls, transport } = serve(base)
    const { user } = renderApp({ path: `${PATH}?setup=1`, transport })
    const form = await screen.findByTestId('tax-az-form')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText(/Проверьте значение|Заполните/)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('shows the chosen option, the Kennzahl and the Kaution left out; including it saves an override', async () => {
    const { calls, transport } = serve(ready)
    const { user } = renderApp({ path: PATH, transport })
    const actual = await screen.findByTestId('tax-az-variant-actual')
    expect(actual).toHaveTextContent(/выбрано/)
    expect(screen.getByTestId('tax-az-kz')).toHaveTextContent(/Kz 325/)
    expect(screen.getByTestId('tax-az-effect')).toHaveTextContent(/1\s?012/)
    const lines = screen.getAllByTestId('tax-az-line')
    expect(lines).toHaveLength(2)
    const kaution = lines[1] as HTMLElement
    expect(within(kaution).getByTestId('tax-az-line-reason')).toHaveTextContent(/Kaution/)
    await user.click(within(kaution).getByTestId('tax-az-line-include'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toMatchObject({
      overrides: [{ key: `transaction:${kautionTx}`, include: true }],
      mittelpunkt: 'yes',
      sharedPct: 50,
    })
  })

  it('adds a cost by hand in a form drawer', async () => {
    const { calls, transport } = serve(ready)
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('tax-az-cost-add'))
    const form = await screen.findByTestId('tax-az-cost-form')
    await user.type(within(form).getByRole('textbox', { name: 'Описание' }), 'Schreibtischlampe')
    await user.type(within(form).getByRole('textbox', { name: /Сумма/ }), '49,90')
    await user.click(within(form).getByRole('button', { name: 'Добавить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    const req = calls[0]?.req as { costs: Record<string, unknown>[] }
    expect(req.costs).toHaveLength(1)
    expect(req.costs[0]).toMatchObject({
      kind: 'ARBEITSZIMMER_COST_KIND_FURNISHING',
      description: 'Schreibtischlampe',
      amount: { amount: '49.90', currency: 'EUR' },
      room: true,
    })
  })

  it('deletes the year’s setup only after the dialog', async () => {
    const { calls, transport } = serve(ready)
    const { user } = renderApp({ path: PATH, transport })
    const button = await screen.findByRole('button', { name: 'Удалить данные Arbeitszimmer' })
    await user.click(button)
    await cancelIn(user, 'Удалить данные Arbeitszimmer за 2025?')
    expect(calls).toHaveLength(0)
    await user.click(button)
    await confirmIn(
      user,
      'Удалить данные Arbeitszimmer за 2025?',
      'Удалить',
      'Площади и расходы за этот год придётся ввести заново.',
    )
    await waitFor(() =>
      expect(calls).toEqual([{ method: 'deleteTaxArbeitszimmer', req: { year: 2025 } }]),
    )
  })

  it('masks the amounts in privacy mode', async () => {
    localStorage.setItem(PRIVACY_KEY, 'on')
    const { transport } = serve(ready)
    renderApp({ path: PATH, transport })
    const actual = await screen.findByTestId('tax-az-variant-actual')
    expect(actual.textContent).toContain('•••')
    expect(actual.textContent?.replace(/ | /g, ' ')).not.toContain('3 600')
  })
})
