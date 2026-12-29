import { useMutation } from '@connectrpc/connect-query'
import {
  CheckCtl,
  DateCtl,
  decimalText,
  MoneyCtl,
  optionalAmount,
  optionalDate,
  optionalDecimal,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  AddUtilityMeterReadingRequestSchema,
  AddUtilityPriceRequestSchema,
  type ContractView,
  CreateUtilityContractRequestSchema,
  type GetUtilitiesResponse,
  Kind,
  NoticeUnit,
  Source,
  SupplyType,
  Unit,
  UpdateUtilityContractRequestSchema,
} from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { messages } from './i18n.ts'
import {
  KINDS,
  kindName,
  type ScanResult,
  todayISO,
  UtilityService,
  unitName,
  useInvalidateUtilities,
} from './queries.ts'
import s from './utilities.module.css'

// ---- a reading ----

interface ReadingValues {
  meterId: string
  readOn: string
  value: string
}

// «Новое показание»: the meter (when the form is not opened from one), the day and the value. A
// value read from a photo comes in filled and is saved as a photo reading once the person checked
// it; a value below the last one is pointed out before it is saved.
export function ReadingForm({
  open,
  data,
  meterId,
  scan,
  initialDay,
  onClose,
}: {
  open: boolean
  data: GetUtilitiesResponse
  meterId?: string | undefined
  // What a meter photo said.
  scan?: ScanResult | undefined
  // The day the reading belongs to (a switch step's boundary).
  initialDay?: string | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const invalidate = useInvalidateUtilities()
  const add = useMutation(UtilityService.method.addUtilityMeterReading)
  const meters = data.meters.flatMap((m) => (m.meter ? [m.meter] : []))
  const f = useObligationForm({
    open,
    deps: [meterId, scan],
    initial: (): ReadingValues => ({
      meterId: meterId ?? scan?.meter_id ?? meters[0]?.id ?? '',
      readOn: initialDay?.slice(0, 10) || todayISO(),
      value: scan?.value ?? '',
    }),
    schema: AddUtilityMeterReadingRequestSchema,
    strip: 'reading',
    toRequest: (v: ReadingValues) => ({
      id: v.meterId,
      reading: {
        readOn: v.readOn,
        value: optionalDecimal(v.value) ?? '',
        // A photo whose digits could not be read leaves a reading typed by hand.
        ...(scan?.readable ? { source: Source.PHOTO } : {}),
      },
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const chosen = f.form.watch('meterId')
  const value = f.form.watch('value')
  const last = data.meters.find((m) => m.meter?.id === chosen)?.readings.at(-1)
  const typed = optionalDecimal(value)
  const lower = last && typed && /^\d/.test(typed) && Number(typed) < Number(last.value)
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={scan ? t('scan.title') : t('readings.title')}
      icon={scan ? 'camera' : 'bolt'}
      title={t('reading.new')}
      onSubmit={f.save}
      submitLabel={t('scan.confirm')}
      submitting={f.submitting}
      error={f.error}
      testId="utl-reading-form"
    >
      {scan && !scan.readable && <p className={s.muted}>{t('scan.unreadable')}</p>}
      {scan?.meter_number && (
        <p className={s.muted}>{t('scan.meter', { number: scan.meter_number })}</p>
      )}
      {scan && !scan.meter_id && <p className={s.muted}>{t('scan.noMatch')}</p>}
      {!meterId && (
        <SelectCtl
          control={control}
          errors={f.errors}
          name="meterId"
          label={t('form.meterPick')}
          options={meters.map((m) => ({
            id: m.id,
            label: `${t(`kind.${kindName(m.kind)}`)} · ${m.meterNumber || t('meter.noNumber')}`,
          }))}
        />
      )}
      {last && (
        <p className={s.muted}>
          {t('reading.last', {
            value: fmt.number(Number(last.value)),
            date: fmt.date(last.readOn),
          })}
        </p>
      )}
      <FormRow>
        <TextCtl
          control={control}
          errors={f.errors}
          name="value"
          label={t('readings.value')}
          inputMode="decimal"
          mono
          testId="utl-reading-value"
        />
        <DateCtl
          control={control}
          errors={f.errors}
          name="readOn"
          label={t('readings.date')}
          max={todayISO()}
        />
      </FormRow>
      {lower && (
        <p className={s.warn} role="alert">
          {t('scan.lower', { value: fmt.number(Number(last.value)) })}
        </p>
      )}
    </FormDrawer>
  )
}

// ---- a price ----

interface PriceValues {
  validFrom: string
  unitPriceCt: string
  basePriceMonth: string
}

// «Новая цена»: from which day the Arbeitspreis and the Grundpreis change.
export function PriceForm({
  open,
  contract,
  onClose,
}: {
  open: boolean
  contract: ContractView
  onClose: () => void
}) {
  const t = useT(messages)
  const invalidate = useInvalidateUtilities()
  const add = useMutation(UtilityService.method.addUtilityPrice)
  const id = contract.contract?.id ?? ''
  const f = useObligationForm({
    open,
    deps: [id],
    initial: (): PriceValues => ({ validFrom: todayISO(), unitPriceCt: '', basePriceMonth: '' }),
    schema: AddUtilityPriceRequestSchema,
    toRequest: (v: PriceValues) => ({
      id,
      validFrom: v.validFrom,
      unitPriceCt: optionalDecimal(v.unitPriceCt),
      basePriceMonth: optionalAmount(v.basePriceMonth),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={contract.contract?.provider ?? t('form.titleEdit')}
      icon="percent"
      title={t('card.addPrice')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      testId="utl-price-form"
    >
      <DateCtl control={control} errors={f.errors} name="validFrom" label={t('price.from')} />
      <FormRow>
        <TextCtl
          control={control}
          errors={f.errors}
          name="unitPriceCt"
          label={t('form.price', {
            unit: t(`unit.${unitName(contract.contract?.unit ?? Unit.KWH)}`),
          })}
          inputMode="decimal"
          optional
        />
        <MoneyCtl
          control={control}
          errors={f.errors}
          name="basePriceMonth"
          label={t('price.base')}
          optional
        />
      </FormRow>
    </FormDrawer>
  )
}

// ---- a contract ----

interface ContractValues {
  kind: Kind
  provider: string
  payee: string
  customerNumber: string
  meterNumber: string
  contractNumber: string
  meterId: string
  unit: Unit
  conversion: string
  unitPriceCt: string
  basePriceYear: string
  abschlag: string
  periodStart: string
  priceGuaranteeUntil: string
  supplyType: SupplyType
  supplyFrom: string
  supplyTo: string
  minTermUntil: string
  noticeValue: string
  noticeUnit: NoticeUnit
  bonus: string
  bonusMonths: string
  reminders: boolean
  shared: boolean
  notes: string
}

const NEW_METER = 'new'

// «Новый договор» / «Изменить договор»: the supplier and the meter, the tariff and the Abschlag,
// the supply period, the term and the bonus. An edit sends every field the contract has (the
// server replaces them), the ones the form does not show as they were.
export function ContractForm({
  open,
  data,
  view,
  onClose,
}: {
  open: boolean
  data: GetUtilitiesResponse
  view?: ContractView | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateUtilities()
  const create = useMutation(UtilityService.method.createUtilityContract)
  const update = useMutation(UtilityService.method.updateUtilityContract)
  const c = view?.contract
  const dec = (v: string | undefined) => decimalText(v, locale)
  const initial = (): ContractValues => ({
    kind: c?.kind ?? Kind.ELECTRICITY,
    provider: c?.provider ?? '',
    payee: c?.payee ?? '',
    customerNumber: c?.customerNumber ?? '',
    meterNumber: c?.meterNumber ?? '',
    contractNumber: c?.contractNumber ?? '',
    meterId: c?.meterId || NEW_METER,
    unit: c?.unit || Unit.KWH,
    conversion: dec(c?.conversion),
    unitPriceCt: dec(c?.unitPriceCt),
    basePriceYear: dec(c?.basePriceYear?.amount),
    abschlag: dec(c?.abschlag?.amount),
    periodStart: c?.periodStart ?? '',
    priceGuaranteeUntil: c?.priceGuaranteeUntil ?? '',
    supplyType: c?.supplyType || SupplyType.NORMAL,
    supplyFrom: c?.supplyFrom ?? '',
    supplyTo: c?.supplyTo ?? '',
    minTermUntil: c?.minTermUntil ?? '',
    noticeValue: c?.notice?.value !== undefined ? String(c.notice.value) : '',
    noticeUnit: c?.notice?.unit ?? NoticeUnit.MONTH,
    bonus: dec(c?.bonus?.amount?.amount),
    bonusMonths: c?.bonus?.conditionMonths !== undefined ? String(c.bonus.conditionMonths) : '',
    reminders: c?.reminders ?? true,
    shared: c?.shared ?? true,
    notes: c?.notes ?? '',
  })
  const fields = (v: ContractValues) => {
    const nv = Number.parseInt(v.noticeValue, 10)
    const bonus = optionalAmount(v.bonus)
    const months = Number.parseInt(v.bonusMonths, 10)
    return {
      kind: v.kind,
      provider: v.provider.trim(),
      payee: v.payee.trim(),
      customerNumber: v.customerNumber.trim(),
      meterNumber: v.meterNumber.trim(),
      contractNumber: v.contractNumber.trim(),
      unit: v.unit,
      conversion:
        v.kind === Kind.GAS && v.unit === Unit.M3 ? optionalDecimal(v.conversion) : undefined,
      unitPriceCt: optionalDecimal(v.unitPriceCt),
      basePriceYear: optionalAmount(v.basePriceYear),
      abschlag: optionalAmount(v.abschlag),
      periodStart: optionalDate(v.periodStart),
      priceGuaranteeUntil: optionalDate(v.priceGuaranteeUntil),
      subscriptionId: c?.subscriptionId,
      reminders: v.reminders,
      notes: v.notes,
      ...(c && !c.mine ? {} : { shared: v.shared }),
      meterId: v.meterId === NEW_METER ? undefined : v.meterId,
      supplyType: v.supplyType,
      supplyFrom: optionalDate(v.supplyFrom),
      supplyTo: optionalDate(v.supplyTo),
      confirmedOn: c?.confirmedOn,
      withdrawnOn: c?.withdrawnOn,
      minTermUntil: optionalDate(v.minTermUntil),
      priceGuaranteeScope: c?.priceGuaranteeScope,
      notice: Number.isFinite(nv)
        ? { value: nv, unit: v.noticeUnit, monthEnd: c?.notice?.monthEnd ?? false, anytime: false }
        : { monthEnd: false, anytime: c?.notice?.anytime ?? false },
      ...(bonus
        ? {
            bonus: {
              amount: bonus,
              kind: c?.bonus?.kind,
              conditionMonths: Number.isFinite(months) ? months : undefined,
              dueOn: c?.bonus?.dueOn,
              paidOn: c?.bonus?.paidOn,
            },
          }
        : {}),
      ...(c?.finalBill?.on || c?.finalBill?.balance
        ? {
            finalBill: {
              documentId: c.finalBill.documentId,
              on: c.finalBill.on,
              balance: c.finalBill.balance?.amount,
            },
          }
        : {}),
    }
  }
  const f = useObligationForm({
    open,
    deps: [c?.id],
    initial,
    schema: c ? UpdateUtilityContractRequestSchema : CreateUtilityContractRequestSchema,
    strip: 'contract',
    toRequest: (v: ContractValues) =>
      c ? { id: c.id, contract: fields(v) } : { contract: fields(v) },
    send: async (req) => {
      if (c) await update.mutateAsync(req as never)
      else await create.mutateAsync(req as never)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const e = f.errors
  const kind = f.form.watch('kind')
  const unit = f.form.watch('unit')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('nav.title')}
      icon="bolt"
      title={c ? `${t(`kind.${kindName(c.kind)}`)} · ${c.provider}` : t('form.titleNew')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      width={560}
      testId="utl-form"
    >
      <FormRow>
        <SelectCtl
          control={control}
          errors={e}
          name="kind"
          label={t('form.kind')}
          options={KINDS.map((k) => ({ id: k, label: t(`kind.${kindName(k)}`) }))}
        />
        <TextCtl control={control} errors={e} name="provider" label={t('form.provider')} />
      </FormRow>
      <FormRow>
        <SelectCtl
          control={control}
          errors={e}
          name="supplyType"
          label={t('form.supplyType')}
          options={[SupplyType.NORMAL, SupplyType.BASIC_SUPPLY, SupplyType.SUBSTITUTE_SUPPLY].map(
            (x) => ({
              id: x,
              label: t(
                `form.supply.${x === SupplyType.BASIC_SUPPLY ? 'basic_supply' : x === SupplyType.SUBSTITUTE_SUPPLY ? 'substitute_supply' : 'normal'}`,
              ),
            }),
          )}
        />
        <SelectCtl
          control={control}
          errors={e}
          name="meterId"
          label={t('form.meterPick')}
          options={[
            { id: NEW_METER, label: t('form.meterNew') },
            ...data.meters
              .filter((m) => m.meter?.kind === kind)
              .map((m) => ({
                id: m.meter?.id ?? '',
                label: m.meter?.meterNumber || t('meter.noNumber'),
              })),
          ]}
        />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={e}
          name="meterNumber"
          label={t('form.meter')}
          optional
          mono
        />
        <SelectCtl
          control={control}
          errors={e}
          name="unit"
          label={t('form.unit')}
          options={[
            { id: Unit.KWH, label: t('unit.kwh') },
            { id: Unit.M3, label: t('unit.m3') },
          ]}
        />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={e}
          name="customerNumber"
          label={t('form.customer')}
          optional
        />
        <TextCtl
          control={control}
          errors={e}
          name="contractNumber"
          label={t('form.contractNumber')}
          optional
        />
      </FormRow>
      <TextCtl control={control} errors={e} name="payee" label={t('form.payee')} optional />
      <fieldset className={s.fieldset}>
        <legend>{t('form.tariff')}</legend>
        <FormRow>
          <TextCtl
            control={control}
            errors={e}
            name="unitPriceCt"
            label={t('form.price', { unit: t(`unit.${kind === Kind.WATER ? 'm3' : 'kwh'}`) })}
            inputMode="decimal"
            optional
          />
          <MoneyCtl
            control={control}
            errors={e}
            name="basePriceYear"
            label={t('form.base')}
            optional
          />
        </FormRow>
        <FormRow>
          <MoneyCtl
            control={control}
            errors={e}
            name="abschlag"
            label={t('form.abschlag')}
            optional
          />
          {kind === Kind.GAS && unit === Unit.M3 && (
            <TextCtl
              control={control}
              errors={e}
              name="conversion"
              label={t('form.conversion')}
              inputMode="decimal"
              optional
            />
          )}
        </FormRow>
        <FormRow>
          <DateCtl
            control={control}
            errors={e}
            name="periodStart"
            label={t('form.period')}
            optional
          />
          <DateCtl
            control={control}
            errors={e}
            name="priceGuaranteeUntil"
            label={t('form.guarantee')}
            optional
          />
        </FormRow>
      </fieldset>
      <fieldset className={s.fieldset}>
        <legend>{t('form.term')}</legend>
        <FormRow>
          <DateCtl
            control={control}
            errors={e}
            name="supplyFrom"
            label={t('form.supplyFrom')}
            optional
          />
          <DateCtl
            control={control}
            errors={e}
            name="supplyTo"
            label={t('form.supplyTo')}
            optional
          />
        </FormRow>
        <FormRow>
          <DateCtl
            control={control}
            errors={e}
            name="minTermUntil"
            label={t('form.minTerm')}
            optional
          />
          <TextCtl
            control={control}
            errors={e}
            name="noticeValue"
            label={t('form.noticeValue')}
            inputMode="numeric"
            optional
          />
          <SelectCtl
            control={control}
            errors={e}
            name="noticeUnit"
            label={t('form.noticeUnit')}
            options={[NoticeUnit.DAY, NoticeUnit.WEEK, NoticeUnit.MONTH].map((u) => ({
              id: u,
              label: t(
                `form.unit.${u === NoticeUnit.DAY ? 'day' : u === NoticeUnit.WEEK ? 'week' : 'month'}`,
              ),
            }))}
          />
        </FormRow>
        <FormRow>
          <MoneyCtl control={control} errors={e} name="bonus" label={t('form.bonus')} optional />
          <TextCtl
            control={control}
            errors={e}
            name="bonusMonths"
            label={t('form.bonusMonths')}
            inputMode="numeric"
            optional
          />
        </FormRow>
      </fieldset>
      <CheckCtl control={control} name="reminders" label={t('form.reminders')} />
      {(!c || c.mine) && <CheckCtl control={control} name="shared" label={t('form.shared')} />}
      <TextCtl
        control={control}
        errors={e}
        name="notes"
        label={t('form.notes')}
        multiline
        maxLength={1000}
        optional
      />
    </FormDrawer>
  )
}
