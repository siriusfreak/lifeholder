import { useMutation } from '@connectrpc/connect-query'
import {
  amountOf,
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
  CreateNetWorthAssetRequestSchema,
  CreateNetWorthLiabilityRequestSchema,
  Depreciation,
  type GetNetWorthLiabilityResponse,
  SaveNetWorthSavingsTermRequestSchema,
  type Suggestion,
  type TermView,
  UpdateNetWorthLiabilityRequestSchema,
} from '../../gen/lifeholder/networth/v1/networth_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import type { T } from './NetworthPage.tsx'
import s from './networth.module.css'
import {
  ASSET_KINDS,
  AssetKind,
  assetKindName,
  LIABILITY_KINDS,
  LiabilityKind,
  liabilityKindName,
  NetWorthService,
  useInvalidateNetworth,
} from './queries.ts'

// The FormDrawers of «Капитал» (react-hook-form checked by the request's protovalidate rules, the
// server's violations on their fields): an asset entered by hand, a debt (new, from a suggestion,
// or changed), and a savings account's rate.

interface AssetValues {
  kind: AssetKind
  name: string
  value: string
  shared: boolean
  includeHousehold: boolean
  linear: boolean
  purchasePrice: string
  acquiredOn: string
  depreciationYears: string
  residualValue: string
  note: string
}

