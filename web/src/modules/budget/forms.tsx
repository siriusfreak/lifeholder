import { useMutation } from '@connectrpc/connect-query'
import { Controller } from 'react-hook-form'
import {
  amountOf,
  CheckCtl,
  DateCtl,
  decimalText,
  MoneyCtl,
  optionalAmount,
  optionalDate,
  optionalSigned,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  type Account,
  AddBudgetPotMoveRequestSchema,
  type Allowance,
  CreateBudgetEnvelopeRequestSchema,
  CreateBudgetPotRequestSchema,
  type Envelope,
  type Pot,
  SaveBudgetAllowanceRequestSchema,
  UpdateBudgetEnvelopeRequestSchema,
  UpdateBudgetPotRequestSchema,
} from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import {
  BudgetService,
  type CategoryOption,
  SOURCES,
  type SourceName,
  sourceName,
  sourceOf,
  useInvalidateBudget,
} from './queries.ts'

// The budget's FormDrawers (react-hook-form checked by the request's protovalidate rules, the
// server's violations on their fields): an envelope's plan, a pot, a move into a pot and the
// allowance.

interface EnvelopeValues {
  categoryKey: string
  amount: string
  shared: 'shared' | 'private'
  source: SourceName
  rollover: boolean
}

// «Новый конверт» / «Продукты: план»: the category (new only), the limit per period, whose it is
// and which bookings it counts (a private one), and whether what is left carries over.
export function EnvelopeForm({
  t,
  open,
  envelope,
  categories,
  name,
  onClose,
}: {
  t: T
  open: boolean
  envelope?: Envelope | undefined
  categories: readonly CategoryOption[]
  name: (key: string) => string
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidateBudget()
  const create = useMutation(BudgetService.method.createBudgetEnvelope)
  const update = useMutation(BudgetService.method.updateBudgetEnvelope)
  const e = envelope
  const f = useObligationForm({
    open,
    deps: [e?.id],
    initial: (): EnvelopeValues => ({
      categoryKey: e?.categoryKey ?? categories[0]?.key ?? '',
      amount: decimalText(e?.amount?.amount, locale),
      shared: e && !e.isShared ? 'private' : 'shared',
      source: e && !e.isShared ? sourceName(e.source) : 'mine',
      rollover: e?.rollover ?? false,
    }),
    schema: e ? UpdateBudgetEnvelopeRequestSchema : CreateBudgetEnvelopeRequestSchema,
    toRequest: (v: EnvelopeValues) => {
      const source = sourceOf(v.shared === 'shared' ? 'shared' : v.source)
      return e
        ? { id: e.id, amount: amountOf(v.amount), rollover: v.rollover, source }
        : {
            categoryKey: v.categoryKey,
            amount: amountOf(v.amount),
            rollover: v.rollover,
            source,
            isShared: v.shared === 'shared',
          }
    },
    send: async (req) => {
      if (e) await update.mutateAsync(req as never)
      else await create.mutateAsync(req as never)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  const shared = f.form.watch('shared') === 'shared'
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('env.kind')}
      icon="pie"
      title={e ? t('env.editTitle', { name: name(e.categoryKey) }) : t('env.new')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={e ? t('env.update') : t('env.save')}
      error={f.error}
      testId="budget-envelope-form"
    >
      {!e && (
        <SelectCtl
          control={control}
          errors={err}
          name="categoryKey"
          label={t('env.category')}
          options={categories.map((c) => ({ id: c.key, label: c.parent ? c.name : `· ${c.name}` }))}
        />
      )}
      <MoneyCtl control={control} errors={err} name="amount" label={t('env.amount')} />
      {!e && (
        <SelectCtl
          control={control}
          errors={err}
          name="shared"
          label={t('env.scope')}
          options={[
            { id: 'shared', label: t('env.scope.shared') },
            { id: 'private', label: t('env.scope.private') },
          ]}
        />
      )}
      {!shared && (
        <SelectCtl
          control={control}
          errors={err}
          name="source"
          label={t('env.source')}
          options={SOURCES.map((x) => ({ id: x, label: t(`env.source.${x}`) }))}
        />
      )}
      <CheckCtl control={control} name="rollover" label={t('env.rollover')} />
      <p className={s.muted}>{t('env.alerts')}</p>
    </FormDrawer>
  )
}

interface PotValues {
  name: string
  target: string
  targetDate: string
  monthly: string
  accountId: string
  shared: boolean
}

const VIRTUAL = 'virtual'

// «Новая копилка» / «Urlaub: копилка»: the name, the target and by when (or a fixed amount a
// month), the account that holds it (none: a virtual pot) and whether both see it.
export function PotForm({
  t,
  open,
  pot,
  accounts,
  onClose,
}: {
  t: T
  open: boolean
  pot?: Pot | undefined
  accounts: readonly Account[]
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidateBudget()
  const create = useMutation(BudgetService.method.createBudgetPot)
  const update = useMutation(BudgetService.method.updateBudgetPot)
  const f = useObligationForm({
    open,
    deps: [pot?.id],
    initial: (): PotValues => ({
      name: pot?.name ?? '',
      target: decimalText(pot?.target?.amount, locale),
      targetDate: pot?.targetDate ?? '',
      monthly:
        pot?.monthly && Number(pot.monthly.amount) !== 0
          ? decimalText(pot.monthly.amount, locale)
          : '',
      accountId: pot?.accountId ?? VIRTUAL,
      shared: pot?.isShared ?? false,
    }),
    schema: pot ? UpdateBudgetPotRequestSchema : CreateBudgetPotRequestSchema,
    toRequest: (v: PotValues) => {
      const fields = {
        name: v.name.trim(),
        target: amountOf(v.target),
        targetDate: optionalDate(v.targetDate),
        monthly: optionalAmount(v.monthly),
        accountId: v.accountId === VIRTUAL ? undefined : v.accountId,
      }
      return pot
        ? { id: pot.id, ...fields, archived: pot.archived }
        : { ...fields, isShared: v.shared }
    },
    send: async (req) => {
      if (pot) await update.mutateAsync(req as never)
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
      kind={t('pots.kind')}
      icon="archive"
      title={pot ? t('pots.editTitle', { name: pot.name }) : t('pots.new')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={pot ? t('pots.update') : t('pots.save')}
      error={f.error}
      testId="budget-pot-form"
    >
      <TextCtl control={control} errors={err} name="name" label={t('pots.name')} maxLength={80} />
      <FormRow>
        <MoneyCtl control={control} errors={err} name="target" label={t('pots.target')} />
        <DateCtl
          control={control}
          errors={err}
          name="targetDate"
          label={t('pots.targetDate')}
          optional
        />
      </FormRow>
      <MoneyCtl control={control} errors={err} name="monthly" label={t('pots.monthly')} optional />
      <SelectCtl
        control={control}
        errors={err}
        name="accountId"
        label={t('pots.account')}
        options={[
          { id: VIRTUAL, label: t('pots.accountNone') },
          ...accounts.map((a) => ({ id: a.id, label: a.name })),
        ]}
      />
      {!pot && <CheckCtl control={control} name="shared" label={t('pots.shared')} />}
      <p className={s.muted}>{t('pots.transferHint')}</p>
    </FormDrawer>
  )
}

interface MoveValues {
  amount: string
  note: string
}

// «Положить или забрать»: an amount into a virtual pot (a minus takes it out) with a note.
export function MoveForm({
  t,
  open,
  pot,
  onClose,
}: {
  t: T
  open: boolean
  pot: Pot
  onClose: () => void
}) {
  const invalidate = useInvalidateBudget()
  const add = useMutation(BudgetService.method.addBudgetPotMove)
  const f = useObligationForm({
    open,
    deps: [pot.id],
    initial: (): MoveValues => ({ amount: '', note: '' }),
    schema: AddBudgetPotMoveRequestSchema,
    toRequest: (v: MoveValues) => ({
      id: pot.id,
      amount: optionalSigned(v.amount) ?? '?',
      ...(v.note.trim() ? { note: v.note.trim() } : {}),
    }),
    send: async (req) => {
      await add.mutateAsync(req)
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
      kind={t('pots.kind')}
      icon="archive"
      title={`${pot.name}: ${t('pots.moveTitle')}`}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('pots.put')}
      error={f.error}
      testId="budget-move-form"
    >
      <MoneyCtl control={control} errors={err} name="amount" label={t('pots.move')} signed />
      <TextCtl
        control={control}
        errors={err}
        name="note"
        label={t('pots.moveNote')}
        maxLength={200}
        optional
      />
    </FormDrawer>
  )
}

interface AllowanceValues {
  amount: string
  accountIds: string[]
  shareTotal: boolean
}

// «Карманные деньги»: the amount per period, which of the caller's own accounts count (none: all
// of them) and whether the partner sees the total «X из Y». Never a single booking.
export function AllowanceForm({
  t,
  open,
  allowance,
  accounts,
  onClose,
}: {
  t: T
  open: boolean
  allowance: Allowance | undefined
  accounts: readonly Account[]
  onClose: () => void
}) {
  const { locale } = useLocale()
  const invalidate = useInvalidateBudget()
  const save = useMutation(BudgetService.method.saveBudgetAllowance)
  const own = accounts.filter((a) => a.isMine && !a.isShared)
  const f = useObligationForm({
    open,
    deps: [allowance?.amount?.amount],
    initial: (): AllowanceValues => ({
      amount: decimalText(allowance?.amount?.amount, locale),
      accountIds: [...(allowance?.accountIds ?? [])],
      shareTotal: allowance?.shareTotal ?? false,
    }),
    schema: SaveBudgetAllowanceRequestSchema,
    toRequest: (v: AllowanceValues) => ({
      amount: amountOf(v.amount),
      accountIds: v.accountIds,
      shareTotal: v.shareTotal,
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
      kind={t('allow.title')}
      icon="wallet"
      title={t('allow.formTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('allow.save')}
      error={f.error}
      testId="budget-allowance-form"
    >
      <p className={s.muted}>{t('allow.lead')}</p>
      <MoneyCtl control={control} errors={err} name="amount" label={t('allow.amount')} />
      <fieldset className={s.fieldset}>
        <legend>{t('allow.accounts')}</legend>
        {own.length === 0 ? (
          <p className={s.muted}>{t('allow.noAccounts')}</p>
        ) : (
          <>
            <p className={s.muted}>{t('allow.allAccounts')}</p>
            <Controller
              control={control}
              name="accountIds"
              render={({ field }) => (
                <div className={s.checks}>
                  {own.map((a) => (
                    <Checkbox
                      key={a.id}
                      isSelected={field.value.includes(a.id)}
                      onChange={(on) =>
                        field.onChange(
                          on ? [...field.value, a.id] : field.value.filter((x) => x !== a.id),
                        )
                      }
                    >
                      {a.name}
                    </Checkbox>
                  ))}
                </div>
              )}
            />
          </>
        )}
      </fieldset>
      <CheckCtl control={control} name="shareTotal" label={t('allow.share')} />
      <p className={s.muted}>{t('allow.shareHint')}</p>
    </FormDrawer>
  )
}
