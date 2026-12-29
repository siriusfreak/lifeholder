import type { MessageInitShape } from '@bufbuild/protobuf'
import { useEffect, useRef, useState } from 'react'
import {
  CheckCtl,
  MoneyCtl,
  optionalAmount,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { TaxPerson } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  BulkTaxPurchasesRequestAction as Action,
  BulkTaxPurchasesRequestSchema,
  Depreciation,
  DepreciationSchema,
  LineDecision,
  LineFlag,
  type PurchaseBulkResult,
  type PurchaseLine,
  PurchaseLineFxSource,
  PurchaseService,
  UpdateTaxPurchaseLineRequestSchema,
} from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { FLAG, hasFlag, pickable, useCatalogue } from './catalogue.tsx'
import css from './expenses.module.css'
import { decimalOf, editText, intOf, shareProblem, useTaxMutation } from './expenses.tsx'
import { messages } from './i18n.ts'
import { amt, nameOf } from './rpc.ts'
import { isDeductibleLine, type T } from './shared.tsx'

// The editors of «Расходы → Покупки» as form drawers: a line's classification and amounts (the old
// edit drawer), and one merchant's lines at once (the old inline bulk form).

export const depreciationName = (v: Depreciation | undefined) =>
  v === undefined ? '' : nameOf(DepreciationSchema, v)

export function deprLabel(t: T, method: string, line: PurchaseLine): string {
  if (method === 'linear') {
    const months = line.usefulLifeMonths ?? 0
    return t('depr.linear', { years: months ? String(Math.round(months / 12)) : '?' })
  }
  return t(`depr.${method}` as never)
}

const DEPR: Record<string, Depreciation> = {
  immediate: Depreciation.IMMEDIATE,
  gwg: Depreciation.GWG,
  one_year: Depreciation.ONE_YEAR,
  linear: Depreciation.LINEAR,
}

// A share in percent («80», «62,5») as the request's fraction; what cannot be read goes as typed.
export function shareOf(text: string): string | undefined {
  const v = decimalOf(text)
  if (v === undefined) return undefined
  const n = Number(v)
  if (!Number.isFinite(n)) return v
  return (Math.min(100, Math.max(0, n)) / 100).toFixed(4)
}

const AUTO = '-'

interface LineValues {
  category: string
  subcategory: string
  share: string
  person: string
  depreciation: string
  life: string
  labour: string
  amount: string
  reimbursed: boolean
  household: boolean
  confirmWork: boolean
  shareReceipt: boolean
}