// «Добавить актив»: the car (optionally depreciated), the Kaution, a Bausparvertrag.
export function AssetForm({ t, open, onClose }: { t: T; open: boolean; onClose: () => void }) {
  const invalidate = useInvalidateNetworth()
  const create = useMutation(NetWorthService.method.createNetWorthAsset)
  const f = useObligationForm({
    open,
    initial: (): AssetValues => ({
      kind: AssetKind.CAR,
      name: '',
      value: '',
      shared: false,
      includeHousehold: false,
      linear: false,
      purchasePrice: '',
      acquiredOn: '',
      depreciationYears: '8',
      residualValue: '0',
      note: '',
    }),
    schema: CreateNetWorthAssetRequestSchema,
    strip: 'asset',
    toRequest: (v: AssetValues) => ({
      asset: {
        kind: v.kind,
        name: v.name.trim(),
        value: v.linear ? '0' : amountOf(v.value),
        shared: v.shared,
        includeHousehold: !v.shared && v.includeHousehold,
        acquiredOn: optionalDate(v.acquiredOn),
        ...(v.linear
          ? {
              depreciation: Depreciation.LINEAR,
              purchasePrice: amountOf(v.purchasePrice),
              depreciationYears: Number(v.depreciationYears) || 0,
              residualValue: optionalAmount(v.residualValue) ?? '0',
            }
          : {}),
        ...(v.note.trim() ? { note: v.note.trim() } : {}),
      },
    }),
    send: async (req) => {
      await create.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  const linear = f.form.watch('linear')
  const shared = f.form.watch('shared')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('asset.formKind')}
      icon="scale"
      title={t('asset.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('asset.save')}
      error={f.error}
      testId="networth-asset-form"
    >
      <SelectCtl
        control={control}
        errors={err}
        name="kind"
        label={t('asset.kind')}
        options={ASSET_KINDS.map((k) => ({ id: k, label: t(`assetKind.${assetKindName(k)}`) }))}
      />
      <TextCtl control={control} errors={err} name="name" label={t('asset.name')} maxLength={120} />
      <CheckCtl control={control} name="linear" label={t('asset.linear')} />
      {linear ? (
        <>
          <FormRow>
            <MoneyCtl
              control={control}
              errors={err}
              name="purchasePrice"
              label={t('asset.price')}
            />
            <DateCtl control={control} errors={err} name="acquiredOn" label={t('asset.acquired')} />
          </FormRow>
          <FormRow>
            <TextCtl
              control={control}
              errors={err}
              name="depreciationYears"
              label={t('asset.years')}
              inputMode="numeric"
            />
            <MoneyCtl
              control={control}
              errors={err}
              name="residualValue"
              label={t('asset.residual')}
            />
          </FormRow>
        </>
      ) : (
        <MoneyCtl control={control} errors={err} name="value" label={t('asset.value')} />
      )}
      <CheckCtl control={control} name="shared" label={t('asset.shared')} />
      {!shared && <CheckCtl control={control} name="includeHousehold" label={t('asset.optIn')} />}
      <TextCtl
        control={control}
        errors={err}
        name="note"
        label={t('asset.note')}
        maxLength={500}
        optional
      />
    </FormDrawer>
  )
}

interface LiabilityValues {
  kind: LiabilityKind
  name: string
  creditor: string
  matchText: string
  principal: string
  annualRate: string
  installments: string
  installmentAmount: string
  firstDue: string
  shared: boolean
  note: string
}

// «Добавить долг» / «Sofa: долг»: a Ratenkauf, a loan or a card with its schedule's terms — the
// rate or the instalment (one of them is needed), the number of payments and the first one. A
// suggestion found in the bookings fills it in; an edit sends every field.
export function LiabilityForm({
  t,
  open,
  detail,
  prefill,
  onClose,
}: {
  t: T
  open: boolean
  detail?: GetNetWorthLiabilityResponse | undefined
  prefill?: Suggestion | null | undefined
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidateNetworth()
  const create = useMutation(NetWorthService.method.createNetWorthLiability)
  const update = useMutation(NetWorthService.method.updateNetWorthLiability)
  const l = detail?.liability
  const dec = (v: string | undefined) => decimalText(v, locale)
  const f = useObligationForm({
    open,
    deps: [l?.id, prefill?.matchText],
    initial: (): LiabilityValues => ({
      kind: l?.kind || LiabilityKind.INSTALLMENT,
      name: l?.name ?? prefill?.creditor ?? '',
      creditor: l?.creditor ?? prefill?.creditor ?? '',
      matchText: l?.matchText ?? prefill?.matchText ?? '',
      principal: dec(l?.principal?.amount),
      annualRate: l ? dec(l.annualRate) : prefill ? '0' : '',
      installments: String(l?.installments ?? 3),
      installmentAmount: dec(l?.installmentAmount?.amount ?? prefill?.installment?.amount),
      firstDue: l?.firstDue ?? prefill?.firstPaid ?? '',
      shared: l?.shared ?? prefill?.shared ?? false,
      note: l?.note ?? '',
    }),
    schema: l ? UpdateNetWorthLiabilityRequestSchema : CreateNetWorthLiabilityRequestSchema,
    strip: 'liability',
    toRequest: (v: LiabilityValues) => {
      const rate = optionalDecimal(v.annualRate)
      const instalment = optionalAmount(v.installmentAmount)
      const liability = {
        kind: v.kind,
        name: v.name.trim(),
        ...(v.creditor.trim() ? { creditor: v.creditor.trim() } : {}),
        ...(v.matchText.trim() ? { matchText: v.matchText.trim() } : {}),
        principal: amountOf(v.principal),
        // Neither the rate nor the instalment: the rate's rule names the field.
        annualRate: rate ?? (instalment === undefined ? '?' : undefined),
        installments: Number(v.installments) || 0,
        installmentAmount: instalment,
        firstDue: v.firstDue,
        shared: v.shared,
        ...(l
          ? {
              openedOn: l.openedOn,
              closedOn: l.closedOn,
              accountId: l.accountId,
              includeHousehold: l.includeHousehold,
            }
          : prefill?.coveredBy
            ? { accountId: prefill.coveredBy }
            : {}),
        ...(v.note.trim() ? { note: v.note.trim() } : {}),
      }
      return l ? { id: l.id, liability } : { liability }
    },
    send: async (req) => {
      if (l) await update.mutateAsync(req as never)
      else await create.mutateAsync(req as never)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('liab.formKind')}
      icon="scale"
      title={l ? t('liab.editTitle', { name: l.name }) : t('liab.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={l ? t('terms.save') : t('liab.save')}
      error={f.error}
      width={520}
      testId="networth-liability-form"
    >
      <SelectCtl
        control={control}
        errors={err}
        name="kind"
        label={t('liab.kind')}
        options={LIABILITY_KINDS.map((k) => ({
          id: k,
          label: t(`liabKind.${liabilityKindName(k)}`),
        }))}
      />
      <TextCtl control={control} errors={err} name="name" label={t('liab.name')} maxLength={120} />
      <FormRow>
        <TextCtl
          control={control}
          errors={err}
          name="creditor"
          label={t('liab.creditor')}
          optional
        />
        <TextCtl control={control} errors={err} name="matchText" label={t('liab.match')} optional />
      </FormRow>
      <FormRow>
        <MoneyCtl control={control} errors={err} name="principal" label={t('liab.principal')} />
        <DateCtl control={control} errors={err} name="firstDue" label={t('liab.firstDue')} />
      </FormRow>
      <FormRow>
        <TextCtl
          control={control}
          errors={err}
          name="annualRate"
          label={t('liab.rateInput')}
          inputMode="decimal"
          description={t('liab.needRateHint')}
        />
        <MoneyCtl
          control={control}
          errors={err}
          name="installmentAmount"
          label={t('liab.amount')}
          optional
        />
      </FormRow>
      <TextCtl
        control={control}
        errors={err}
        name="installments"
        label={t('liab.count')}
        inputMode="numeric"
      />
      {(!l || l.mine) && <CheckCtl control={control} name="shared" label={t('liab.shared')} />}
      <TextCtl
        control={control}
        errors={err}
        name="note"
        label={t('liab.note')}
        maxLength={500}
        optional
      />
    </FormDrawer>
  )
}

interface TermValues {
  rate: string
  promoUntil: string
  followRate: string
  maturesOn: string
  note: string
}

// «Tagesgeld: ставка»: the account's rate, an Aktionszins with its end and the rate after it, or a
// Festgeld's maturity; the reminder comes 21 days before.
export function TermForm({
  t,
  open,
  accountId,
  name,
  term,
  onClose,
}: {
  t: T
  open: boolean
  accountId: string
  name: string
  term: TermView | undefined
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidateNetworth()
  const save = useMutation(NetWorthService.method.saveNetWorthSavingsTerm)
  const x = term?.term
  const f = useObligationForm({
    open,
    deps: [accountId, x?.rate],
    initial: (): TermValues => ({
      rate: decimalText(x?.rate, locale),
      promoUntil: x?.promoUntil ?? '',
      followRate: decimalText(x?.followRate, locale),
      maturesOn: x?.maturesOn ?? '',
      note: x?.note ?? '',
    }),
    schema: SaveNetWorthSavingsTermRequestSchema,
    toRequest: (v: TermValues) => ({
      accountId,
      rate: optionalDecimal(v.rate) ?? '',
      promoUntil: optionalDate(v.promoUntil),
      followRate: optionalDecimal(v.followRate),
      maturesOn: optionalDate(v.maturesOn),
      ...(v.note.trim() ? { note: v.note.trim() } : {}),
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('drawer.rate')}
      icon="percent"
      title={t('terms.formTitle', { name })}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('terms.save')}
      error={f.error}
      testId="networth-term-form"
    >
      <TextCtl
        control={control}
        errors={err}
        name="rate"
        label={t('terms.rateInput')}
        inputMode="decimal"
      />
      <FormRow>
        <DateCtl
          control={control}
          errors={err}
          name="promoUntil"
          label={t('terms.promoUntil')}
          optional
        />
        <TextCtl
          control={control}
          errors={err}
          name="followRate"
          label={t('terms.followRate')}
          inputMode="decimal"
          optional
        />
      </FormRow>
      <DateCtl
        control={control}
        errors={err}
        name="maturesOn"
        label={t('terms.maturesOn')}
        optional
      />
      <TextCtl
        control={control}
        errors={err}
        name="note"
        label={t('terms.note')}
        maxLength={500}
        optional
      />
      <p className={s.muted}>{t('terms.empty')}</p>
    </FormDrawer>
  )
}
