import { useMutation } from '@connectrpc/connect-query'
import { Controller } from 'react-hook-form'
import {
  amountOf,
  DateCtl,
  decimalText,
  MoneyCtl,
  optionalDecimal,
  SelectCtl,
  TextCtl,
  useObligationForm,
  useRuleText,
} from '../../components/obligations/form.tsx'
import {
  CreateSettleEntryRequestSchema,
  type GetSettleResponse,
  UpdateSettleSettingsRequestSchema,
} from '../../gen/lifeholder/settle/v1/settle_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { MonthPicker } from '../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import {
  amt,
  currentMonth,
  EntryKind,
  MODES,
  type ModeName,
  modeName,
  modeOf,
  SettleService,
  useCategories,
  useInvalidateSettle,
  useNames,
} from './queries.ts'
import type { T } from './SettlePage.tsx'
import s from './settle.module.css'

// The FormDrawers of «Расчёты между нами» (react-hook-form checked by the request's protovalidate
// rules, the server's violations on their fields): how the household splits, and an adjustment.

interface SplitValues {
  mode: ModeName
  fixedUserId: string
  fixedPct: string
  // N-way: every member's share of the fixed split, by member id.
  shares: Record<string, string>
  startMonth: string
  threshold: string
  categories: string[]
}

// A percentage of 0–100 as the request takes it; anything else goes marked so the pattern rule
// names the field (the server would refuse it too).
function pctOf(text: string): string {
  const v = optionalDecimal(text) ?? ''
  return /^\d+(\.\d+)?$/.test(v) && Number(v) <= 100 ? v : `?${text.trim()}`
}

// A threshold of 0–10 000 €.
function thresholdOf(text: string): string {
  const v = amountOf(text)
  return v.startsWith('?') || Number(v) > 10000 ? `?${text.trim()}` : v
}

// sharesSum adds the shares as typed (a share that is no number counts as 0).
function sharesSum(shares: Record<string, string>): number {
  let cents = 0
  for (const v of Object.values(shares)) {
    const n = Number(optionalDecimal(v) ?? '')
    if (Number.isFinite(n)) cents += Math.round(n * 100)
  }
  return cents / 100
}

