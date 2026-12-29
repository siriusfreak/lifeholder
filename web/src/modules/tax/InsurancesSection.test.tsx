import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  Assessment,
  InsuranceOrigin,
  type InsuranceOverviewSchema,
  InsurancePool,
  type InsuranceSchema,
  InsuranceStatus,
  InsuranceType,
  InsuranceTypeSource,
  InsuranceVisibility,
  InsuranceYearAmountsAmountSource,
  ItemStatus,
} from '../../gen/lifeholder/taxinsurance/v1/taxinsurance_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { type Call, eur, ME, preloadViews, recorder, taxTransport } from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

type InsInit = MessageInitShape<typeof InsuranceSchema>
type OverviewInit = MessageInitShape<typeof InsuranceOverviewSchema>

const I1 = '00000000-0000-4000-8000-000000000101'
const I2 = '00000000-0000-4000-8000-000000000102'
const I3 = '00000000-0000-4000-8000-000000000103'
const I4 = '00000000-0000-4000-8000-000000000104'

const haftpflicht: InsInit = {
  id: I1,
  name: 'Privathaftpflicht',
  insurer: 'Muster Versicherung AG',
  insType: InsuranceType.HAFTPFLICHT,
  typeSource: InsuranceTypeSource.DOCUMENT,
  status: InsuranceStatus.DETECTED,
  origin: InsuranceOrigin.MAIL,
  policyholderUserId: ME,
  visibility: InsuranceVisibility.HOUSEHOLD,
  isMine: true,
  year: {
    bookingsCount: 12,
    refundEur: eur('0.00'),
    paidBookingsEur: eur('79.20'),
    certifiedEur: eur('79.20'),
    amountSource: InsuranceYearAmountsAmountSource.CERTIFICATE,
    amountEur: eur('79.20'),
  },
  pool: InsurancePool.SONSTIGE,
  kz: '502',
  formLine: 'Vorsorgeaufwand Z.46 · Kz 502',
  deductibleEur: eur('79.20'),
  effectEur: eur('0.00'),
  explainCode: 'sonstige',
  splits: {},
  evidence: [{ subjectKind: 'mail_extraction', role: 'invoice', hidden: true, ownerName: 'Олег' }],
  itemId: 'it1',
  itemStatus: ItemStatus.SUGGESTED,
}

const kfz: InsInit = {
  ...haftpflicht,
  id: I2,
  name: 'Beispiel Kfz-Versicherung',
  insurer: 'Beispiel Auto AG',
  insType: InsuranceType.KFZ,
  typeSource: InsuranceTypeSource.RULE,
  origin: InsuranceOrigin.TRANSACTION,
  year: {
    bookingsCount: 1,
    amountSource: InsuranceYearAmountsAmountSource.BOOKINGS,
    amountEur: eur('540.00'),
  },
  deductibleEur: eur('0.00'),
  effectEur: undefined,
  explainCode: 'kfz_haftpflicht_part',
  missing: ['kfz_split'],
  estimateEur: eur('324.00'),
  evidence: [],
  itemId: undefined,
  itemStatus: undefined,
}

const hausrat: InsInit = {
  ...kfz,
  id: I3,
  name: 'Hausrat',
  insurer: 'Allianz',
  insType: InsuranceType.HAUSRAT,
  pool: InsurancePool.NONE,
  explainCode: 'not_deductible',
  missing: [],
  estimateEur: undefined,
  kz: undefined,
  formLine: undefined,
}

const unknown: InsInit = {
  ...kfz,
  id: I4,
  name: 'Muster Versicherung',
  insurer: 'Muster Versicherung',
  insType: InsuranceType.UNKNOWN,
  pool: InsurancePool.UNKNOWN,
  candidates: [InsuranceType.HAFTPFLICHT, InsuranceType.HAUSRAT],
  explainCode: 'unknown_type',
  missing: ['unknown_type'],
  estimateEur: undefined,
}

function register(insurances: InsInit[], absorbed = true): OverviewInit {
  return {
    year: 2025,
    insurances,
    vorsorge: {
      assessment: Assessment.JOINT,
      basisEur: eur(absorbed ? '9864.00' : '1200.00'),
      otherEur: eur('1063.20'),
      capEur: eur('3800.00'),
      deductibleEur: eur(absorbed ? '9864.00' : '2263.20'),
      absorbed,
      headroomEur: eur(absorbed ? '0.00' : '2600.00'),
    },
  }
}