// The changes of a line: category and subcategory, depreciation and life, the labour cost, the EUR
// amount (owner, a foreign or estimated line), the work share and the person, «erstattet», and —
// owner only — putting the item into the joint return and sharing the receipt itself. Only what
// changed is sent.
export function LineForm({
  t,
  line,
  persons,
  open,
  onClose,
}: {
  t: T
  line: PurchaseLine | undefined
  persons: readonly TaxPerson[]
  open: boolean
  onClose: () => void
}) {
  const cat = useCatalogue()
  const { locale } = useLocale()
  const errorText = useDescribeError(messages)
  const update = useTaxMutation(PurchaseService.method.updateTaxPurchaseLine)
  const reclassify = useTaxMutation(PurchaseService.method.reclassifyTaxPurchaseLine)
  const cur = line
  const share = cur ? String(Math.round(Number(cur.workShare) * 100)) : '100'
  const householdNow = cur?.itemVisibility === Visibility.HOUSEHOLD
  const needsAmount =
    !!cur &&
    (cur.flags.includes(LineFlag.NEEDS_FX) ||
      cur.flags.includes(LineFlag.ESTIMATED) ||
      cur.fxSource === PurchaseLineFxSource.ECB ||
      cur.fxSource === PurchaseLineFxSource.USER)
  const f = useObligationForm({
    open,
    deps: [cur?.id],
    initial: (): LineValues => ({
      category: cur?.category ?? 'none',
      subcategory: cur?.subcategory ?? AUTO,
      share,
      person: cur?.personUserId ?? AUTO,
      depreciation: depreciationName(cur?.depreciation) || AUTO,
      life: cur?.usefulLifeMonths ? String(cur.usefulLifeMonths) : '',
      labour: cur?.labourEur ? editText(amt(cur.labourEur), locale, true) : '',
      amount: '',
      reimbursed: cur?.decision === LineDecision.REIMBURSED,
      household: householdNow,
      confirmWork: false,
      shareReceipt: false,
    }),
    schema: UpdateTaxPurchaseLineRequestSchema,
    toRequest: (v: LineValues): MessageInitShape<typeof UpdateTaxPurchaseLineRequestSchema> => {
      if (!cur) return { id: '' }
      const isWK = v.category.startsWith('wk.')
      const out: MessageInitShape<typeof UpdateTaxPurchaseLineRequestSchema> = { id: cur.id }
      if (v.category !== cur.category) out.category = v.category
      if (v.subcategory !== AUTO && v.subcategory !== (cur.subcategory ?? AUTO))
        out.subcategory = v.subcategory
      if (isWK) {
        const s = shareOf(v.share)
        if (s !== undefined && s !== Number(cur.workShare).toFixed(4)) out.workShare = s
        if (v.depreciation !== AUTO && v.depreciation !== depreciationName(cur.depreciation))
          out.depreciation = DEPR[v.depreciation] ?? Depreciation.UNSPECIFIED
        if (v.depreciation === 'linear' && v.life && intOf(v.life) !== cur.usefulLifeMonths) {
          const n = intOf(v.life)
          out.usefulLifeMonths = Number.isNaN(n) ? 0 : n
        }
        if (v.person !== AUTO && v.person !== cur.personUserId) out.personUserId = v.person
      }
      if (v.category.startsWith('35a.') && v.labour) {
        const l = optionalAmount(v.labour)
        if (l && l !== amt(cur.labourEur)) out.labourEur = l
      }
      if (needsAmount && cur.isMine && v.amount) out.amountEur = optionalAmount(v.amount) ?? ''
      if (v.reimbursed !== (cur.decision === LineDecision.REIMBURSED)) {
        out.decision = v.reimbursed ? LineDecision.REIMBURSED : LineDecision.PENDING
      }
      if (cur.isMine && v.household !== householdNow) {
        out.shareToHousehold = v.household
        if (v.household && cur.decision !== LineDecision.ACCEPTED && out.decision === undefined)
          out.decision = LineDecision.ACCEPTED
        // The confirmed ≥ 90 % work use is sent as the explicit share, like the row's Accept.
        if (needConfirm(v) && v.confirmWork) out.workShare = '1.0000'
      }
      if (cur.isMine && v.shareReceipt) out.shareReceipt = true
      return out
    },
    send: (req) => update.mutateAsync(req),
    onDone: onClose,
    fields: {
      workShare: 'share',
      usefulLifeMonths: 'life',
      labourEur: 'labour',
      amountEur: 'amount',
    },
    check: (v) => ({
      share: v.category.startsWith('wk.') ? shareProblem(v.share, t('form.shareRange')) : undefined,
    }),
    errors: messages,
  })
  // Putting a pending line into the joint return accepts it: at the default 100 % of a peripheral
  // that needs the same ≥ 90 % confirmation as the row's Accept.
  function needConfirm(v: LineValues): boolean {
    return (
      !!cur &&
      v.household &&
      cur.decision !== LineDecision.ACCEPTED &&
      !householdNow &&
      v.category.startsWith('wk.') &&
      cur.confirmWorkUse &&
      cur.workShareDefault &&
      shareOf(v.share) === Number(cur.workShare).toFixed(4)
    )
  }
  const { control, watch } = f.form
  const v = watch()
  // Another category has other subcategories: the one chosen goes back to «as classified».
  useEffect(() => {
    const sub = f.form.watch((_, { name }) => {
      if (name === 'category') f.form.setValue('subcategory', AUTO)
    })
    return () => sub.unsubscribe()
  }, [f.form])
  const isWK = v.category.startsWith('wk.')
  const subs = cat.subcategories(v.category)
  const confirm = needConfirm(v)
  const deprShown =
    v.depreciation === 'linear' ||
    (v.depreciation === AUTO && depreciationName(cur?.gwgStatus?.method) === 'linear')
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="receipt"
      title={cur ? `${cur.merchant}: ${cur.description}` : t('drawer.title')}
      onSubmit={() => (confirm && !v.confirmWork ? undefined : f.save())}
      submitting={f.submitting || update.isPending}
      submitLabel={t('drawer.save')}
      error={
        f.error ??
        (reclassify.error
          ? t('purchases.failed', { reason: errorText(reclassify.error) })
          : undefined)
      }
      footerStart={
        cur?.isMine && cur.decision === LineDecision.PENDING ? (
          <Button
            variant="ghost"
            isDisabled={reclassify.isPending}
            data-testid="tax-line-reclassify"
            onPress={() => reclassify.mutateAsync({ id: cur.id }).then(onClose, () => undefined)}
          >
            {t('drawer.reclassify')}
          </Button>
        ) : undefined
      }
      testId="tax-line-form"
    >
      <SelectCtl
        control={control}
        name="category"
        label={t('drawer.category')}
        errors={f.errors}
        options={pickable(cat.data?.lineCategories ?? []).map((c) => ({
          id: c.key,
          label: c.label,
        }))}
      />
      {subs.length > 0 && (
        <SelectCtl
          control={control}
          name="subcategory"
          label={t('drawer.subcategory')}
          errors={f.errors}
          options={[{ id: AUTO, label: '—' }, ...subs.map((s) => ({ id: s.key, label: s.label }))]}
        />
      )}
      {isWK && (
        <>
          <TextCtl
            control={control}
            name="share"
            label={t('drawer.share')}
            errors={f.errors}
            inputMode="decimal"
            testId="tax-line-share"
          />
          {persons.length > 0 && (
            <SelectCtl
              control={control}
              name="person"
              label={t('line.person')}
              errors={f.errors}
              options={[
                ...(v.person === AUTO ? [{ id: AUTO, label: '—' }] : []),
                ...persons.map((p) => ({
                  id: p.userId,
                  label: p.displayName || (p.isMe ? t('persons.me') : t('who.spouse')),
                })),
              ]}
            />
          )}
          <SelectCtl
            control={control}
            name="depreciation"
            label={t('drawer.depreciation')}
            errors={f.errors}
            options={[
              {
                id: AUTO,
                label: `${t('drawer.depreciation.auto')}${
                  cur?.gwgStatus
                    ? ` (${deprLabel(t, depreciationName(cur.gwgStatus.method), cur)})`
                    : ''
                }`,
              },
              ...(cat.data?.depreciations ?? []).map(({ key: d }) => ({
                id: d,
                label: cur ? deprLabel(t, d, cur) : d,
              })),
            ]}
          />
          {deprShown && (
            <TextCtl
              control={control}
              name="life"
              label={t('drawer.life')}
              errors={f.errors}
              inputMode="numeric"
              testId="tax-line-life"
            />
          )}
        </>
      )}
      {v.category.startsWith('35a.') && (
        <MoneyCtl control={control} name="labour" label={t('drawer.labour')} errors={f.errors} />
      )}
      {needsAmount && cur?.isMine && (
        <MoneyCtl
          control={control}
          name="amount"
          label={t('drawer.amount')}
          {...(cur.amountOrig ? { description: `${cur.amountOrig} ${cur.currency}` } : {})}
          errors={f.errors}
          optional
        />
      )}
      {isWK && <CheckCtl control={control} name="reimbursed" label={t('drawer.reimbursed')} />}
      {cur?.isMine && isDeductibleLine(v.category) && (
        <>
          <CheckCtl
            control={control}
            name="household"
            label={
              cur.decision === LineDecision.ACCEPTED
                ? t('drawer.household')
                : t('drawer.householdAccept')
            }
          />
          {confirm && (
            <CheckCtl control={control} name="confirmWork" label={t('line.confirmWork')} />
          )}
          {v.household && cur.visibility === Visibility.PRIVATE && (
            <p className={css.muted}>{t('drawer.householdNote')}</p>
          )}
          {cur.evidence.some((e) => e.subjectKind === 'mail_extraction') &&
            cur.visibility === Visibility.PRIVATE && (
              <CheckCtl control={control} name="shareReceipt" label={t('drawer.shareReceipt')} />
            )}
        </>
      )}
      {confirm && !v.confirmWork && <p className={css.warn}>{t('line.confirmWorkFirst')}</p>}
    </FormDrawer>
  )
}