// «Как делим»: equally, a fixed percentage of one member (each member's share in a household of
// three or more), or by net income; the month the balance
// counts from, the threshold for a transfer reminder and the caller's own choice of categories
// (one counts only when both chose it).
export function SplitForm({
  t,
  o,
  open,
  onClose,
}: {
  t: T
  o: GetSettleResponse
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidateSettle()
  const save = useMutation(SettleService.method.updateSettleSettings)
  const names = useNames(o.members, t('you'), t('partner'))
  const cats = useCategories()
  const rule = useRuleText()
  const st = o.settings
  const me = o.members.find((m) => m.me)
  const nway = o.members.length > 2
  const f = useObligationForm({
    open,
    initial: (): SplitValues => ({
      mode: modeName(st?.mode ?? 0),
      fixedUserId: st?.fixedUserId ?? me?.id ?? '',
      fixedPct: decimalText((st?.fixedPct ?? '50').replace(/\.00$/, ''), locale),
      shares: Object.fromEntries(
        o.members.map((m) => [
          m.id,
          decimalText(
            (st?.fixedShares.find((x) => x.memberId === m.id)?.pct ?? m.sharePct).replace(
              /\.00$/,
              '',
            ),
            locale,
          ),
        ]),
      ),
      startMonth: (st?.startMonth || currentMonth()).slice(0, 7),
      threshold: decimalText(amt(st?.threshold).replace(/\.00$/, ''), locale),
      categories: [...(st?.categories ?? [])],
    }),
    schema: UpdateSettleSettingsRequestSchema,
    toRequest: (v: SplitValues) => ({
      mode: modeOf(v.mode),
      ...(v.mode === 'fixed' && !nway
        ? { fixedUserId: v.fixedUserId, fixedPct: pctOf(v.fixedPct) }
        : {}),
      ...(v.mode === 'fixed' && nway
        ? {
            fixedShares: o.members.map((m) => ({
              memberId: m.id,
              pct: pctOf(v.shares[m.id] ?? ''),
            })),
          }
        : {}),
      categories: v.categories,
      categoriesSet: true,
      startMonth: `${v.startMonth}-01`,
      threshold: thresholdOf(v.threshold),
    }),
    check: (v: SplitValues) => ({
      shares:
        nway && v.mode === 'fixed' && sharesSum(v.shares) !== 100
          ? t('split.sharesSum', { sum: String(sharesSum(v.shares)) })
          : undefined,
    }),
    send: async (req) => {
      await save.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  const mode = f.form.watch('mode')
  const chosen = f.form.watch('categories')
  // The chips: the top-level categories plus any finer key already chosen.
  const top = cats.top.map((c) => c.key)
  const chips = [...top, ...chosen.filter((k) => !top.includes(k))]
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('split.formKind')}
      icon="split"
      title={t('split.title')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="settle-split-form"
    >
      <Controller
        control={control}
        name="mode"
        render={({ field }) => (
          <SegmentedControl<ModeName>
            label={t('split.mode')}
            options={MODES.map((m) => ({ value: m, label: t(`split.${m}`) }))}
            value={field.value}
            onChange={field.onChange}
            block
          />
        )}
      />
      {mode === 'fixed' && nway && (
        <fieldset className={s.cats} data-testid="settle-shares-form">
          <legend className={s.muted}>{t('split.shares')}</legend>
          {o.members.map((m) => (
            <TextCtl
              key={m.id}
              control={control}
              errors={err}
              name={`shares.${m.id}`}
              label={names(m.id)}
              inputMode="decimal"
              testId="settle-share"
            />
          ))}
          {err.shares && (
            <p className={s.error} role="alert">
              {String(err.shares.message ?? '')}
            </p>
          )}
        </fieldset>
      )}
      {mode === 'fixed' && !nway && (
        <FormRow>
          <SelectCtl
            control={control}
            errors={err}
            name="fixedUserId"
            label={t('split.fixedWho')}
            options={o.members.map((m) => ({ id: m.id, label: names(m.id) }))}
          />
          <TextCtl
            control={control}
            errors={err}
            name="fixedPct"
            label={t('split.fixedPct')}
            inputMode="decimal"
            testId="settle-pct"
          />
        </FormRow>
      )}
      {mode === 'fixed' && !nway && err.fixedPct && (
        <p className={s.error} role="alert">
          {t('split.invalidPct')}
        </p>
      )}
      <FormRow>
        <Controller
          control={control}
          name="startMonth"
          render={({ field }) => (
            <MonthPicker
              label={t('split.start')}
              value={field.value}
              max={currentMonth().slice(0, 7)}
              onChange={field.onChange}
              errorMessage={rule(err.startMonth?.type)}
            />
          )}
        />
        <MoneyCtl control={control} errors={err} name="threshold" label={t('split.threshold')} />
      </FormRow>
      {err.threshold && (
        <p className={s.error} role="alert">
          {t('split.invalidThreshold')}
        </p>
      )}
      <fieldset className={s.cats}>
        <legend className={s.muted}>{t('split.categories')}</legend>
        <Controller
          control={control}
          name="categories"
          render={({ field }) => (
            <div className={s.chips}>
              {chips.map((k) => {
                const on = field.value.includes(k)
                return (
                  <button
                    key={k}
                    type="button"
                    className={s.chip}
                    data-on={on ? '' : undefined}
                    aria-pressed={on}
                    onClick={() =>
                      field.onChange(
                        on
                          ? field.value.filter((x: string) => x !== k)
                          : [...field.value, k].sort(),
                      )
                    }
                    data-testid="settle-cat"
                  >
                    {cats.name(k)}
                  </button>
                )
              })}
            </div>
          )}
        />
        <p className={s.muted}>{t('split.categoriesHint')}</p>
      </fieldset>
    </FormDrawer>
  )
}

interface AdjustmentValues {
  payerId: string
  // N-way: the member the adjustment is at the expense of (two members: the other one).
  payeeId: string
  amount: string
  day: string
  note: string
}

// «Поправка»: an amount in one member's favour (a present paid for both, a cash payment), with a
// date and a note; in a household of three or more also at whose expense.
export function AdjustmentForm({
  t,
  o,
  open,
  onClose,
}: {
  t: T
  o: GetSettleResponse
  open: boolean
  onClose: () => void
}) {
  const invalidate = useInvalidateSettle()
  const create = useMutation(SettleService.method.createSettleEntry)
  const names = useNames(o.members, t('you'), t('partner'))
  const me = o.members.find((m) => m.me)
  const nway = o.members.length > 2
  const f = useObligationForm({
    open,
    initial: (): AdjustmentValues => ({
      payerId: me?.id ?? '',
      payeeId: o.members.find((m) => !m.me)?.id ?? '',
      amount: '',
      day: todayLocalIso(),
      note: '',
    }),
    schema: CreateSettleEntryRequestSchema,
    toRequest: (v: AdjustmentValues) => {
      const amount = amountOf(v.amount)
      return {
        kind: EntryKind.ADJUSTMENT,
        payerId: v.payerId,
        payeeId: nway ? v.payeeId : (o.members.find((m) => m.id !== v.payerId)?.id ?? ''),
        // Zero is no adjustment: marked so the pattern rule names the field.
        amount: Number(amount) > 0 ? amount : `?${v.amount.trim()}`,
        day: v.day,
        ...(v.note.trim() ? { note: v.note.trim() } : {}),
      }
    },
    send: async (req) => {
      await create.mutateAsync(req)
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
      kind={t('entries.formKind')}
      icon="split"
      title={t('entries.add')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('save')}
      error={f.error}
      testId="settle-adjust"
    >
      <SelectCtl
        control={control}
        errors={err}
        name="payerId"
        label={t('entries.favour')}
        options={o.members.map((m) => ({ id: m.id, label: names(m.id) }))}
      />
      {nway && (
        <SelectCtl
          control={control}
          errors={err}
          name="payeeId"
          label={t('entries.against')}
          options={o.members.map((m) => ({ id: m.id, label: names(m.id) }))}
        />
      )}
      <FormRow>
        <MoneyCtl control={control} errors={err} name="amount" label={t('entries.amount')} />
        <DateCtl
          control={control}
          errors={err}
          name="day"
          label={t('entries.day')}
          max={todayLocalIso()}
        />
      </FormRow>
      {err.amount && (
        <p className={s.error} role="alert">
          {t('entries.invalidAmount')}
        </p>
      )}
      <TextCtl
        control={control}
        errors={err}
        name="note"
        label={t('entries.note')}
        optional
        maxLength={300}
        description={t('entries.notePlaceholder')}
        testId="settle-adjust-note"
      />
    </FormDrawer>
  )
}
