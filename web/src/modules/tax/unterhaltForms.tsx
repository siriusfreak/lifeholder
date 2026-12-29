import type { MessageInitShape } from '@bufbuild/protobuf'
import {
  amountOf,
  CheckCtl,
  DateCtl,
  MoneyCtl,
  optionalAmount,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  CreateTaxUnterhaltPaymentRequestSchema,
  CreateTaxUnterhaltRecipientRequestSchema,
  PaymentChannel,
  SetTaxUnterhaltSettingsRequestSchema,
  type SetTaxUnterhaltYearRequestSchema,
  type UnterhaltOverview,
  UnterhaltOverviewNetIncomeSource,
  type UnterhaltRecipient,
  UnterhaltService,
  UpdateTaxUnterhaltRecipientRequestSchema,
} from '../../gen/lifeholder/taxunterhalt/v1/taxunterhalt_pb.ts'
import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { editText, intOf, useTaxMutation } from './expenses.tsx'
import { amt } from './rpc.ts'
import { unterhaltMessages } from './unterhaltI18n.ts'

export type UT = TFunction<MessageKey<typeof unterhaltMessages>>

// The four editors of «Расходы → Unterhalt» as form drawers (PLAN §3 stage 7, in place of the
// inline forms): a new person, a person's data with the year's figures, a payment by hand, and the
// net income with the children for the Opfergrenze.

export const RELATIONS = [
  'parent',
  'grandparent',
  'child',
  'grandchild',
  'parent_in_law',
  'grandparent_in_law',
  'sibling',
  'other',
] as const
const EXEMPTIONS = ['', 'disability', 'illness', 'childcare', 'study', 'care'] as const
const INCOME_KINDS = ['', 'pension', 'wages', 'business', 'other'] as const
export const CHANNELS = ['bank', 'remittance', 'cash', 'ewallet'] as const
export type Channel = (typeof CHANNELS)[number]

export const CHANNEL: Record<Channel, PaymentChannel> = {
  bank: PaymentChannel.BANK,
  remittance: PaymentChannel.REMITTANCE,
  cash: PaymentChannel.CASH,
  ewallet: PaymentChannel.EWALLET,
}

const NONE = '-'
const whole = (text: string) => {
  if (text.trim() === '') return 0
  const n = intOf(text)
  return Number.isNaN(n) ? -1 : n
}

interface NewValues {
  label: string
  relation: string
  country: string
}

