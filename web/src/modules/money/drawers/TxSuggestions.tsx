import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { listScope } from '../../../api/listScope.ts'
import { enumName } from '../../../api/restShape.ts'
import { applyViolations } from '../../../api/violations.ts'
import { useScope } from '../../../app/scope.tsx'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import { CreateRuleRequestSchema } from '../../../gen/lifeholder/finance/v1/categories_pb.ts'
import {
  CategorySource,
  RuleField,
  RuleOp,
  type Transaction,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { ReceiptKindSchema, ReceiptStatus } from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { toast } from '../../../ui/kit/Toast.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { isoDate } from '../../../ui/period.ts'
import { invalidateFinance, TAX_TAGS, type TaxTag } from '../financeApi.ts'
import { messages } from '../i18n.ts'
import { amountOf, CategoryService, isDebit, ReceiptService, tagOf } from '../queries.ts'
import { type Categories, CategorySelect, useErrorText } from '../shared.tsx'
import { txMessages } from '../txMessages.ts'
import s from './TxDrawer.module.css'

// The words of a field error, by the protovalidate rule that failed.
export function ruleText(
  t: (k: 'form.tooLong' | 'form.required' | 'form.invalid') => string,
  type: string | undefined,
): string | undefined {
  if (!type) return undefined
  if (type.endsWith('max_len') || type.endsWith('max_items')) return t('form.tooLong')
  if (type === 'required' || type.endsWith('min_len')) return t('form.required')
  return t('form.invalid')
}

const DAY = 86_400_000

// «Похоже на счёт … Привязать» (the drawer suggestion of money/money-transactions.html): an
// unmatched receipt or invoice whose candidates name this payment. The receipt's owner links it
// (MatchReceipt); «Не то» hides it here, the receipts tab still lists it.
export function ReceiptSuggestion({ tx }: { tx: Transaction }) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const queryClient = useQueryClient()
  const errorText = useErrorText(tm)
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set())
  const wanted = isDebit(tx) && tx.receiptCount === 0
  const day = new Date(`${tx.bookingDate}T00:00:00`).getTime()
  const q = useQuery(
    ReceiptService.method.listReceipts,
    {
      scope: listScope[scope],
      status: ReceiptStatus.UNMATCHED,
      from: isoDate(new Date(day - 45 * DAY)),
      to: isoDate(new Date(day + 3 * DAY)),
    },
    { enabled: wanted },
  )
  const link = useMutation(ReceiptService.method.matchReceipt, {
    onSettled: () => void invalidateFinance(queryClient),
  })
  if (!wanted) return null
  const score = (r: { candidates: { id: string; confidence?: number | undefined }[] }) =>
    r.candidates.find((c) => c.id === tx.id)?.confidence ?? 0
  const r = (q.data?.items ?? [])
    .filter((x) => x.candidates.some((c) => c.id === tx.id) && !dismissed.has(x.id))
    .sort((a, b) => score(b) - score(a))[0]
  if (!r) return null
  const total = amountOf({ amount: r.total })
  const kind = tm(`rc.kind.${enumName(ReceiptKindSchema, r.kind)}` as Parameters<typeof tm>[0])
  return (
    <div className={s.suggest} data-testid="tx-suggest-receipt">
      <div className={s.suggestTitle}>
        {t('suggest.receipt', { kind: kind.toLocaleLowerCase(), merchant: r.merchant })}
      </div>
      <div className={s.meta}>
        {t('suggest.receiptSub', {
          total: fmt.money(total.amount, total.currency),
          date: fmt.date(r.date),
        })}
      </div>
      {link.isSuccess ? (
        <div className={s.meta} role="status">
          {t('suggest.linked')}
        </div>
      ) : r.isMine ? (
        <div className={s.actions}>
          <Button
            variant="pri"
            size="sm"
            isDisabled={link.isPending}
            data-testid="tx-suggest-link"
            onPress={() => link.mutate({ id: r.id, transactionIds: [tx.id] })}
          >
            {t('suggest.link')}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            data-testid="tx-suggest-dismiss"
            onPress={() => setDismissed((d) => new Set(d).add(r.id))}
          >
            {t('suggest.dismiss')}
          </Button>
        </div>
      ) : (
        <div className={s.meta}>{t('suggest.notMine', { name: r.ownerName })}</div>
      )}
      {link.isError && (
        <div className="notice error" role="alert">
          {tm('detail.failed', { reason: errorText(link.error) })}
        </div>
      )}
    </div>
  )
}

interface RuleValues {
  field: 'merchant' | 'counterparty'
  value: string
  category: string
  taxTag: TaxTag | ''
  shared: boolean
  applyToExisting: boolean
}