function serve(reg: OverviewInit) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const { transport } = taxTransport({
    insurances: {
      listTaxInsurances: () => ({ overview: reg }),
      updateTaxInsurance: rec((req) => {
        const cur = (reg.insurances ?? []).find((x) => x.id === req.id) ?? haftpflicht
        const next: InsInit = { ...cur, missing: [] }
        if (req.splits?.kfzHaftpflichtShare) next.deductibleEur = eur('297.00')
        reg.insurances = (reg.insurances ?? []).map((x) => (x.id === next.id ? next : x))
        return { insurance: next }
      }),
      createTaxInsurance: rec(() => ({ insurance: haftpflicht })),
      deleteTaxInsurance: rec(() => ({})),
      setTaxInsuranceYear: rec(() => ({ insurance: haftpflicht })),
    },
  })
  return { calls, transport }
}

const PATH = '/papers/tax/2025/expenses/insurances'

describe('Расходы → Страховки', () => {
  it('says plainly that the cap is used up and shows an effect of 0 €, not a dash', async () => {
    const { transport } = serve(register([haftpflicht, kfz]))
    const { user } = renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-cap-text')).toHaveTextContent(
      /Лимит 3\s800,00\s€ уже закрыт базовой медстраховкой \(9\s864,00\s€\)/,
    )
    expect(screen.getByTestId('tax-vorsorge-cap')).toHaveAttribute('data-absorbed', 'true')
    const [first, second] = screen.getAllByTestId('tax-ins-row') as HTMLElement[]
    expect(within(first as HTMLElement).getByTestId('tax-ins-effect')).toHaveTextContent(
      /^0,00\s€$/,
    )
    expect(within(second as HTMLElement).getByTestId('tax-ins-effect')).toHaveTextContent('—')
    expect(second).toHaveTextContent('укажите долю Haftpflicht')
    expect(screen.getByTestId('tax-expenses-insurances')).toHaveAttribute('aria-current', 'page')
    // The drawer: the amount's source, the form line, the evidence of the spouse's mail.
    await user.click(
      within(first as HTMLElement).getByRole('button', { name: /Privathaftpflicht/ }),
    )
    const drawer = await screen.findByTestId('tax-ins-drawer')
    expect(within(drawer).getByTestId('tax-ins-source')).toHaveTextContent('Bescheinigung')
    expect(drawer).toHaveTextContent('Vorsorgeaufwand Z.46 · Kz 502')
    expect(drawer).toHaveTextContent('списаний: 12')
    await user.click(
      within(drawer).getByRole('tab', { name: /Доказательства|Источники|Evidence|Подтверждения/ }),
    )
    expect(within(drawer).getByTestId('tax-evidence-hidden')).toHaveTextContent('из почты Олег')
  })

  it('shows the headroom when Basis does not reach the cap', async () => {
    const { transport } = serve(register([haftpflicht], false))
    renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-cap-text')).toHaveTextContent(
      /прочие страховки уменьшают налог ещё на 2\s600,00\s€/,
    )
  })

  it('dims a policy that never counts and names the reason', async () => {
    const { transport } = serve(register([hausrat]))
    renderApp({ path: `${PATH}?open=tax_insurance:${I3}`, transport })
    const row = await screen.findByTestId('tax-ins-row')
    expect(within(row).getByTestId('tax-ins-deductible')).toHaveTextContent('—')
    const drawer = await screen.findByTestId('tax-ins-drawer')
    expect(within(drawer).getByTestId('tax-ins-reason')).toHaveTextContent(
      'не вычитается: такие страховки налог не уменьшают',
    )
  })

  it('offers the likely types of an unknown policy first and saves the pick', async () => {
    const { calls, transport } = serve(register([unknown]))
    const { user } = renderApp({ path: `${PATH}?open=tax_insurance:${I4}`, transport })
    const drawer = await screen.findByTestId('tax-ins-drawer')
    await user.click(within(drawer).getByRole('button', { name: /Выберите тип|тип/i }))
    const options = await screen.findAllByRole('option')
    expect(options.slice(0, 2).map((o) => o.textContent)).toEqual([
      expect.stringMatching(/^Privathaftpflicht.*Скорее всего/),
      expect.stringMatching(/Скорее всего/),
    ])
    await user.click(options[0] as HTMLElement)
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxInsurance',
      req: { id: I4, year: 2025, insType: 'INSURANCE_TYPE_HAFTPFLICHT' },
    })
  })

  it('adds an insurance by hand in a form drawer', async () => {
    const { calls, transport } = serve(register([]))
    const { user } = renderApp({ path: PATH, transport })
    expect(await screen.findByTestId('tax-ins-empty')).toBeInTheDocument()
    await user.click(screen.getByTestId('tax-ins-add'))
    const form = await screen.findByTestId('tax-ins-form')
    await user.click(within(form).getByRole('button', { name: /Тип/ }))
    await user.click(await screen.findByRole('option', { name: /^Unfall/ }))
    await user.type(within(form).getByRole('textbox', { name: /Название/ }), 'Unfallversicherung')
    await user.type(within(form).getByRole('textbox', { name: /Страховщик/ }), 'HUK-COBURG')
    await user.type(within(form).getByRole('textbox', { name: /Unfall/ }), '50')
    await user.type(within(form).getByRole('textbox', { name: /Сумма за 2025/ }), '96,00')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'createTaxInsurance',
      req: {
        name: 'Unfallversicherung',
        insurer: 'HUK-COBURG',
        insType: 'INSURANCE_TYPE_UNFALL',
        year: 2025,
        policyholderUserId: ME,
        splits: { unfallWorkShare: '0.5000' },
        manualEur: '96.00',
        visibility: 'CREATE_TAX_INSURANCE_REQUEST_VISIBILITY_HOUSEHOLD',
      },
    })
  })

  it('names what an empty insurance form misses, and a share above 100 %, before sending', async () => {
    const { calls, transport } = serve(register([]))
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('tax-ins-add'))
    const form = await screen.findByTestId('tax-ins-form')
    await user.click(within(form).getByRole('button', { name: /Тип/ }))
    await user.click(await screen.findByRole('option', { name: /^Unfall/ }))
    await user.type(within(form).getByRole('textbox', { name: /Unfall/ }), '150')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findAllByText('Заполните поле')).toHaveLength(2)
    expect(within(form).getByText('Доля — число от 0 до 100')).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('sets the Kfz Haftpflicht share in the form and shows the new deductible', async () => {
    const { calls, transport } = serve(register([kfz]))
    const { user } = renderApp({ path: `${PATH}?open=tax_insurance:${I2}`, transport })
    await user.click(await screen.findByTestId('tax-ins-edit'))
    const form = await screen.findByTestId('tax-ins-form')
    await user.type(within(form).getByRole('textbox', { name: /Kfz/ }), '55')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      id: I2,
      year: 2025,
      splits: { kfzHaftpflichtShare: '0.5500' },
    })
    await waitFor(() =>
      expect(screen.getByTestId('tax-ins-deductible')).toHaveTextContent(/297,00\s€/),
    )
  })

  it('deletes an insurance entered by hand only after the dialog', async () => {
    const { calls, transport } = serve(
      register([{ ...haftpflicht, origin: InsuranceOrigin.MANUAL }]),
    )
    const { user } = renderApp({ path: `${PATH}?open=tax_insurance:${I1}`, transport })
    const del = await screen.findByTestId('tax-ins-delete')
    await user.click(del)
    await cancelIn(user, 'Удалить страховку «Privathaftpflicht»?')
    expect(calls).toHaveLength(0)
    await user.click(del)
    await confirmIn(user, 'Удалить страховку «Privathaftpflicht»?', 'Удалить')
    await waitFor(() => expect(calls).toEqual([{ method: 'deleteTaxInsurance', req: { id: I1 } }]))
  })

  it('never makes the editor the policyholder of a policy without one', async () => {
    const { calls, transport } = serve(register([{ ...kfz, policyholderUserId: undefined }]))
    const { user } = renderApp({ path: `${PATH}?edit=${I2}`, transport })
    const form = await screen.findByTestId('tax-ins-form')
    expect(
      within(form).getByRole('button', { name: /Страхователь|Versicherungsnehmer/ }),
    ).toHaveTextContent(/не указан|неизвест/i)
    await user.type(within(form).getByRole('textbox', { name: /Kfz/ }), '60')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      id: I2,
      year: 2025,
      splits: { kfzHaftpflichtShare: '0.6000' },
    })
  })

  it('names the form once when the policy is named after its insurer', async () => {
    const { transport } = serve(register([{ ...kfz, name: 'Beispiel Auto AG' }]))
    renderApp({ path: `${PATH}?edit=${I2}`, transport })
    const form = await screen.findByTestId('tax-ins-form')
    expect(within(form).getByRole('heading', { name: 'Beispiel Auto AG' })).toBeInTheDocument()
  })
})
