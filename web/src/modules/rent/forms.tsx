import { useMutation } from '@connectrpc/connect-query'
import { useFieldArray } from 'react-hook-form'
import {
  CheckCtl,
  DateCtl,
  decimalText,
  MoneyCtl,
  optionalAmount,
  optionalDate,
  optionalDecimal,
  optionalSigned,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  AddIncreaseRequestRequestSchema,
  AddStepRequestSchema,
  Category,
  City,
  CreateLeaseRequestSchema,
  CreateStatementRequestSchema,
  HeatingMode,
  type Lease,
  RentKind,
  type Statement,
  type Step,
  TriState,
  UpdateLeaseRequestSchema,
  UpdateStatementRequestSchema,
  UpdateStepRequestSchema,
} from '../../gen/lifeholder/rent/v1/rent_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, IconButton } from '../../ui/kit/Button.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { messages } from './i18n.ts'
import {
  categoryName,
  leaseName,
  RentService,
  rentKindName,
  STEP_KINDS,
  type StepKind,
  todayISO,
  useInvalidateRent,
} from './queries.ts'
import s from './rent.module.css'

const CATEGORIES = Object.values(Category).filter(
  (c): c is Category => typeof c === 'number' && c !== Category.UNSPECIFIED,
)

// ---- the tenancy ----

interface LeaseValues {
  title: string
  landlord: string
  landlordAddress: string
  landlordIban: string
  tenantNames: string
  propertyAddress: string
  city: City
  rentKind: RentKind
  startOn: string
  endOn: string
  areaM2: string
  startRent: string
  prepayOperating: string
  prepayHeating: string
  msEdition: string
  msField: string
  msLower: string
  msMid: string
  msUpper: string
  msOwn: string
  startRef: string
  prevRent: string
  newBuild: boolean
  modernised: boolean
  indexBaseMonth: string
  indexBaseValue: string
  note: string
  isShared: boolean
}

// What a new tenancy starts from: empty, or the payee of rent payments without a tenancy.
export interface LeaseSeed {
  title?: string
  landlord?: string
  landlordIban?: string
  isShared?: boolean
}