// «Сделать правилом» (direction-B graft): the rule this booking suggests — its merchant (or the
// bank's payee) to the category chosen above — as a form filled in from the booking, checked by
// CreateRule's own rules and created in one step.
export function RuleSuggestion({
  tx,
  category,
  cats,
}: {
  tx: Transaction
  category: string
  cats: Categories
}) {
  const t = useT(txMessages)
  const [open, setOpen] = useState(false)
  const who = tx.merchant || tx.counterparty
  if (!who) return null
  // A rule already put this category here: another one would only repeat it. Offered again once
  // the category in the form is changed.
  const byRule =
    tx.categorySource === CategorySource.RULE || tx.categorySource === CategorySource.USER_RULE
  if (byRule && category === tx.category) return null
  return (
    <div className={s.suggest} data-tone="rule" data-testid="tx-suggest-rule">
      <div className={s.suggestTitle}>{t('suggest.rule')}</div>
      {open ? (
        <RuleForm tx={tx} category={category} cats={cats} onDone={() => setOpen(false)} />
      ) : (
        <>
          <div className={s.meta}>
            {t('suggest.ruleSub', { who, category: category ? cats.name(category) : '…' })}
          </div>
          <div className={s.actions}>
            <Button size="sm" data-testid="tx-rule-open" onPress={() => setOpen(true)}>
              {t('suggest.ruleOpen')}
            </Button>
          </div>
        </>
      )}
    </div>
  )
}

function RuleForm({
  tx,
  category,
  cats,
  onDone,
}: {
  tx: Transaction
  category: string
  cats: Categories
  onDone: () => void
}) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const errorText = useErrorText(tm)
  const queryClient = useQueryClient()
  const create = useMutation(CategoryService.method.createRule)
  const formId = useId()
  const toRequest = (v: RuleValues) => ({
    field: v.field === 'merchant' ? RuleField.MERCHANT : RuleField.COUNTERPARTY,
    op: RuleOp.EQUALS,
    value: v.value.trim(),
    category: v.category,
    ...(v.taxTag ? { taxTag: tagOf(v.taxTag) } : {}),
    visibility: v.shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
    applyToExisting: v.applyToExisting,
  })
  const form = useForm<RuleValues>({
    defaultValues: {
      field: tx.merchant ? 'merchant' : 'counterparty',
      value: tx.merchant || tx.counterparty,
      category,
      taxTag: '',
      shared: tx.visibility === Visibility.HOUSEHOLD,
      applyToExisting: false,
    },
    resolver: protoResolver(CreateRuleRequestSchema, toRequest),
  })
  const { errors, isSubmitting } = form.formState
  const values = form.watch()
  const submit = form.handleSubmit(async (v) => {
    try {
      await create.mutateAsync(toRequest(v))
      toast({ message: t('rule.created') })
      void invalidateFinance(queryClient)
      onDone()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof RuleValues, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    }
  })
  return (
    <form className={s.form} data-testid="tx-rule-form" onSubmit={(e) => void submit(e)}>
      <label className={s.label}>
        {t('rule.field')}
        <select className="fld" data-testid="tx-rule-field" {...form.register('field')}>
          {tx.merchant && <option value="merchant">{t('rule.field.merchant')}</option>}
          {tx.counterparty && <option value="counterparty">{t('rule.field.counterparty')}</option>}
        </select>
      </label>
      <Controller
        control={form.control}
        name="value"
        render={({ field }) => (
          <TextField
            label={t('rule.value')}
            value={field.value}
            onChange={field.onChange}
            onBlur={field.onBlur}
            errorMessage={ruleText(t, errors.value?.type)}
            data-testid="tx-rule-value"
          />
        )}
      />
      <div className={s.label}>
        <label htmlFor={`${formId}-category`}>{t('rule.category')}</label>
        <Controller
          control={form.control}
          name="category"
          render={({ field }) => (
            <CategorySelect
              id={`${formId}-category`}
              cats={cats}
              value={field.value}
              onChange={field.onChange}
              placeholder={tm('review.choose')}
              testId="tx-rule-category"
            />
          )}
        />
      </div>
      <label className={s.label}>
        {t('rule.tag')}
        <select className="fld" data-testid="tx-rule-tag" {...form.register('taxTag')}>
          <option value="">{tm('detail.tagDefault')}</option>
          {TAX_TAGS.map((x) => (
            <option key={x} value={x}>
              {tm(`tag.${x}`)}
            </option>
          ))}
        </select>
      </label>
      <Controller
        control={form.control}
        name="shared"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange} data-testid="tx-rule-shared">
            {t('rule.shared')}
          </Checkbox>
        )}
      />
      <Controller
        control={form.control}
        name="applyToExisting"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('rule.existing')}
          </Checkbox>
        )}
      />
      {errors.root && (
        <div className="notice error" role="alert">
          {tm('detail.failed', { reason: errors.root.message ?? '' })}
        </div>
      )}
      <div className={s.actions}>
        <Button
          type="submit"
          variant="pri"
          size="sm"
          isDisabled={isSubmitting || !values.value.trim() || !values.category}
          data-testid="tx-rule-create"
        >
          {t('rule.create')}
        </Button>
        <Button variant="ghost" size="sm" onPress={onDone}>
          {t('rule.cancel')}
        </Button>
      </div>
    </form>
  )
}
