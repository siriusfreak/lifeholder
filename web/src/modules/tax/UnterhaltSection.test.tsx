import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  DonationReason,
  DonationStatus,
  PaymentChannel,
  UnterhaltOverviewNetIncomeSource,
  type UnterhaltOverviewSchema,
  UnterhaltPaymentSource,
  UnterhaltRecipientMatch,
  type UnterhaltRecipientSchema,
  UnterhaltRecipientState,
  UnterhaltRecipientStatus,
} from '../../gen/lifeholder/taxunterhalt/v1/taxunterhalt_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { type Call, eur, preloadViews, recorder, taxTransport } from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

const R1 = '00000000-0000-4000-8000-0000000000e1'
const R2 = '00000000-0000-4000-8000-0000000000e2'
const P1 = '00000000-0000-4000-8000-0000000000f1'
const D1 = '00000000-0000-4000-8000-0000000000f2'
const D2 = '00000000-0000-4000-8000-0000000000f3'

type RecipientInit = MessageInitShape<typeof UnterhaltRecipientSchema>
type OverviewInit = MessageInitShape<typeof UnterhaltOverviewSchema>

const candidate: RecipientInit = {
  id: R1,
  label: 'Vater Muster',
  match: UnterhaltRecipientMatch.IBAN,
  ibanCountry: 'UA',
  ibanTail: '1234',
  status: UnterhaltRecipientStatus.CANDIDATE,
  country: 'UA',
  laendergruppeAuto: 3,
  state: UnterhaltRecipientState.NONE,
  paymentsCount: 12,
  paidYear: eur('4800.00'),
  year: {},
}

const mother: RecipientInit = {
  ...candidate,
  id: R2,
  label: 'Mutter Muster',
  status: UnterhaltRecipientStatus.CONFIRMED,
  relation: 'parent',
  birthYear: 1958,
  assetsOk: true,
  state: UnterhaltRecipientState.ELIGIBLE,
  fromMonth: 1,
  months: 12,
  paid: eur('4800.00'),
  hoechst: eur('6048.00'),
  year: { income: eur('0.00'), kvPv: eur('0.00'), coPayers: eur('0.00') },
}

function register(): OverviewInit {
  return {
    year: 2025,
    recipients: [candidate, mother],
    payments: [
      {
        id: P1,
        recipientId: R2,
        bookingDate: '2025-01-05',
        amount: eur('400.00'),
        channel: PaymentChannel.BANK,
        source: UnterhaltPaymentSource.DETECTED,
        counted: true,
      },
    ],
    groups: [
      {
        key: R2,
        recipientIds: [R2],
        size: 1,
        laendergruppe: 3,
        paid: eur('4800.00'),
        paidEligible: eur('4800.00'),
        hoechst: eur('6048.00'),
        reduction: eur('0.00'),
        cap: eur('6048.00'),
        final: eur('4800.00'),
        effect: eur('1450.00'),
      },
    ],
    netIncome: eur('38000.00'),
    netIncomeSource: UnterhaltOverviewNetIncomeSource.WAGES,
    opferPct: '45',
    opferCap: eur('17100.00'),
    total: eur('4800.00'),
    potentialTotal: eur('4800.00'),
    donations: [
      {
        id: D1,
        bookingDate: '2025-05-02',
        amount: eur('500.00'),
        payee: 'Tierheim Berlin e.V.',
        reason: DonationReason.PURPOSE,
        status: DonationStatus.DETECTED,
        visibility: Visibility.PRIVATE,
        needsReceipt: true,
        own: true,
      },
      {
        id: D2,
        bookingDate: '2025-06-02',
        amount: eur('40.00'),
        payee: 'UNICEF',
        reason: DonationReason.NAME,
        status: DonationStatus.DETECTED,
        visibility: Visibility.HOUSEHOLD,
        own: false,
      },
    ],
  }
}

function serve(reg: OverviewInit = register()) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const answer = () => ({ overview: reg })
  const { transport } = taxTransport({
    unterhalt: {
      getTaxUnterhalt: () => answer(),
      refreshTaxUnterhalt: rec(answer),
      setTaxUnterhaltSettings: rec(answer),
      createTaxUnterhaltRecipient: rec(answer),
      updateTaxUnterhaltRecipient: rec((req) => {
        reg.recipients = (reg.recipients ?? []).map((r) =>
          r.id === req.id && req.status !== undefined
            ? { ...r, status: req.status as number as UnterhaltRecipientStatus }
            : r,
        )
        return answer()
      }),
      deleteTaxUnterhaltRecipient: rec(answer),
      setTaxUnterhaltYear: rec(answer),
      acceptTaxUnterhalt: rec(() => {
        const g = reg.groups?.[0]
        if (g) g.acceptedAmount = g.final
        return answer()
      }),
      withdrawTaxUnterhalt: rec(answer),
      createTaxUnterhaltPayment: rec(answer),
      updateTaxUnterhaltPayment: rec(answer),
      deleteTaxUnterhaltPayment: rec(answer),
      updateTaxDonation: rec(answer),
    },
  })
  return { calls, transport }
}

