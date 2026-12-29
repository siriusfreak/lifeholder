import './categories.css'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient, useMutation as useTaskMutation } from '@tanstack/react-query'
import { type FormEvent, useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { enumName } from '../../api/restShape.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { useScope } from '../../app/scope.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { AccountService } from '../../gen/lifeholder/finance/v1/accounts_pb.ts'
import {
  CategoryService,
  type PreviewRuleRequestSchema,
  RuleCondition,
} from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { RuleMatchOutcomeSchema } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { householdDay } from '../../ui/kit/dates.ts'
import { normalizeMoneyInput } from '../../ui/kit/money.ts'
import {
  directionName,
  directionOf,
  fieldName,
  fieldOf,
  opName,
  opOf,
  RULE_DIRECTIONS,
  RULE_FIELDS,
  RULE_OPS,
  type RuleDirection,
  type RuleField,
  type RuleOp,
  type RulePreview,
  type RuleStatus,
  ruleText,
  statusName,
  statusOf,
} from './categoriesApi.ts'
import { type CT, catMessages, ruleSummary } from './categoriesI18n.ts'
import {
  invalidateFinance,
  type Rule,
  TAX_TAGS,
  type TaxTag,
  tagName,
  tagOf,
} from './financeApi.ts'
import { HideRulesCard } from './HideRulesCard.tsx'
import { messages } from './i18n.ts'
import { moneyHref } from './links.ts'
import { type Categories, CategorySelect, type T, useCategories, useErrorText } from './shared.tsx'

// "Категории и правила": the rules in the order they run (suggestions first) with an editor that
// previews what a rule would change, and the category tree.
// The rules of «⚙ Настроить» (ConfigureDrawer): a new rule with its preview, the rules in the
// order they apply (moved up and down, applied to existing bookings), and the category tree with
// links to each category's bookings.
export function RulesPanel() {
  const t = useT(messages)
  const ct = useT(catMessages)
  const { scope } = useScope()
  const cats = useCategories()
  const errorText = useErrorText(t)
  const rules = useQuery(CategoryService.method.listRules, {})
  const list = rules.data?.rules ?? []
  return (
    <div className="rules-panel">
      <section className="card" aria-labelledby="rule-new-title" data-testid="rule-new">
        <h2 id="rule-new-title">{ct('cat.rule.newTitle')}</h2>
        <RuleForm t={t} ct={ct} cats={cats} />
      </section>
      <section className="card" aria-labelledby="rules-title" data-testid="rules-list">
        <h2 id="rules-title">{t('rules.title')}</h2>
        <p className="muted xsmall">{ct('cat.rule.order')}</p>
        {rules.isPending ? (
          <p className="muted small">{t('list.loading')}</p>
        ) : rules.isError ? (
          <div className="notice error" role="alert">
            {t('list.error', { reason: errorText(rules.error) })}
          </div>
        ) : list.length === 0 ? (
          <p className="muted small" data-testid="rules-empty">
            {t('rules.empty')}
          </p>
        ) : (
          <RuleList t={t} cats={cats} rules={list} ordering />
        )}
      </section>
      <HideRulesCard />
      <details className="card" data-testid="category-tree">
        <summary>{t('categories.title')}</summary>
        <ul className="cat-tree">
          {cats.list
            .filter((c) => !c.parent)
            .map((p) => (
              <li key={p.key} title={p.name_de}>
                <Link to={moneyHref({ category: p.key, period: 'all' }, scope)}>
                  <strong>{cats.name(p.key)}</strong>
                </Link>
                <ul>
                  {cats.list
                    .filter((c) => c.parent === p.key)
                    .map((c) => (
                      <li key={c.key} title={c.name_de}>
                        {cats.name(c.key).split(' · ').pop()}
                        {c.tax_tag ? ` · ${t(`tag.${c.tax_tag}`)}` : ''}
                      </li>
                    ))}
                </ul>
              </li>
            ))}
        </ul>
      </details>
    </div>
  )
}

// RuleList lists rules with their actions; with ordering the caller's active and disabled rules
// can be moved up and down (the review queue lists only suggestions, without it).
export function RuleList({
  t,
  cats,
  rules,
  ordering,
}: {
  t: T
  cats: Categories
  rules: Rule[]
  ordering?: boolean
}) {
  const { confirm, dialog } = useConfirm()
  const ct = useT(catMessages)
  const client = useRpcClient(CategoryService)
  const { scope } = useScope()
  const { fmt } = useLocale()
  const queryClient = useQueryClient()
  const errorText = useErrorText(t)
  const [editing, setEditing] = useState<string | null>(null)
  const [applied, setApplied] = useState<{ id: string; n: number } | null>(null)
  const invalidate = () => invalidateFinance(queryClient)
  const act = useTaskMutation({
    mutationFn: async ({ id, to }: { id: string; to: RuleStatus | 'delete' }) => {
      if (to === 'delete') await client.deleteRule({ id })
      else await client.updateRule({ id, status: statusOf(to) })
    },
    onSettled: invalidate,
  })
  const applyRule = useMutation(CategoryService.method.applyRule, {
    onSuccess: (res) => setApplied({ id: res.rule?.id ?? '', n: res.changed }),
    onSettled: invalidate,
  })
  const apply = {
    isPending: applyRule.isPending,
    isError: applyRule.isError,
    error: applyRule.error,
    data: applyRule.data,
    mutate: (id: string) => applyRule.mutate({ id }),
  }
  // The caller's own rules in the order they run: what up/down reorders.
  const mine = useMemo(
    () =>
      rules.filter(
        (r) =>
          r.isMine && statusName(r.status) !== 'suggested' && statusName(r.status) !== 'dismissed',
      ),
    [rules],
  )
  const move = useTaskMutation({
    mutationFn: async ({ id, by }: { id: string; by: -1 | 1 }) => {
      const ids = mine.map((r) => r.id)
      const i = ids.indexOf(id)
      const j = i + by
      if (i < 0 || j < 0 || j >= ids.length) return
      ;[ids[i], ids[j]] = [ids[j] as string, ids[i] as string]
      await client.reorderRules({ ids })
    },
    onSettled: invalidate,
  })
  const busy = act.isPending || apply.isPending || move.isPending
  const err = act.error ?? apply.error ?? move.error
  return (
    <>
      <ul className="money-rows">
        {rules.map((r) => {
          const pos = mine.findIndex((x) => x.id === r.id)
          const status = statusName(r.status)
          const tag = tagName(r.taxTag)
          return (
            <li key={r.id} data-testid="rule-row" className={status === 'disabled' ? 'muted' : ''}>
              <div className="grow">
                <div>
                  {r.name ? <strong>{r.name}: </strong> : null}
                  {ruleSummary(ruleText(r), ct)} → <b>{cats.name(r.category)}</b>
                  {tag ? ` · ${t(`tag.${tag}`)}` : ''}
                </div>
                <div className="muted xsmall">
                  <Link
                    to={moneyHref({ category: r.category, period: 'all' }, scope)}
                    data-testid="rule-transactions"
                  >
                    {t('rules.txLink')}
                  </Link>
                  {' · '}
                  {status === 'suggested'
                    ? t('rules.suggested')
                    : status === 'disabled'
                      ? ct('cat.rule.disabled')
                      : t('rules.active')}
                  {r.hits > 0 ? ` · ${t('rules.hits', { n: r.hits })}` : ''}
                  {r.visibility === Visibility.HOUSEHOLD ? ` · ${t('rules.shared')}` : ''}
                  {r.isMine ? '' : ` · ${t('rules.spouse')}`}
                  {r.appliedAt
                    ? ` · ${ct('cat.rule.appliedAt', { date: fmt.date(householdDay(timestampDate(r.appliedAt))) })}`
                    : ''}
                  {applied?.id === r.id ? ` · ${ct('cat.rule.applied', { n: applied.n })}` : ''}
                </div>
                {editing === r.id && (
                  <RuleForm t={t} ct={ct} cats={cats} rule={r} onDone={() => setEditing(null)} />
                )}
              </div>
              {r.isMine && (
                <div className="money-actions">
                  {status === 'suggested' && (
                    <>
                      <button
                        type="button"
                        className="btn pri"
                        disabled={busy}
                        data-testid="rule-accept"
                        onClick={() => act.mutate({ id: r.id, to: 'active' })}
                      >
                        {t('rules.accept')}
                      </button>
                      <button
                        type="button"
                        className="btn"
                        disabled={busy}
                        onClick={() => act.mutate({ id: r.id, to: 'dismissed' })}
                      >
                        {t('rules.dismiss')}
                      </button>
                    </>
                  )}
                  {ordering && pos >= 0 && (
                    <>
                      <button
                        type="button"
                        className="btn ghost"
                        disabled={busy || pos === 0}
                        aria-label={ct('cat.rule.up')}
                        title={ct('cat.rule.up')}
                        data-testid="rule-up"
                        onClick={() => move.mutate({ id: r.id, by: -1 })}
                      >
                        ↑
                      </button>
                      <button
                        type="button"
                        className="btn ghost"
                        disabled={busy || pos === mine.length - 1}
                        aria-label={ct('cat.rule.down')}
                        title={ct('cat.rule.down')}
                        data-testid="rule-down"
                        onClick={() => move.mutate({ id: r.id, by: 1 })}
                      >
                        ↓
                      </button>
                    </>
                  )}
                  {ordering && status !== 'suggested' && (
                    <button
                      type="button"
                      className="btn ghost"
                      disabled={busy}
                      data-testid="rule-edit"
                      onClick={() => setEditing(editing === r.id ? null : r.id)}
                    >
                      {ct('cat.rule.edit')}
                    </button>
                  )}
                  {status === 'active' && ordering && (
                    <>
                      <button
                        type="button"
                        className="btn ghost"
                        disabled={busy}
                        data-testid="rule-apply"
                        onClick={() => apply.mutate(r.id)}
                      >
                        {ct('cat.rule.applyExisting')}
                      </button>
                      <button
                        type="button"
                        className="btn ghost"
                        disabled={busy}
                        data-testid="rule-disable"
                        onClick={() => act.mutate({ id: r.id, to: 'disabled' })}
                      >
                        {ct('cat.rule.disable')}
                      </button>
                    </>
                  )}
                  {status === 'disabled' && (
                    <button
                      type="button"
                      className="btn"
                      disabled={busy}
                      data-testid="rule-enable"
                      onClick={() => act.mutate({ id: r.id, to: 'active' })}
                    >
                      {ct('cat.rule.enable')}
                    </button>
                  )}
                  {status !== 'suggested' && (
                    <button
                      type="button"
                      className="btn ghost"
                      disabled={busy}
                      data-testid="rule-delete"
                      onClick={() =>
                        confirm({
                          title: t('rules.confirmDelete', {
                            name:
                              r.name ||
                              `${ruleSummary(ruleText(r), ct)} → ${cats.name(r.category)}`,
                          }),
                          message: t('rules.confirmDeleteText'),
                          icon: <Icon name="trash" />,
                          onConfirm: () => act.mutateAsync({ id: r.id, to: 'delete' }),
                        })
                      }
                    >
                      {t('rules.delete')}
                    </button>
                  )}
                </div>
              )}
            </li>
          )
        })}
      </ul>
      {dialog}
      {err && (
        <div className="notice error" role="alert">
          {t('detail.failed', { reason: errorText(err) })}
        </div>
      )}
    </>
  )
}

// useDebounced returns value once it stopped changing for ms.
function useDebounced<V>(value: V, ms: number): V {
  const [v, setV] = useState(value)
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms)
    return () => clearTimeout(id)
  }, [value, ms])
  return v
}