// «Новая аренда» / «Договор аренды»: the tenancy, its Mietspiegel values and the facts the
// Mietpreisbremse and Indexmiete checks need, in one FormDrawer. An edit sends every field (the
// server replaces the tenancy's fields with the request's).
export function LeaseForm({
  open,
  lease,
  seed,
  onClose,
}: {
  open: boolean
  lease?: Lease | undefined
  seed?: LeaseSeed | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateRent()
  const create = useMutation(RentService.method.createLease)
  const update = useMutation(RentService.method.updateLease)
  const dec = (v: string | undefined) => decimalText(v, locale)
  const initial = (): LeaseValues => {
    const l = lease
    const ms = l?.mietspiegel
    return {
      title: l?.title ?? seed?.title ?? '',
      landlord: l?.landlord ?? seed?.landlord ?? '',
      landlordAddress: l?.landlordAddress ?? '',
      landlordIban: l?.landlordIban ?? seed?.landlordIban ?? '',
      tenantNames: l?.tenantNames ?? '',
      propertyAddress: l?.propertyAddress ?? '',
      city: l?.city || City.BERLIN,
      rentKind: l?.rentKind || RentKind.STANDARD,
      startOn: l?.startOn ?? '',
      endOn: l?.endOn ?? '',
      areaM2: dec(l?.areaM2),
      startRent: '',
      prepayOperating: dec(l?.prepayOperating?.amount),
      prepayHeating: dec(l?.prepayHeating?.amount),
      msEdition: ms?.edition ?? '',
      msField: ms?.field ?? '',
      msLower: dec(ms?.lower),
      msMid: dec(ms?.mid),
      msUpper: dec(ms?.upper),
      msOwn: dec(ms?.own),
      startRef: dec(l?.startRef),
      prevRent: dec(l?.prevRent?.amount),
      newBuild: l?.newBuild ?? false,
      modernised: l?.modernised ?? false,
      indexBaseMonth: l?.indexBaseMonth ?? '',
      indexBaseValue: dec(l?.indexBaseValue),
      note: l?.note ?? '',
      isShared: l ? l.isShared : (seed?.isShared ?? true),
    }
  }
  const fields = (v: LeaseValues) => ({
    title: v.title.trim(),
    landlord: v.landlord.trim(),
    landlordAddress: v.landlordAddress.trim(),
    landlordIban: v.landlordIban.replace(/\s+/g, '').toUpperCase(),
    tenantNames: v.tenantNames.trim(),
    propertyAddress: v.propertyAddress.trim(),
    city: v.city,
    rentKind: v.rentKind,
    startOn: optionalDate(v.startOn),
    endOn: optionalDate(v.endOn),
    areaM2: optionalDecimal(v.areaM2),
    prepayOperating: optionalAmount(v.prepayOperating),
    prepayHeating: optionalAmount(v.prepayHeating),
    mietspiegel: {
      edition: v.msEdition.trim(),
      field: v.msField.trim(),
      lower: optionalDecimal(v.msLower),
      mid: optionalDecimal(v.msMid),
      upper: optionalDecimal(v.msUpper),
      own: optionalDecimal(v.msOwn),
    },
    startRef: optionalDecimal(v.startRef),
    prevRent: optionalAmount(v.prevRent),
    newBuild: v.newBuild,
    modernised: v.modernised,
    indexBaseMonth: v.rentKind === RentKind.INDEX ? optionalDate(v.indexBaseMonth) : undefined,
    indexBaseValue: v.rentKind === RentKind.INDEX ? optionalDecimal(v.indexBaseValue) : undefined,
    note: v.note,
    // Not edited here, but the server replaces every field: the links to the register's contract
    // and to the lease document go back as they are.
    contractId: lease?.contractId,
    documentId: lease?.documentId,
    ...(lease && !lease.isMine ? {} : { isShared: v.isShared }),
  })
  const f = useObligationForm({
    open,
    deps: [lease?.id],
    initial,
    schema: lease ? UpdateLeaseRequestSchema : CreateLeaseRequestSchema,
    strip: 'lease',
    toRequest: (v: LeaseValues) =>
      lease
        ? { id: lease.id, lease: fields(v) }
        : { lease: { ...fields(v), startRent: optionalAmount(v.startRent) } },
    send: async (req) => {
      if (lease) await update.mutateAsync(req as never)
      else await create.mutateAsync(req as never)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const e = f.errors
  const kind = f.form.watch('rentKind')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('nav.title')}
      icon="home"
      title={lease ? leaseName(lease, t('form.titleEdit')) : t('form.titleNew')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      width={560}
      testId="rent-form"
    >
      <TextCtl control={control} errors={e} name="title" label={t('form.title')} maxLength={200} />
      <FormRow>
        <TextCtl control={control} errors={e} name="landlord" label={t('form.landlord')} />
        <TextCtl control={control} errors={e} name="landlordIban" label={t('form.iban')} mono />
      </FormRow>
      <TextCtl
        control={control}
        errors={e}
        name="landlordAddress"
        label={t('form.landlordAddress')}
        optional
      />
      <TextCtl control={control} errors={e} name="propertyAddress" label={t('form.property')} />
      <TextCtl control={control} errors={e} name="tenantNames" label={t('form.tenants')} optional />
      <FormRow>
        <SelectCtl
          control={control}
          errors={e}
          name="city"
          label={t('form.city')}
          options={[
            { id: City.BERLIN, label: t('city.berlin') },
            { id: City.OTHER, label: t('city.other') },
          ]}
        />
        <SelectCtl
          control={control}
          errors={e}
          name="rentKind"
          label={t('form.kind')}
          options={[RentKind.STANDARD, RentKind.INDEX, RentKind.STAFFEL].map((k) => ({
            id: k,
            label: t(`kind.${rentKindName(k)}`),
          }))}
        />
      </FormRow>
      <FormRow>
        <DateCtl control={control} errors={e} name="startOn" label={t('form.start')} optional />
        <DateCtl control={control} errors={e} name="endOn" label={t('form.end')} optional />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={e}
          name="areaM2"
          label={t('form.area')}
          inputMode="decimal"
          optional
        />
        {!lease && (
          <MoneyCtl
            control={control}
            errors={e}
            name="startRent"
            label={t('form.startRent')}
            optional
          />
        )}
      </FormRow>
      <FormRow>
        <MoneyCtl
          control={control}
          errors={e}
          name="prepayOperating"
          label={t('form.prepayOperating')}
          optional
        />
        <MoneyCtl
          control={control}
          errors={e}
          name="prepayHeating"
          label={t('form.prepayHeating')}
          optional
        />
      </FormRow>
      <fieldset className={s.fieldset}>
        <legend>{t('form.ms')}</legend>
        <p className={s.muted}>{t('form.msHint')}</p>
        <FormRow>
          <TextCtl control={control} errors={e} name="msEdition" label={t('form.msEdition')} />
          <TextCtl control={control} errors={e} name="msField" label={t('form.msField')} />
        </FormRow>
        <FormRow>
          {(['msLower', 'msMid', 'msUpper', 'msOwn'] as const).map((k) => (
            <TextCtl
              key={k}
              control={control}
              errors={e}
              name={k}
              label={t(`form.${k}`)}
              inputMode="decimal"
            />
          ))}
        </FormRow>
      </fieldset>
      <fieldset className={s.fieldset}>
        <legend>{t('form.mpb')}</legend>
        <FormRow>
          <TextCtl
            control={control}
            errors={e}
            name="startRef"
            label={t('form.startRef')}
            inputMode="decimal"
            optional
          />
          <MoneyCtl
            control={control}
            errors={e}
            name="prevRent"
            label={t('form.prevRent')}
            optional
          />
        </FormRow>
        <CheckCtl control={control} name="newBuild" label={t('form.newBuild')} />
        <CheckCtl control={control} name="modernised" label={t('form.modernised')} />
      </fieldset>
      {kind === RentKind.INDEX && (
        <fieldset className={s.fieldset}>
          <legend>{t('form.index')}</legend>
          <FormRow>
            <DateCtl
              control={control}
              errors={e}
              name="indexBaseMonth"
              label={t('form.indexMonth')}
              optional
            />
            <TextCtl
              control={control}
              errors={e}
              name="indexBaseValue"
              label={t('form.indexValue')}
              inputMode="decimal"
              optional
            />
          </FormRow>
        </fieldset>
      )}
      <TextCtl
        control={control}
        errors={e}
        name="note"
        label={t('form.note')}
        multiline
        maxLength={2000}
        optional
      />
      {(!lease || lease.isMine) && (
        <CheckCtl control={control} name="isShared" label={t('form.shared')} />
      )}
    </FormDrawer>
  )
}

// ---- a step of the Kaltmiete ----

interface StepValues {
  from: string
  kind: StepKind
  net: string
}

// «Добавить строку» of the Kaltmiete history, or «Разобрать» a step the bank showed: what it was
// (§558, the Betriebskosten advance of §560 …) and the Kaltmiete from then on.
export function StepForm({
  open,
  leaseId,
  step,
  onClose,
}: {
  open: boolean
  leaseId: string
  // A step the bank showed, to name.
  step?: Step | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale, fmt } = useLocale()
  const invalidate = useInvalidateRent()
  const add = useMutation(RentService.method.addStep)
  const update = useMutation(RentService.method.updateStep)
  const f = useObligationForm({
    open,
    deps: [step?.id],
    initial: (): StepValues => ({
      from: step?.from ?? '',
      kind: step && step.kind !== 'unknown' ? (step.kind as StepKind) : '558',
      net: decimalText(step?.net?.amount, locale),
    }),
    schema: step ? UpdateStepRequestSchema : AddStepRequestSchema,
    strip: 'step',
    toRequest: (v: StepValues) => ({
      id: step ? step.id : leaseId,
      step: {
        from: v.from,
        kind: v.kind,
        net: v.kind === '560' ? undefined : optionalAmount(v.net),
        gross: step?.gross?.amount,
      },
    }),
    send: async (req) => {
      if (step) await update.mutateAsync(req as never)
      else await add.mutateAsync(req as never)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const kind = f.form.watch('kind')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('steps.title')}
      icon="trend"
      title={step ? t('step.confirmTitle', { date: fmt.date(step.from) }) : t('steps.add')}
      onSubmit={f.save}
      {...(step ? { submitLabel: t('steps.confirm') } : {})}
      submitting={f.submitting}
      error={f.error}
      testId="rent-step-form"
    >
      {step?.gross && (
        <p className={s.muted}>{t('steps.gross', { amount: fmt.money(step.gross.amount) })}</p>
      )}
      {!step && (
        <DateCtl control={control} errors={f.errors} name="from" label={t('stepform.from')} />
      )}
      <SelectCtl
        control={control}
        errors={f.errors}
        name="kind"
        label={t('stepform.kind')}
        options={STEP_KINDS.map((k) => ({ id: k, label: t(`step.${k}`) }))}
      />
      {kind !== '560' && (
        <MoneyCtl
          control={control}
          errors={f.errors}
          name="net"
          label={t('stepform.net')}
          optional
        />
      )}
    </FormDrawer>
  )
}

// ---- the landlord's letter ----

interface RequestValues {
  kind: '558' | '557b'
  receivedOn: string
  letterDate: string
  requestedRent: string
  requestedFrom: string
  landlordRef: string
  indexOld: string
  indexNew: string
}

// «Записать письмо арендодателя»: a Mieterhöhung (§558) or an index change (§557b), with what the
// checks need (the day it came, the new rent, the Mietspiegel value or the VPI it names).
export function RequestForm({
  open,
  lease,
  onClose,
}: {
  open: boolean
  lease: Lease
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateRent()
  const add = useMutation(RentService.method.addIncreaseRequest)
  const f = useObligationForm({
    open,
    deps: [lease.id],
    initial: (): RequestValues => ({
      kind: lease.rentKind === RentKind.INDEX ? '557b' : '558',
      receivedOn: todayISO(),
      letterDate: '',
      requestedRent: '',
      requestedFrom: '',
      landlordRef: '',
      indexOld: decimalText(lease.indexBaseValue, locale),
      indexNew: '',
    }),
    schema: AddIncreaseRequestRequestSchema,
    strip: 'request',
    toRequest: (v: RequestValues) => ({
      id: lease.id,
      request: {
        kind: v.kind,
        receivedOn: v.receivedOn,
        letterDate: optionalDate(v.letterDate),
        requestedRent: optionalAmount(v.requestedRent) ?? '',
        requestedFrom: optionalDate(v.requestedFrom),
        landlordRef: v.kind === '558' ? optionalDecimal(v.landlordRef) : undefined,
        indexOld: v.kind === '557b' ? optionalDecimal(v.indexOld) : undefined,
        indexNew: v.kind === '557b' ? optionalDecimal(v.indexNew) : undefined,
      },
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const e = f.errors
  const kind = f.form.watch('kind')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('req.title')}
      icon="mail"
      title={t('req.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      testId="rent-req-form"
    >
      <SelectCtl
        control={control}
        errors={e}
        name="kind"
        label={t('reqform.kind')}
        options={[
          { id: '558', label: t('req.kind.558') },
          { id: '557b', label: t('req.kind.557b') },
        ]}
      />
      <FormRow>
        <DateCtl control={control} errors={e} name="receivedOn" label={t('reqform.received')} />
        <DateCtl
          control={control}
          errors={e}
          name="letterDate"
          label={t('reqform.letterDate')}
          optional
        />
      </FormRow>
      <FormRow>
        <MoneyCtl
          control={control}
          errors={e}
          name="requestedRent"
          label={t('reqform.requested')}
        />
        <DateCtl
          control={control}
          errors={e}
          name="requestedFrom"
          label={t('reqform.from')}
          optional
        />
      </FormRow>
      {kind === '558' ? (
        <TextCtl
          control={control}
          errors={e}
          name="landlordRef"
          label={t('reqform.landlordRef')}
          inputMode="decimal"
          optional
        />
      ) : (
        <FormRow>
          <TextCtl
            control={control}
            errors={e}
            name="indexOld"
            label={t('reqform.indexOld')}
            inputMode="decimal"
            optional
          />
          <TextCtl
            control={control}
            errors={e}
            name="indexNew"
            label={t('reqform.indexNew')}
            inputMode="decimal"
            optional
          />
        </FormRow>
      )}
    </FormDrawer>
  )
}

// ---- a Nebenkosten statement ----

interface LineValues {
  cat: Category
  label: string
  amount: string
}

interface StatementValues {
  title: string
  leaseId: string
  periodFrom: string
  periodTo: string
  receivedOn: string
  areaM2: string
  balance: string
  advances: string
  heatingMode: HeatingMode
  remoteReadable: TriState
  monthlyInfo: TriState
  lines: LineValues[]
}

const NO_LEASE = 'none'

// «Добавить расчёт» / «Изменить»: the statement's head (period, the Nachzahlung or Guthaben, the
// advances), how the heating is billed, and its lines. Lines are sent only when they changed, so
// the lines read from a scan keep updating until a person edits them.
export function StatementForm({
  open,
  statement,
  leases,
  onClose,
}: {
  open: boolean
  statement?: Statement | undefined
  leases: readonly Lease[]
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const invalidate = useInvalidateRent()
  const create = useMutation(RentService.method.createStatement)
  const update = useMutation(RentService.method.updateStatement)
  const st = statement
  const lineValues = (): LineValues[] =>
    st?.lines.map((l) => ({
      cat: l.cat,
      label: l.label,
      amount: decimalText(l.amount?.amount, locale),
    })) ?? [{ cat: Category.GRUNDSTEUER, label: '', amount: '' }]
  const initial = (): StatementValues => ({
    title: st?.title ?? '',
    leaseId: st?.leaseId ?? (leases.length === 1 ? (leases[0]?.id ?? NO_LEASE) : NO_LEASE),
    periodFrom: st?.periodFrom ?? '',
    periodTo: st?.periodTo ?? '',
    receivedOn: st?.receivedOn ?? '',
    areaM2: decimalText(st?.areaM2, locale),
    balance: decimalText(st?.balance?.amount, locale),
    advances: decimalText(st?.advances?.amount, locale),
    heatingMode: st?.heatingMode || HeatingMode.UNKNOWN,
    remoteReadable: st?.remoteReadable || TriState.UNKNOWN,
    monthlyInfo: st?.monthlyInfo || TriState.UNKNOWN,
    lines: lineValues(),
  })
  const lines = (v: StatementValues) =>
    v.lines
      .filter((l) => l.amount.trim() !== '')
      .map((l) => ({ cat: l.cat, label: l.label.trim(), amount: optionalSigned(l.amount) ?? '' }))
  const toRequest = (v: StatementValues) => {
    const changed = !st || JSON.stringify(v.lines) !== JSON.stringify(lineValues())
    const statement = {
      title: v.title.trim(),
      leaseId: v.leaseId === NO_LEASE ? undefined : v.leaseId,
      periodFrom: optionalDate(v.periodFrom),
      periodTo: optionalDate(v.periodTo),
      receivedOn: optionalDate(v.receivedOn),
      areaM2: optionalDecimal(v.areaM2),
      balance: optionalSigned(v.balance),
      advances: optionalAmount(v.advances),
      heatingMode: v.heatingMode,
      remoteReadable: v.remoteReadable,
      monthlyInfo: v.monthlyInfo,
      ...(changed ? { lines: lines(v), linesSet: true } : {}),
    }
    return st ? { id: st.id, statement } : { statement }
  }
  const f = useObligationForm({
    open,
    deps: [st?.id],
    initial,
    schema: st ? UpdateStatementRequestSchema : CreateStatementRequestSchema,
    strip: 'statement',
    toRequest,
    send: async (req) => {
      if (st) await update.mutateAsync(req as never)
      else await create.mutateAsync(req as never)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const e = f.errors
  const rows = useFieldArray({ control, name: 'lines' })
  const tri = [TriState.UNKNOWN, TriState.YES, TriState.NO].map((v) => ({
    id: v,
    label: t(`tri.${v === TriState.YES ? 'yes' : v === TriState.NO ? 'no' : 'unknown'}`),
  }))
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('st.title')}
      icon="receipt"
      title={st ? st.title || t('st.title') : t('st.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      error={f.error}
      width={600}
      testId="rent-st-form"
    >
      <TextCtl control={control} errors={e} name="title" label={t('form.title')} maxLength={200} />
      <SelectCtl
        control={control}
        errors={e}
        name="leaseId"
        label={t('st.lease')}
        options={[
          { id: NO_LEASE, label: t('st.noLease') },
          ...leases.map((l) => ({ id: l.id, label: leaseName(l, t('page.title')) })),
        ]}
      />
      <FormRow>
        <DateCtl control={control} errors={e} name="periodFrom" label={t('form.start')} optional />
        <DateCtl control={control} errors={e} name="periodTo" label={t('form.end')} optional />
      </FormRow>
      <FormRow>
        <DateCtl
          control={control}
          errors={e}
          name="receivedOn"
          label={t('reqform.received')}
          optional
        />
        <TextCtl
          control={control}
          errors={e}
          name="areaM2"
          label={t('st.area')}
          inputMode="decimal"
          optional
        />
      </FormRow>
      <FormRow>
        <MoneyCtl
          control={control}
          errors={e}
          name="balance"
          label={t('st.balanceField')}
          description={t('st.balanceHint')}
          signed
          optional
        />
        <MoneyCtl control={control} errors={e} name="advances" label={t('st.advances')} optional />
      </FormRow>
      <SelectCtl
        control={control}
        errors={e}
        name="heatingMode"
        label={t('st.heating')}
        options={[HeatingMode.UNKNOWN, HeatingMode.CONSUMPTION, HeatingMode.FLAT].map((m) => ({
          id: m,
          label: t(
            `heat.${m === HeatingMode.CONSUMPTION ? 'consumption' : m === HeatingMode.FLAT ? 'flat' : 'unknown'}`,
          ),
        }))}
      />
      <FormRow>
        <SelectCtl
          control={control}
          errors={e}
          name="remoteReadable"
          label={t('st.remote')}
          options={tri}
        />
        <SelectCtl
          control={control}
          errors={e}
          name="monthlyInfo"
          label={t('st.monthly')}
          options={tri}
        />
      </FormRow>
      <fieldset className={s.fieldset}>
        <legend>{t('st.lines')}</legend>
        {rows.fields.map((row, i) => (
          <div key={row.id} className={s.line} data-testid="rent-st-line">
            <SelectCtl
              control={control}
              errors={e}
              name={`lines.${i}.cat`}
              label={t('st.colCat')}
              options={CATEGORIES.map((c) => ({ id: c, label: t(`cat.${categoryName(c)}`) }))}
            />
            <TextCtl
              control={control}
              errors={e}
              name={`lines.${i}.label`}
              label={t('st.lineLabel')}
              optional
            />
            <MoneyCtl
              control={control}
              errors={e}
              name={`lines.${i}.amount`}
              label={t('st.colAmount')}
            />
            <IconButton
              label={t('st.removeLine')}
              icon={<Icon name="trash" size={16} />}
              size="sm"
              onPress={() => rows.remove(i)}
            />
          </div>
        ))}
        <span>
          <Button
            size="sm"
            variant="ghost"
            icon={<Icon name="plus" size={16} />}
            onPress={() => rows.append({ cat: Category.UNKNOWN, label: '', amount: '' })}
          >
            {t('st.addLine')}
          </Button>
        </span>
      </fieldset>
    </FormDrawer>
  )
}