interface BulkValues {
  category: string
  share: string
  remember: boolean
  auto: boolean
}

const KEEP = '-'

// One merchant's lines at once: accept them (with a category and a work share), reject them, or
// never suggest the merchant again. Remembering is opt-in: a remembered merchant decides every
// future line of it, and only an accept can be remembered.
export function BulkForm({
  t,
  year,
  merchant,
  open,
  onClose,
}: {
  t: T
  year: number
  merchant: { norm: string; name: string } | undefined
  open: boolean
  onClose: () => void
}) {
  const cat = useCatalogue()
  const bulk = useTaxMutation(PurchaseService.method.bulkTaxPurchases)
  const [result, setResult] = useState<PurchaseBulkResult | undefined>()
  // The button pressed (accept, reject, never suggest): read when the request is built.
  const action = useRef<Action>(Action.ACCEPT)
  const f = useObligationForm({
    open,
    deps: [merchant?.norm],
    initial: (): BulkValues => ({ category: KEEP, share: '', remember: false, auto: false }),
    schema: BulkTaxPurchasesRequestSchema,
    toRequest: (v: BulkValues): MessageInitShape<typeof BulkTaxPurchasesRequestSchema> => {
      const base = { year, merchantNorm: merchant?.norm ?? '', action: action.current }
      if (action.current !== Action.ACCEPT) return { ...base, remember: false }
      const share = shareOf(v.share)
      return {
        ...base,
        remember: v.remember,
        ...(v.category !== KEEP ? { category: v.category } : {}),
        ...(share !== undefined ? { workShare: share } : {}),
        autoAcceptFuture: v.remember && v.auto,
      }
    },
    send: async (req) => {
      const res = await bulk.mutateAsync(req)
      setResult(res.result)
    },
    // The result stays on screen; the person closes the drawer.
    onDone: () => undefined,
    fields: { workShare: 'share' },
    check: (v) => ({
      share:
        action.current === Action.ACCEPT ? shareProblem(v.share, t('form.shareRange')) : undefined,
    }),
    errors: messages,
  })
  const { control, watch } = f.form
  const remember = watch('remember')
  const run = (a: Action) => {
    action.current = a
    return f.save()
  }
  return (
    <FormDrawer
      open={open}
      onClose={() => {
        setResult(undefined)
        onClose()
      }}
      kind={t('bulk.kind')}
      icon="receipt"
      title={t('bulk.title', { merchant: merchant?.name ?? '' })}
      onSubmit={() => run(Action.ACCEPT)}
      submitting={f.submitting}
      submitLabel={t('bulk.accept')}
      error={f.error}
      footerStart={
        <>
          <Button isDisabled={f.submitting} onPress={() => run(Action.REJECT)}>
            {t('bulk.reject')}
          </Button>
          <Button
            variant="ghost"
            isDisabled={f.submitting}
            onPress={() => run(Action.IGNORE_MERCHANT)}
          >
            {t('bulk.ignore')}
          </Button>
        </>
      }
      testId="tax-bulk"
    >
      <SelectCtl
        control={control}
        name="category"
        label={t('bulk.category')}
        errors={f.errors}
        options={[
          { id: KEEP, label: t('bulk.keep') },
          // A merchant's lines move only to a category that goes into the household's return.
          ...pickable(cat.data?.lineCategories ?? [])
            .filter((c) => hasFlag(c, FLAG.deductible) && c.key !== 'agb.krankheit')
            .map((c) => ({ id: c.key, label: c.label })),
        ]}
      />
      <TextCtl
        control={control}
        name="share"
        label={t('bulk.share')}
        errors={f.errors}
        inputMode="numeric"
        testId="tax-bulk-share"
        optional
      />
      <CheckCtl control={control} name="remember" label={t('bulk.remember')} />
      {remember && <CheckCtl control={control} name="auto" label={t('bulk.auto')} />}
      <p className={css.muted}>{t('bulk.privateNote')}</p>
      {result && (
        <p className={css.text} role="status" data-testid="tax-bulk-result">
          {t('bulk.done', { changed: result.changed, skipped: result.skipped.length })}
        </p>
      )}
    </FormDrawer>
  )
}
