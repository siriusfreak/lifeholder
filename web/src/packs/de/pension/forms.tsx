import { useMutation } from '@connectrpc/connect-query'
import {
  CheckCtl,
  DateCtl,
  decimalText,
  MoneyCtl,
  type ObligationForm,
  optionalAmount,
  optionalDate,
  optionalDecimal,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../../components/obligations/form.tsx'
import {
  AddPensionProductRequestSchema,
  AddPensionStatementRequestSchema,
  type GetPensionOverviewResponse,
  type Product,
  SavePensionProfileRequestSchema,
  type Statement,
  UpdatePensionProductRequestSchema,
  UpdatePensionStatementRequestSchema,
} from '../../../gen/lifeholder/pension/v1/pension_pb.ts'
import { useLocale } from '../../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import type { T } from './PensionPage.tsx'
import {
  FUTURES,
  type FutureName,
  futureName,
  futureOf,
  PensionService,
  PRODUCT_KINDS,
  type ProductKindName,
  productKindName,
  productKindOf,
  STATEMENT_KINDS,
  type StatementKindName,
  statementKindName,
  statementKindOf,
  TargetMode,
  useInvalidatePension,
} from './queries.ts'

// The FormDrawers of «Пенсия» (react-hook-form checked by the request's protovalidate rules, the
// server's violations on their fields): a DRV letter entered or corrected, a product, the settings.
// A field the person clears on a correction goes as "" (the request clears it).

const clearable = (v: string): string => optionalAmount(v) ?? ''
const clearableDecimal = (v: string): string => optionalDecimal(v) ?? ''

interface StatementValues {
  kind: StatementKindName
  issuedOn: string
  entitlement: string
  projected: string
  entgeltpunkte: string
  retirementOn: string
}

function statementValues(st: Statement | undefined, locale: string): StatementValues {
  return {
    kind: statementKindName(st?.kind),
    issuedOn: st?.issuedOn ?? '',
    entitlement: decimalText(st?.entitlement?.amount, locale),
    projected: decimalText(st?.projected?.amount, locale),
    entgeltpunkte: decimalText(st?.entgeltpunkte, locale),
    retirementOn: st?.retirementOn ?? '',
  }
}

// A DRV letter: added by hand (its kind first), or one already there corrected.
export function StatementForm({
  t,
  open,
  initial,
  onClose,
}: {
  t: T
  open: boolean
  initial: Statement | undefined
  onClose: () => void
}) {
  return initial ? (
    <StatementEdit key={initial.id} t={t} open={open} initial={initial} onClose={onClose} />
  ) : (
    <StatementAdd t={t} open={open} onClose={onClose} />
  )
}

function StatementAdd({ t, open, onClose }: { t: T; open: boolean; onClose: () => void }) {
  const { locale } = useLocale()
  const invalidate = useInvalidatePension()
  const add = useMutation(PensionService.method.addPensionStatement)
  const f = useObligationForm({
    open,
    initial: () => statementValues(undefined, locale),
    schema: AddPensionStatementRequestSchema,
    toRequest: (v: StatementValues) => ({
      kind: statementKindOf(v.kind),
      issuedOn: v.issuedOn,
      entitlement: optionalAmount(v.entitlement),
      projected: optionalAmount(v.projected),
      entgeltpunkte: optionalDecimal(v.entgeltpunkte),
      retirementOn: optionalDate(v.retirementOn),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('st.kindLabel')}
      icon="doc"
      title={t('st.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="pension-statement-form"
    >
      <SelectCtl
        control={f.form.control}
        errors={f.errors}
        name="kind"
        label={t('st.kind')}
        options={STATEMENT_KINDS.map((k) => ({ id: k, label: t(`st.kind.${k}`) }))}
      />
      <StatementFields t={t} f={f} />
    </FormDrawer>
  )
}

function StatementEdit({
  t,
  open,
  initial,
  onClose,
}: {
  t: T
  open: boolean
  initial: Statement
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidatePension()
  const update = useMutation(PensionService.method.updatePensionStatement)
  const f = useObligationForm({
    open,
    deps: [initial.id],
    initial: () => statementValues(initial, locale),
    schema: UpdatePensionStatementRequestSchema,
    toRequest: (v: StatementValues) => ({
      id: initial.id,
      issuedOn: v.issuedOn,
      entitlement: clearable(v.entitlement),
      projected: clearable(v.projected),
      entgeltpunkte: clearableDecimal(v.entgeltpunkte),
      retirementOn: optionalDate(v.retirementOn),
    }),
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t(`st.kind.${statementKindName(initial.kind)}`)}
      icon="doc"
      title={t('st.correct')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="pension-statement-form"
    >
      <StatementFields t={t} f={f} />
    </FormDrawer>
  )
}

function StatementFields({ t, f }: { t: T; f: ObligationForm<StatementValues> }) {
  const { control } = f.form
  const err = f.errors
  return (
    <>
      <DateCtl control={control} errors={err} name="issuedOn" label={t('st.issued')} />
      <FormRow>
        <MoneyCtl
          control={control}
          errors={err}
          name="entitlement"
          label={t('st.entitlement')}
          optional
        />
        <MoneyCtl
          control={control}
          errors={err}
          name="projected"
          label={t('st.projected')}
          optional
        />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={err}
          name="entgeltpunkte"
          label={t('st.pointsLong')}
          optional
          inputMode="decimal"
        />
        <DateCtl
          control={control}
          errors={err}
          name="retirementOn"
          label={t('st.retirement')}
          optional
        />
      </FormRow>
    </>
  )
}

interface ProductValues {
  kind: ProductKindName
  name: string
  provider: string
  monthlyContribution: string
  expectedMonthly: string
  capital: string
  asOf: string
}

function productValues(p: Product | undefined, locale: string): ProductValues {
  return {
    kind: p ? productKindName(p.kind) : 'bav',
    name: p?.name ?? '',
    provider: p?.provider ?? '',
    monthlyContribution: decimalText(p?.monthlyContribution?.amount, locale),
    expectedMonthly: decimalText(p?.expectedMonthly?.amount, locale),
    capital: decimalText(p?.capital?.amount, locale),
    asOf: p?.asOf ?? '',
  }
}

// A bAV / Riester / Rürup / private product: added by hand, or one already there changed (the
// pension of its Standmitteilung, the capital).
export function ProductForm({
  t,
  open,
  initial,
  onClose,
}: {
  t: T
  open: boolean
  initial: Product | undefined
  onClose: () => void
}) {
  return initial ? (
    <ProductEdit key={initial.id} t={t} open={open} initial={initial} onClose={onClose} />
  ) : (
    <ProductAdd t={t} open={open} onClose={onClose} />
  )
}

function ProductAdd({ t, open, onClose }: { t: T; open: boolean; onClose: () => void }) {
  const { locale } = useLocale()
  const invalidate = useInvalidatePension()
  const add = useMutation(PensionService.method.addPensionProduct)
  const f = useObligationForm({
    open,
    initial: () => productValues(undefined, locale),
    schema: AddPensionProductRequestSchema,
    toRequest: (v: ProductValues) => ({
      kind: productKindOf(v.kind),
      name: v.name.trim(),
      ...(v.provider.trim() ? { provider: v.provider.trim() } : {}),
      monthlyContribution: optionalAmount(v.monthlyContribution),
      expectedMonthly: optionalAmount(v.expectedMonthly),
      capital: optionalAmount(v.capital),
      asOf: optionalDate(v.asOf),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('pr.kindLabel')}
      icon="hourglass"
      title={t('pr.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="pension-product-form"
    >
      <ProductFields t={t} f={f} />
    </FormDrawer>
  )
}

function ProductEdit({
  t,
  open,
  initial,
  onClose,
}: {
  t: T
  open: boolean
  initial: Product
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidatePension()
  const update = useMutation(PensionService.method.updatePensionProduct)
  const f = useObligationForm({
    open,
    deps: [initial.id],
    initial: () => productValues(initial, locale),
    schema: UpdatePensionProductRequestSchema,
    toRequest: (v: ProductValues) => ({
      id: initial.id,
      kind: productKindOf(v.kind),
      name: v.name.trim(),
      provider: v.provider.trim(),
      monthlyContribution: clearable(v.monthlyContribution),
      expectedMonthly: clearable(v.expectedMonthly),
      capital: clearable(v.capital),
      asOf: optionalDate(v.asOf),
    }),
    send: async (req) => {
      await update.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('pr.kindLabel')}
      icon="hourglass"
      title={initial.name}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="pension-product-form"
    >
      <ProductFields t={t} f={f} />
    </FormDrawer>
  )
}

function ProductFields({ t, f }: { t: T; f: ObligationForm<ProductValues> }) {
  const { control } = f.form
  const err = f.errors
  return (
    <>
      <SelectCtl
        control={control}
        errors={err}
        name="kind"
        label={t('pr.kind')}
        options={PRODUCT_KINDS.map((k) => ({ id: k, label: t(`pr.kind.${k}`) }))}
      />
      <TextCtl control={control} errors={err} name="name" label={t('pr.name')} maxLength={120} />
      <TextCtl
        control={control}
        errors={err}
        name="provider"
        label={t('pr.provider')}
        optional
        maxLength={120}
      />
      <FormRow>
        <MoneyCtl
          control={control}
          errors={err}
          name="monthlyContribution"
          label={t('pr.contribution')}
          optional
        />
        <MoneyCtl
          control={control}
          errors={err}
          name="expectedMonthly"
          label={t('pr.expected')}
          optional
        />
      </FormRow>
      <FormRow>
        <MoneyCtl control={control} errors={err} name="capital" label={t('pr.capital')} optional />
        <DateCtl control={control} errors={err} name="asOf" label={t('pr.asOf')} optional />
      </FormRow>
    </>
  )
}

interface ProfileValues {
  birthDate: string
  retirementOn: string
  targetMode: 'share' | 'amount'
  // Per cent as typed («80»); the request takes the share (0.800).
  targetShare: string
  targetAmount: string
  futureMode: FutureName
  futureEp: string
  // ISO codes as typed («pl, ru»).
  foreignCountries: string
  foreignReported: boolean
  infoReminder: boolean
}

// The share of the net pay in per cent as the request's share with three decimals; what cannot be
// read goes as typed for the pattern rule to name.
function shareOf(pct: string): string {
  const v = optionalDecimal(pct) ?? '80'
  const n = Number(v) / 100
  return /^\d+(\.\d+)?$/.test(v) && Number.isFinite(n) ? n.toFixed(3) : `?${pct}`
}

// «Настройки»: the birth date (for the age-27 rule and the Regelaltersgrenze), an own start, the
// target (a share of the net pay or an amount), where the future points come from, the countries
// worked in before Germany and the Renteninformation reminder.
export function ProfileForm({
  t,
  o,
  open,
  onClose,
}: {
  t: T
  o: GetPensionOverviewResponse
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidatePension()
  const save = useMutation(PensionService.method.savePensionProfile)
  const p = o.profile
  const f = useObligationForm({
    open,
    initial: (): ProfileValues => ({
      birthDate: p?.birthDate ?? '',
      retirementOn: p?.retirementOn ?? '',
      targetMode: p?.targetMode === TargetMode.AMOUNT ? 'amount' : 'share',
      targetShare: decimalText(
        String(Math.round(Number(p?.targetShare ?? '0.8') * 1000) / 10),
        locale,
      ),
      targetAmount: decimalText(p?.targetAmount?.amount, locale),
      futureMode: futureName(p?.futureMode ?? 0),
      futureEp: decimalText(p?.futureEp, locale),
      foreignCountries: (p?.foreignCountries ?? []).join(', '),
      foreignReported: p?.foreignReported ?? false,
      infoReminder: p?.infoReminder ?? true,
    }),
    schema: SavePensionProfileRequestSchema,
    toRequest: (v: ProfileValues) => ({
      birthDate: optionalDate(v.birthDate),
      retirementOn: optionalDate(v.retirementOn),
      targetMode: v.targetMode === 'amount' ? TargetMode.AMOUNT : TargetMode.SHARE,
      targetShare: shareOf(v.targetShare),
      targetAmount: optionalAmount(v.targetAmount),
      futureMode: futureOf(v.futureMode),
      futureEp: optionalDecimal(v.futureEp),
      foreignCountries: v.foreignCountries
        .split(/[\s,;]+/)
        .map((c) => c.trim().toUpperCase())
        .filter(Boolean),
      foreignReported: v.foreignReported,
      infoReminder: v.infoReminder,
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  const target = f.form.watch('targetMode')
  const future = f.form.watch('futureMode')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('page.title')}
      icon="sliders"
      title={t('set.title')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="pension-settings-form"
    >
      <FormRow>
        <DateCtl
          control={control}
          errors={err}
          name="birthDate"
          label={t('set.birth')}
          description={t('set.birthHint')}
          optional
        />
        <DateCtl
          control={control}
          errors={err}
          name="retirementOn"
          label={t('set.retirement')}
          optional
        />
      </FormRow>
      <FormRow>
        <SelectCtl
          control={control}
          errors={err}
          name="targetMode"
          label={t('set.target')}
          options={[
            { id: 'share' as const, label: t('set.target.share') },
            { id: 'amount' as const, label: t('set.target.amount') },
          ]}
        />
        {target === 'share' ? (
          <TextCtl
            control={control}
            errors={err}
            name="targetShare"
            label={t('set.share')}
            inputMode="decimal"
          />
        ) : (
          <MoneyCtl control={control} errors={err} name="targetAmount" label={t('set.amount')} />
        )}
      </FormRow>
      <FormRow>
        <SelectCtl
          control={control}
          errors={err}
          name="futureMode"
          label={t('set.future')}
          options={FUTURES.map((m) => ({ id: m, label: t(`set.future.${m}`) }))}
        />
        {future === 'manual' && (
          <TextCtl
            control={control}
            errors={err}
            name="futureEp"
            label={t('set.futureEp')}
            inputMode="decimal"
          />
        )}
      </FormRow>
      <TextCtl
        control={control}
        errors={err}
        name="foreignCountries"
        label={t('set.countries')}
        description={t('set.countriesHint')}
        optional
      />
      <CheckCtl control={control} name="foreignReported" label={t('set.reported')} />
      <CheckCtl control={control} name="infoReminder" label={t('set.reminder')} />
    </FormDrawer>
  )
}