export function NewRecipientForm({
  t,
  year,
  open,
  onClose,
}: {
  t: UT
  year: number
  open: boolean
  onClose: () => void
}) {
  const create = useTaxMutation(UnterhaltService.method.createTaxUnterhaltRecipient)
  const f = useObligationForm({
    open,
    initial: (): NewValues => ({ label: '', relation: NONE, country: '' }),
    schema: CreateTaxUnterhaltRecipientRequestSchema,
    toRequest: (
      v: NewValues,
    ): MessageInitShape<typeof CreateTaxUnterhaltRecipientRequestSchema> => ({
      year,
      label: v.label.trim(),
      ...(v.relation !== NONE ? { relation: v.relation } : {}),
      ...(v.country.trim() ? { country: v.country.trim().toUpperCase() } : {}),
    }),
    send: (req) => create.mutateAsync(req),
    onDone: onClose,
    errors: unterhaltMessages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('rcpt.kind')}
      icon="users"
      title={t('rcpt.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('rcpt.addSubmit')}
      error={f.error}
      testId="unterhalt-add-form"
    >
      <TextCtl
        control={control}
        name="label"
        label={t('rcpt.addLabel')}
        errors={f.errors}
        maxLength={120}
        testId="unterhalt-add-label"
      />
      <SelectCtl
        control={control}
        name="relation"
        label={t('f.relation')}
        errors={f.errors}
        optional
        options={[
          { id: NONE, label: t('f.relation.none') },
          ...RELATIONS.map((x) => ({ id: x, label: t(`rel.${x}`) })),
        ]}
      />
      <TextCtl
        control={control}
        name="country"
        label={t('f.country')}
        errors={f.errors}
        maxLength={2}
        optional
      />
    </FormDrawer>
  )
}

interface RecipientValues {
  relation: string
  country: string
  laendergruppe: string
  birthYear: string
  exemption: string
  kindergeld: boolean
  assets: 'unknown' | 'yes' | 'no'
  householdGroup: string
  householdSize: string
  income: string
  incomeKind: string
  kvPv: string
  coPayers: string
}

// A person's data and the year's figures: two requests (the person, then the year), checked
// together before either goes out.
export function RecipientForm({
  t,
  year,
  r,
  open,
  onClose,
}: {
  t: UT
  year: number
  r: UnterhaltRecipient | undefined
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const update = useTaxMutation(UnterhaltService.method.updateTaxUnterhaltRecipient)
  const setYear = useTaxMutation(UnterhaltService.method.setTaxUnterhaltYear)
  // The year's figures as the second request, checked with the first (protoResolver checks the
  // person; the year request's rules are the same patterns).
  const yearOf = (
    v: RecipientValues,
  ): MessageInitShape<typeof SetTaxUnterhaltYearRequestSchema> => ({
    year,
    id: r?.id ?? '',
    income: optionalAmount(v.income) ?? '0',
    incomeKind: v.incomeKind === NONE ? '' : v.incomeKind,
    kvPv: optionalAmount(v.kvPv) ?? '0',
    coPayers: optionalAmount(v.coPayers) ?? '0',
  })
  const f = useObligationForm({
    open,
    deps: [r?.id],
    initial: (): RecipientValues => ({
      relation: r?.relation || NONE,
      country: r?.country ?? '',
      laendergruppe: String(r?.laendergruppe ?? 0),
      birthYear: r?.birthYear ? String(r.birthYear) : '',
      exemption: r?.exemption || NONE,
      kindergeld: r?.kindergeld ?? false,
      assets: r?.assetsOk === undefined ? 'unknown' : r.assetsOk ? 'yes' : 'no',
      householdGroup: r?.householdGroup ?? '',
      householdSize: r?.householdSize ? String(r.householdSize) : '',
      income: editText(amt(r?.year?.income), locale, true),
      incomeKind: r?.year?.incomeKind || NONE,
      kvPv: editText(amt(r?.year?.kvPv), locale, true),
      coPayers: editText(amt(r?.year?.coPayers), locale, true),
    }),
    schema: UpdateTaxUnterhaltRecipientRequestSchema,
    toRequest: (
      v: RecipientValues,
    ): MessageInitShape<typeof UpdateTaxUnterhaltRecipientRequestSchema> => ({
      year,
      id: r?.id ?? '',
      relation: v.relation === NONE ? '' : v.relation,
      country: v.country.trim().toUpperCase(),
      laendergruppe: Number(v.laendergruppe),
      birthYear: whole(v.birthYear),
      exemption: v.exemption === NONE ? '' : v.exemption,
      kindergeld: v.kindergeld,
      householdGroup: v.householdGroup.trim(),
      householdSize: whole(v.householdSize),
      ...(v.assets === 'unknown' ? { clearAssets: true } : { assetsOk: v.assets === 'yes' }),
    }),
    send: async (req) => {
      await update.mutateAsync(req)
      await setYear.mutateAsync(yearOf(f.form.getValues()))
    },
    onDone: onClose,
    errors: unterhaltMessages,
  })
  const { control } = f.form
  const auto = r?.laendergruppeAuto ?? 0
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('rcpt.kind')}
      icon="users"
      title={r?.label ?? t('rcpt.edit')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="unterhalt-rcpt-form"
    >
      <SelectCtl
        control={control}
        name="relation"
        label={t('f.relation')}
        errors={f.errors}
        options={[
          { id: NONE, label: t('f.relation.none') },
          ...RELATIONS.map((x) => ({ id: x, label: t(`rel.${x}`) })),
        ]}
      />
      <TextCtl
        control={control}
        name="country"
        label={t('f.country')}
        errors={f.errors}
        maxLength={2}
      />
      <SelectCtl
        control={control}
        name="laendergruppe"
        label={t('f.lg')}
        errors={f.errors}
        options={[
          { id: '0', label: auto ? t('f.lg.auto', { lg: auto }) : t('f.lg.unknown') },
          ...[1, 2, 3, 4].map((g) => ({
            id: String(g),
            label: `${g} (${['1', '¾', '½', '¼'][g - 1]})`,
          })),
        ]}
      />
      <TextCtl
        control={control}
        name="birthYear"
        label={t('f.birth')}
        errors={f.errors}
        inputMode="numeric"
        maxLength={4}
        optional
      />
      <SelectCtl
        control={control}
        name="exemption"
        label={t('f.exemption')}
        errors={f.errors}
        options={EXEMPTIONS.map((x) => ({ id: x || NONE, label: t(`ex.${x || 'none'}`) }))}
      />
      <SelectCtl
        control={control}
        name="assets"
        label={t('f.assets')}
        errors={f.errors}
        options={[
          { id: 'unknown', label: t('f.assets.unknown') },
          { id: 'yes', label: t('f.assets.yes') },
          { id: 'no', label: t('f.assets.no') },
        ]}
      />
      <CheckCtl control={control} name="kindergeld" label={t('f.kindergeld')} />
      <TextCtl
        control={control}
        name="householdGroup"
        label={t('f.group')}
        errors={f.errors}
        maxLength={60}
        optional
      />
      <TextCtl
        control={control}
        name="householdSize"
        label={t('f.size')}
        errors={f.errors}
        inputMode="numeric"
        optional
      />
      <MoneyCtl control={control} name="income" label={t('f.income')} errors={f.errors} optional />
      <SelectCtl
        control={control}
        name="incomeKind"
        label={t('f.incomeKind')}
        errors={f.errors}
        options={INCOME_KINDS.map((x) => ({ id: x || NONE, label: t(`inc.${x || 'none'}`) }))}
      />
      <MoneyCtl control={control} name="kvPv" label={t('f.kvpv')} errors={f.errors} optional />
      <MoneyCtl
        control={control}
        name="coPayers"
        label={t('f.copayers')}
        errors={f.errors}
        optional
      />
    </FormDrawer>
  )
}

interface PaymentValues {
  date: string
  amount: string
  channel: Channel
}

export function PaymentForm({
  t,
  year,
  r,
  open,
  onClose,
}: {
  t: UT
  year: number
  r: UnterhaltRecipient | undefined
  open: boolean
  onClose: () => void
}) {
  const create = useTaxMutation(UnterhaltService.method.createTaxUnterhaltPayment)
  const f = useObligationForm({
    open,
    deps: [r?.id],
    initial: (): PaymentValues => ({ date: `${year}-01-01`, amount: '', channel: 'bank' }),
    schema: CreateTaxUnterhaltPaymentRequestSchema,
    toRequest: (
      v: PaymentValues,
    ): MessageInitShape<typeof CreateTaxUnterhaltPaymentRequestSchema> => ({
      year,
      recipientId: r?.id ?? '',
      bookingDate: v.date,
      amount: amountOf(v.amount),
      channel: CHANNEL[v.channel],
    }),
    send: (req) => create.mutateAsync(req),
    onDone: onClose,
    errors: unterhaltMessages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={r?.label ?? t('rcpt.kind')}
      icon="cash"
      title={t('pay.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('pay.addSubmit')}
      error={f.error}
      testId="unterhalt-pay-form"
    >
      <DateCtl
        control={control}
        name="date"
        label={t('pay.date')}
        errors={f.errors}
        max={`${year}-12-31`}
      />
      <MoneyCtl control={control} name="amount" label={t('pay.amount')} errors={f.errors} />
      <SelectCtl
        control={control}
        name="channel"
        label={t('pay.channel')}
        errors={f.errors}
        options={CHANNELS.map((c) => ({ id: c, label: t(`ch.${c}`) }))}
      />
    </FormDrawer>
  )
}

interface SettingsValues {
  net: string
  children: string
}

// The net income the Opfergrenze is a share of (empty: the wages') and the children.
export function SettingsForm({
  t,
  year,
  ov,
  open,
  onClose,
}: {
  t: UT
  year: number
  ov: UnterhaltOverview
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const set = useTaxMutation(UnterhaltService.method.setTaxUnterhaltSettings)
  const source = ov.netIncomeSource
  const f = useObligationForm({
    open,
    initial: (): SettingsValues => ({
      net:
        ov.netIncomeSource === UnterhaltOverviewNetIncomeSource.MANUAL
          ? editText(amt(ov.netIncome), locale)
          : '',
      children: String(ov.children),
    }),
    schema: SetTaxUnterhaltSettingsRequestSchema,
    toRequest: (
      v: SettingsValues,
    ): MessageInitShape<typeof SetTaxUnterhaltSettingsRequestSchema> => {
      const net = optionalAmount(v.net)
      return { year, children: whole(v.children), ...(net ? { netIncome: net } : {}) }
    },
    send: (req) => set.mutateAsync(req),
    onDone: onClose,
    errors: unterhaltMessages,
  })
  const { control } = f.form
  const sourceKey =
    source === UnterhaltOverviewNetIncomeSource.MANUAL
      ? 'net.source.manual'
      : source === UnterhaltOverviewNetIncomeSource.WAGES
        ? 'net.source.wages'
        : 'net.source.none'
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('opfer')}
      icon="scale"
      title={t('net.edit')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="unterhalt-net-form"
    >
      <MoneyCtl
        control={control}
        name="net"
        label={t('net.label')}
        description={t('net.hint', { source: t(sourceKey) })}
        errors={f.errors}
        optional
      />
      <TextCtl
        control={control}
        name="children"
        label={t('children.label')}
        errors={f.errors}
        inputMode="numeric"
      />
    </FormDrawer>
  )
}