const PATH = '/papers/tax/2025/expenses/unterhalt'

describe('Расходы → Unterhalt', () => {
  it('says the section is private and lists candidates, the people and donations', async () => {
    const { transport } = serve()
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('unterhalt-private')).toHaveTextContent(/видите только вы/)
    const rows = await screen.findAllByTestId('unterhalt-row')
    expect(rows[0]).toHaveTextContent(/Vater Muster.*IBAN UA…1234/)
    // A Russian plural, not «перевод(ов)».
    expect(rows[0]).toHaveTextContent('12 переводов')
    expect(screen.getByTestId('unterhalt-net-edit')).toHaveTextContent('Изменить нетто-доход')
    expect(screen.getByTestId('unterhalt-total')).toHaveTextContent(/4\s800,00\s€/)
    expect(screen.getByTestId(`unterhalt-final-${R2}`)).toHaveTextContent(/4\s800,00\s€/)
    expect(screen.getByTestId(`unterhalt-state-${R2}`)).toHaveTextContent(/с 1-го месяца/)
    expect(screen.getByTestId(`unterhalt-don-receipt-${D1}`)).toHaveTextContent(
      /Zuwendungsbestätigung/,
    )
  })

  it('confirms a candidate in its row and moves the amount into the joint return', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId(`unterhalt-confirm-${R1}`))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxUnterhaltRecipient',
      req: {
        year: 2025,
        id: R1,
        status: 'UPDATE_TAX_UNTERHALT_RECIPIENT_REQUEST_STATUS_CONFIRMED',
      },
    })
    await user.click(screen.getByRole('button', { name: /Mutter Muster/ }))
    const drawer = await screen.findByTestId('unterhalt-drawer')
    await user.click(within(drawer).getByTestId(`unterhalt-accept-${R2}`))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({ method: 'acceptTaxUnterhalt', req: { year: 2025, id: R2 } })
    expect(await within(drawer).findByTestId(`unterhalt-accepted-${R2}`)).toHaveTextContent(
      /4\s800,00\s€/,
    )
  })

  it('shows what was transferred while the calculation waits for data, and the person’s data', async () => {
    const reg = register()
    const father = {
      ...mother,
      id: R1,
      label: 'Vater Muster',
      state: UnterhaltRecipientState.PENDING,
      kindergeld: false,
      householdGroup: 'Eltern',
      householdSize: 2,
      year: {
        income: eur('1800.00'),
        incomeKind: 'pension',
        kvPv: eur('240.00'),
        coPayers: eur('300.00'),
      },
    }
    reg.recipients = [father, { ...mother, householdGroup: 'Eltern', householdSize: 2 }]
    reg.groups = [
      {
        key: 'Eltern',
        recipientIds: [R1, R2],
        size: 2,
        laendergruppe: 3,
        paid: eur('1500.00'),
        paidEligible: eur('0.00'),
        hoechst: eur('0.00'),
        reduction: eur('0.00'),
        cap: eur('0.00'),
        final: eur('0.00'),
        pending: true,
      },
    ]
    reg.payments = [
      {
        id: P1,
        recipientId: R1,
        bookingDate: '2025-03-01',
        amount: eur('1500.00'),
        channel: PaymentChannel.BANK,
        source: UnterhaltPaymentSource.MANUAL,
        counted: true,
      },
    ]
    const { calls, transport } = serve(reg)
    const { user } = renderApp({ path: `${PATH}?open=tax_unterhalt_recipient:${R1}`, transport })
    // One household, one deduction: on its first person only.
    await waitFor(() => expect(screen.getAllByTestId('unterhalt-final-Eltern')).toHaveLength(1))
    const drawer = await screen.findByTestId('unterhalt-drawer')
    const calc = within(drawer).getByTestId('unterhalt-group-Eltern')
    expect(calc).toHaveTextContent(/Переведено\s*1\s500,00\s€/)
    expect(within(drawer).getByTestId('unterhalt-calc-pending')).toBeInTheDocument()
    expect(calc).not.toHaveTextContent('Вычет')
    await user.click(within(drawer).getByRole('tab', { name: /Данные/ }))
    for (const text of ['Eltern', 'пенсия', /300,00\s€/, /Kindergeld.*нет/]) {
      expect(drawer).toHaveTextContent(text)
    }
    // A transfer typed by hand is deleted only after the dialog.
    await user.click(within(drawer).getByRole('tab', { name: /Переводы/ }))
    await user.click(within(drawer).getByTestId('unterhalt-pay-delete'))
    const dialog = await screen.findByRole('alertdialog')
    expect(calls).toHaveLength(0)
    await user.click(within(dialog).getByRole('button', { name: 'Удалить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ method: 'deleteTaxUnterhaltPayment', req: { year: 2025, id: P1 } })
  })

  it('says when no one is confirmed yet', async () => {
    const reg = register()
    reg.recipients = [candidate]
    reg.groups = []
    const { transport } = serve(reg)
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('unterhalt-none-confirmed')).toHaveTextContent(
      'Подтверждённых получателей пока нет',
    )
  })

  it('ticks a checklist item and dismisses a donation', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({
      path: `${PATH}?open=tax_unterhalt_recipient:${R2}`,
      transport,
    })
    const drawer = await screen.findByTestId('unterhalt-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /Документы/ }))
    const check = within(drawer).getByTestId(`unterhalt-check-${R2}`)
    await user.click(within(check).getAllByRole('checkbox')[0] as HTMLElement)
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'setTaxUnterhaltYear',
      req: { year: 2025, id: R2, erklaerung: true },
    })
    await user.click(within(drawer).getByTestId('unterhalt-drawer-close'))
    // The spouse's donation from the shared account is listed but only its owner can dismiss it.
    expect(within(screen.getByTestId(`unterhalt-don-${D2}`)).queryByRole('button')).toBeNull()
    await user.click(within(screen.getByTestId(`unterhalt-don-${D1}`)).getByRole('button'))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({
      method: 'updateTaxDonation',
      req: { year: 2025, id: D1, status: 'UPDATE_TAX_DONATION_REQUEST_STATUS_DISMISSED' },
    })
  })

  it('adds a person, edits one, adds a payment and saves the net income in form drawers', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('unterhalt-add'))
    const add = await screen.findByTestId('unterhalt-add-form')
    await user.type(within(add).getByRole('textbox', { name: 'Имя' }), 'Erika')
    await user.click(within(add).getByRole('button', { name: 'Добавить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'createTaxUnterhaltRecipient',
      req: { year: 2025, label: 'Erika' },
    })
    await waitFor(() => expect(screen.queryByTestId('unterhalt-add-form')).toBeNull())

    await user.click(screen.getByRole('button', { name: /Mutter Muster/ }))
    const drawer = await screen.findByTestId('unterhalt-drawer')
    await user.click(within(drawer).getByTestId('unterhalt-edit'))
    const form = await screen.findByTestId('unterhalt-rcpt-form')
    const birth = within(form).getByRole('textbox', { name: /Год рождения/ })
    await user.clear(birth)
    await user.type(birth, '1950')
    await user.type(within(form).getByRole('textbox', { name: /Собственный доход/ }), '1200')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(3))
    expect(calls[1]).toEqual({
      method: 'updateTaxUnterhaltRecipient',
      req: {
        year: 2025,
        id: R2,
        relation: 'parent',
        country: 'UA',
        laendergruppe: 0,
        birthYear: 1950,
        exemption: '',
        kindergeld: false,
        assetsOk: true,
        householdGroup: '',
        householdSize: 0,
      },
    })
    expect(calls[2]).toEqual({
      method: 'setTaxUnterhaltYear',
      req: { year: 2025, id: R2, income: '1200', incomeKind: '', kvPv: '0', coPayers: '0' },
    })
    await waitFor(() => expect(screen.queryByTestId('unterhalt-rcpt-form')).toBeNull())

    await user.click(within(drawer).getByRole('tab', { name: /Переводы/ }))
    await user.click(within(drawer).getByTestId('unterhalt-pay-add'))
    const pay = await screen.findByTestId('unterhalt-pay-form')
    await user.type(within(pay).getByRole('textbox', { name: /Сумма/ }), '250')
    await user.click(within(pay).getByRole('button', { name: 'Добавить платёж' }))
    await waitFor(() => expect(calls).toHaveLength(4))
    expect(calls[3]).toEqual({
      method: 'createTaxUnterhaltPayment',
      req: {
        year: 2025,
        recipientId: R2,
        bookingDate: '2025-01-01',
        amount: '250',
        channel: 'PAYMENT_CHANNEL_BANK',
      },
    })
    await waitFor(() => expect(screen.queryByTestId('unterhalt-pay-form')).toBeNull())
    await user.click(within(drawer).getByTestId('unterhalt-drawer-close'))

    await user.click(screen.getByTestId('unterhalt-net-edit'))
    const net = await screen.findByTestId('unterhalt-net-form')
    await user.type(within(net).getByRole('textbox', { name: /Нетто-доход/ }), '36000')
    await user.click(within(net).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(5))
    expect(calls[4]).toEqual({
      method: 'setTaxUnterhaltSettings',
      req: { year: 2025, netIncome: '36000' },
    })
  })
})