const AMOUNT = /^\d+([.,]\d{1,2})?$/

function amountOrUndef(s: string): string | undefined {
  const v = normalizeMoneyInput(s)
  return v === '' ? undefined : v
}

// A rule as the editor previews it (CategoryService.PreviewRule's request).
type Draft = MessageInitShape<typeof PreviewRuleRequestSchema> & {
  field: NonNullable<MessageInitShape<typeof PreviewRuleRequestSchema>['field']>
  op: NonNullable<MessageInitShape<typeof PreviewRuleRequestSchema>['op']>
  value: string
  category: string
}

// RuleForm creates a rule, or edits rule. It previews what the rule matches as it is typed.
function RuleForm({
  t,
  ct,
  cats,
  rule,
  onDone,
}: {
  t: T
  ct: CT
  cats: Categories
  rule?: Rule
  onDone?: () => void
}) {
  const client = useRpcClient(CategoryService)
  const queryClient = useQueryClient()
  const errorText = useErrorText(t)
  const accountsQ = useQuery(AccountService.method.listAccounts, { scope: listScope.mine })
  const accounts = { data: accountsQ.data?.accounts }
  const [name, setName] = useState(rule?.name ?? '')
  const [field, setField] = useState<RuleField>(rule ? fieldName(rule.field) : 'merchant')
  const [op, setOp] = useState<RuleOp>(rule ? opName(rule.op) : 'equals')
  const [value, setValue] = useState(rule?.value ?? '')
  const [min, setMin] = useState(rule?.amountMin ?? '')
  const [max, setMax] = useState(rule?.amountMax ?? '')
  const [direction, setDirection] = useState<RuleDirection>(
    rule ? directionName(rule.direction) : 'any',
  )
  const [account, setAccount] = useState(rule?.accountId ?? '')
  const [category, setCategory] = useState(rule?.category ?? '')
  const [tag, setTag] = useState<TaxTag | ''>(tagName(rule?.taxTag) ?? '')
  const [shared, setShared] = useState(rule?.visibility === Visibility.HOUSEHOLD)
  const [retro, setRetro] = useState(false)

  const amountsOk = [min, max].every((x) => x.trim() === '' || AMOUNT.test(x.trim()))
  const hasCondition = field !== 'any' ? value.trim() !== '' : Boolean(min || max || account)
  const valid = Boolean(category) && amountsOk && hasCondition
  const draft = useMemo((): Draft | null => {
    if (!valid) return null
    const d: Draft = {
      field: fieldOf(field),
      op: opOf(field === 'any' ? 'equals' : op),
      value: field === 'any' ? '' : value.trim(),
      category,
      visibility: shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
    }
    if (rule) {
      // The preview judges the edited rule at its own place in the order.
      d.id = rule.id
      d.priority = rule.priority
    }
    if (direction !== 'any') d.direction = directionOf(direction)
    const lo = amountOrUndef(min)
    const hi = amountOrUndef(max)
    if (lo) d.amountMin = lo
    if (hi) d.amountMax = hi
    if (account) d.accountId = account
    if (tag) d.taxTag = tagOf(tag)
    return d
  }, [valid, field, op, value, category, shared, rule, direction, min, max, account, tag])
  const debounced = useDebounced(draft, 400)
  const preview = useQuery(CategoryService.method.previewRule, debounced ?? {}, {
    enabled: debounced !== null,
    retry: false,
  })

  const reset = () => {
    setName('')
    setValue('')
    setMin('')
    setMax('')
    setAccount('')
    setCategory('')
    setTag('')
    setRetro(false)
  }
  const save = useTaskMutation({
    mutationFn: async () => {
      if (!draft) throw new Error('invalid')
      if (rule) {
        const clear: RuleCondition[] = []
        if (!draft.amountMin) clear.push(RuleCondition.AMOUNT_MIN)
        if (!draft.amountMax) clear.push(RuleCondition.AMOUNT_MAX)
        if (!draft.accountId) clear.push(RuleCondition.ACCOUNT_ID)
        return client.updateRule({
          id: rule.id,
          name: name.trim(),
          field: draft.field,
          op: draft.op,
          value: draft.value,
          category: draft.category,
          taxTag: tag,
          visibility: draft.visibility,
          direction: directionOf(direction),
          amountMin: draft.amountMin,
          amountMax: draft.amountMax,
          accountId: draft.accountId,
          clear,
        })
      }
      return client.createRule({
        field: draft.field,
        op: draft.op,
        value: draft.value,
        category: draft.category,
        visibility: draft.visibility,
        name: name.trim() || undefined,
        direction: draft.direction,
        amountMin: draft.amountMin,
        amountMax: draft.amountMax,
        accountId: draft.accountId,
        taxTag: draft.taxTag,
        applyToExisting: retro,
      })
    },
    onSuccess: () => {
      if (rule) onDone?.()
      else reset()
    },
    onSettled: () => invalidateFinance(queryClient),
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (valid) save.mutate()
  }
  const p = debounced ? preview.data : undefined
  return (
    <form
      className="form-grid"
      onSubmit={submit}
      data-testid={rule ? 'rule-edit-form' : 'rule-form'}
    >
      <label className="stack">
        <span>{ct('cat.rule.name')}</span>
        <input
          className="fld"
          maxLength={80}
          value={name}
          data-testid="rule-name"
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <label className="stack">
        <span>{ct('cat.rule.field')}</span>
        <select
          className="fld"
          value={field}
          data-testid="rule-field"
          onChange={(e) => setField(e.target.value as RuleField)}
        >
          {RULE_FIELDS.map((f) => (
            <option key={f} value={f}>
              {ct(`cat.field.${f}`)}
            </option>
          ))}
        </select>
      </label>
      {field !== 'any' && (
        <>
          <label className="stack">
            <span>{ct('cat.rule.op')}</span>
            <select
              className="fld"
              value={op}
              data-testid="rule-op"
              onChange={(e) => setOp(e.target.value as RuleOp)}
            >
              {RULE_OPS.map((o) => (
                <option key={o} value={o}>
                  {ct(`cat.op.${o}`)}
                </option>
              ))}
            </select>
          </label>
          <label className="stack">
            <span>{ct('cat.rule.value')}</span>
            <input
              className="fld"
              required
              maxLength={120}
              value={value}
              data-testid="rule-value"
              onChange={(e) => setValue(e.target.value)}
            />
          </label>
        </>
      )}
      <label className="stack">
        <span>{ct('cat.rule.min')}</span>
        <input
          className="fld num"
          inputMode="decimal"
          value={min}
          data-testid="rule-min"
          aria-invalid={min.trim() !== '' && !AMOUNT.test(min.trim())}
          onChange={(e) => setMin(e.target.value)}
        />
      </label>
      <label className="stack">
        <span>{ct('cat.rule.max')}</span>
        <input
          className="fld num"
          inputMode="decimal"
          value={max}
          data-testid="rule-max"
          aria-invalid={max.trim() !== '' && !AMOUNT.test(max.trim())}
          onChange={(e) => setMax(e.target.value)}
        />
      </label>
      <label className="stack">
        <span>{ct('cat.rule.direction')}</span>
        <select
          className="fld"
          value={direction}
          data-testid="rule-direction"
          onChange={(e) => setDirection(e.target.value as RuleDirection)}
        >
          {RULE_DIRECTIONS.map((d) => (
            <option key={d} value={d}>
              {ct(`cat.dir.${d}`)}
            </option>
          ))}
        </select>
      </label>
      <label className="stack">
        <span>{ct('cat.rule.account')}</span>
        <select
          className="fld"
          value={account}
          data-testid="rule-account"
          onChange={(e) => setAccount(e.target.value)}
        >
          <option value="">{ct('cat.rule.anyAccount')}</option>
          {(accounts.data ?? [])
            .filter((a) => a.isMine && (!shared || a.visibility === Visibility.HOUSEHOLD))
            .map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
        </select>
      </label>
      <div className="stack">
        <label htmlFor={rule ? `money-rule-category-${rule.id}` : 'money-rule-category'}>
          {ct('cat.rule.category')}
        </label>
        <CategorySelect
          cats={cats}
          id={rule ? `money-rule-category-${rule.id}` : 'money-rule-category'}
          value={category}
          placeholder={t('review.choose')}
          testId="rule-category"
          onChange={setCategory}
        />
      </div>
      <label className="stack">
        <span>{ct('cat.rule.tag')}</span>
        <select
          className="fld"
          value={tag}
          data-testid="rule-tag"
          onChange={(e) => setTag(e.target.value as TaxTag | '')}
        >
          <option value="">{ct('cat.rule.tagDefault')}</option>
          {TAX_TAGS.map((x) => (
            <option key={x} value={x}>
              {t(`tag.${x}`)}
            </option>
          ))}
        </select>
      </label>
      <label className="field">
        <input type="checkbox" checked={shared} onChange={(e) => setShared(e.target.checked)} />
        {ct('cat.rule.shared')}
      </label>
      {!rule && (
        <label className="field" title={ct('cat.rule.retroHint')}>
          <input
            type="checkbox"
            checked={retro}
            data-testid="rule-retro"
            onChange={(e) => setRetro(e.target.checked)}
          />
          {ct('cat.rule.retro')}
        </label>
      )}
      <RulePreviewBox
        ct={ct}
        cats={cats}
        pending={draft !== null && (preview.isFetching || debounced !== draft)}
        preview={p}
        error={preview.isError && debounced !== null ? errorText(preview.error) : null}
      />
      <div className="form-actions">
        <button
          type="submit"
          className="btn pri"
          disabled={!valid || save.isPending}
          data-testid="rule-submit"
        >
          {rule ? ct('cat.rule.save') : ct('cat.rule.create')}
        </button>
        {rule && (
          <button type="button" className="btn ghost" onClick={() => onDone?.()}>
            {ct('cat.rule.cancel')}
          </button>
        )}
      </div>
      {save.isSuccess && !rule && (
        <p className="muted xsmall" role="status">
          {t('rules.created')}
        </p>
      )}
      {save.isError && (
        <div className="notice error" role="alert">
          {t('detail.failed', { reason: errorText(save.error) })}
        </div>
      )}
    </form>
  )
}

function RulePreviewBox({
  ct,
  cats,
  pending,
  preview,
  error,
}: {
  ct: CT
  cats: Categories
  pending: boolean
  preview: RulePreview | undefined
  error: string | null
}) {
  const { fmt } = useLocale()
  const { scope } = useScope()
  if (error)
    return (
      <div className="notice error rule-preview" role="alert" data-testid="rule-preview">
        {error}
      </div>
    )
  if (!preview && !pending) return null
  return (
    <div className="rule-preview" data-testid="rule-preview" aria-live="polite">
      <div className="muted xsmall">
        <strong>{ct('cat.preview.title')}: </strong>
        {pending || !preview
          ? ct('cat.preview.loading')
          : preview.matches === 0
            ? ct('cat.preview.none')
            : ct('cat.preview.summary', {
                matches: preview.matches,
                change: preview.change,
                review: preview.review,
                same: preview.same,
                protected: preview.protected,
                shadowed: preview.shadowed,
              })}
      </div>
      {preview && preview.sample.length > 0 && (
        <ul className="rule-preview-list">
          {preview.sample.slice(0, 8).map((m) => {
            const outcome = enumName(RuleMatchOutcomeSchema, m.outcome)
            return (
              <li key={m.id} className="xsmall" data-testid="rule-preview-row">
                <Link to={moneyHref({ tx: m.id, period: 'all' }, scope)}>{m.name}</Link>{' '}
                <span className="muted">
                  {fmt.date(m.bookingDate)} ·{' '}
                  {m.amount ? fmt.money(m.amount.amount, m.amount.currency) : ''}
                  {m.category ? ` · ${cats.name(m.category)}` : ''}
                </span>{' '}
                <span className={`chip ${outcome === 'change' ? 'teal' : ''}`}>
                  {ct(`cat.outcome.${outcome}` as Parameters<CT>[0])}
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
