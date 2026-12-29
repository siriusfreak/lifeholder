import './split.css'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { memberName, useMe } from '../../../app/me.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { invalidateFinance, TAX_TAGS, type TaxTag } from '../financeApi.ts'
import { messages as moneyMessages } from '../i18n.ts'
import type { RestTransaction as Transaction } from '../restBridge.ts'
import { type Categories, CategorySelect } from '../shared.tsx'
import { splitMessages } from './i18n.ts'
import {
  fromCents,
  inputCents,
  type SplitPart,
  type SplitRequest,
  type SplitSuggestion,
  splitKeys,
  type TxSplit,
  toCents,
  useSplitApi,
} from './splitApi.ts'

// One editable part: the amount as typed, positive = money spent (the API's parts are signed like
// the booking, so a payment's parts are negative and a discount line positive).
interface Row {
  key: number
  category: string
  label: string
  amount: string
  person: string
  tag: TaxTag | ''
  itemIndex?: number | undefined
}

interface Draft {
  rows: Row[]
  remainderCategory: string
  source?: SplitRequest['source']
  sourceId?: string | undefined
  shareLabels: boolean
  exceeds?: SplitSuggestion['items_total'] | undefined
  netLines: number
}

// What a finished action can be undone to: the split before it (null: none).
interface Undo {
  done: 'saved' | 'removed'
  before: TxSplit | null
}

let nextKey = 1

function rowsOf(parts: SplitPart[], comma: boolean): Row[] {
  return parts
    .filter((p) => !p.remainder)
    .map((p) => ({
      key: nextKey++,
      category: p.category,
      label: p.label ?? '',
      amount: inputCents(-(toCents(p.amount.amount) ?? 0), comma),
      person: p.person_id ?? '',
      tag: p.tax_tag ?? '',
      itemIndex: p.item_index,
    }))
}

function sourceOf(parts: SplitPart[]): Pick<Draft, 'source' | 'sourceId'> {
  const p = parts.find((x) => x.source && x.source !== 'manual' && x.source_id)
  return p ? { source: p.source, sourceId: p.source_id } : {}
}

// Whether a re-save keeps the names shared: the caller's own are, or the names the caller sees are
// the other member's shared ones (re-saving must not make them the caller's private names).
function sharedNames(s: TxSplit): boolean {
  return s.labels_shared || (!s.labels_mine && s.parts.some((p) => !!p.label))
}

// The request that recreates a split as the caller sees it (undo of an undo).
function requestOf(s: TxSplit): SplitRequest {
  const src = sourceOf(s.parts)
  const req: SplitRequest = {
    parts: s.parts.map((p) => ({
      category: p.category,
      amount: p.amount.amount,
      ...(p.tax_tag ? { tax_tag: p.tax_tag } : {}),
      ...(p.person_id ? { person_id: p.person_id } : {}),
      ...(p.remainder ? { remainder: true } : {}),
      ...(p.label ? { label: p.label } : {}),
      ...(p.item_index !== undefined && p.label ? { item_index: p.item_index } : {}),
    })),
    share_labels: sharedNames(s),
  }
  if (src.source && src.sourceId) {
    req.source = src.source
    req.source_id = src.sourceId
  }
  return req
}

// «Разделить покупку» in the transaction drawer (§9.47): the current parts with their categories (item
// names only for whoever may see them), undo, and an editor pre-filled from a linked receipt's lines
// (gross amounts, the remainder computed live) or empty.
export function TxSplitSection({ tx, cats }: { tx: Transaction; cats: Categories }) {
  const t = useT(splitMessages)
  const tm = useT(moneyMessages)
  const api = useSplitApi()
  const queryClient = useQueryClient()
  const { fmt, locale } = useLocale()
  const errorText = useDescribeError()
  const me = useMe().data
  const comma = locale === 'ru'
  const [draft, setDraft] = useState<Draft | null>(null)
  const [undo, setUndo] = useState<Undo | null>(null)
  const debit = tx.amount.amount.startsWith('-') && !tx.is_transfer
  const q = useQuery({
    queryKey: splitKeys.tx(tx.id),
    queryFn: () => api.get(tx.id),
    enabled: debit,
  })
  const settle = () => invalidateFinance(queryClient)
  const save = useMutation({
    mutationFn: (body: SplitRequest) => api.set(tx.id, body),
    onSuccess: (res) => {
      queryClient.setQueryData(splitKeys.tx(tx.id), res)
      setDraft(null)
    },
    onSettled: settle,
  })
  const remove = useMutation({
    mutationFn: () => api.remove(tx.id),
    onSuccess: (res) => queryClient.setQueryData(splitKeys.tx(tx.id), res),
    onSettled: settle,
  })
  const share = useMutation({
    mutationFn: (shared: boolean) => api.shareLabels(tx.id, shared),
    onSuccess: (res) => queryClient.setQueryData(splitKeys.tx(tx.id), res),
    onSettled: settle,
  })

  const data = q.data
  if (!debit || !data) return null
  const split = data.parts.length > 0
  if (!split && !data.can_edit) return null
  const currency = tx.amount.currency
  const total = -(toCents(tx.amount.amount) ?? 0)
  const shared = tx.visibility === 'household'
  const partner = me?.household?.members.find((m) => !m.isMe)
  const personName = (id: string | undefined) =>
    !id
      ? ''
      : id === me?.id
        ? t('split.me')
        : partner && id === partner.id
          ? memberName(partner)
          : ''
  const busy = save.isPending || remove.isPending || share.isPending
  const failed = save.error ?? remove.error ?? share.error
  const fallback = tx.category && tx.category_source !== 'split' ? tx.category : 'shopping.other'

  const startFrom = (s: SplitSuggestion) => {
    const rest = s.parts.find((p) => p.remainder)
    setUndo(null)
    setDraft({
      rows: rowsOf(s.parts, comma),
      remainderCategory: rest?.category ?? fallback,
      source: s.source,
      sourceId: s.source_id,
      shareLabels: false,
      exceeds: s.exceeds ? s.items_total : undefined,
      netLines: s.net_lines,
    })
  }
  const startManual = () => {
    setUndo(null)
    setDraft({
      rows: [
        { key: nextKey++, category: fallback, label: '', amount: '', person: '', tag: '' },
        { key: nextKey++, category: '', label: '', amount: '', person: '', tag: '' },
      ],
      remainderCategory: fallback,
      shareLabels: false,
      netLines: 0,
    })
  }
  const startEdit = () => {
    const rest = data.parts.find((p) => p.remainder)
    setUndo(null)
    setDraft({
      rows: rowsOf(data.parts, comma),
      remainderCategory: rest?.category ?? fallback,
      ...sourceOf(data.parts),
      shareLabels: sharedNames(data),
      netLines: 0,
    })
  }

  return (
    <section data-testid="tx-split" aria-labelledby="tx-split-title">
      <h3 className="drawer-sec" id="tx-split-title">
        {t('split.title')}
        {split && (
          <span className="chip teal split-chip">{t('split.parts', { n: data.parts.length })}</span>
        )}
      </h3>
      {split && !draft && (
        <>
          <ul className="split-parts" data-testid="split-parts">
            {data.parts.map((p, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: parts are ordered and have no id of their own.
              <li key={i} data-testid="split-part" data-remainder={p.remainder || undefined}>
                <span className="split-part-what">
                  <strong>{cats.name(p.category)}</strong>
                  <span className="muted xsmall">
                    {p.label ?? (p.remainder ? t('split.remainder') : t('split.noLabel'))}
                  </span>
                </span>
                {p.person_id && personName(p.person_id) && (
                  <span className="chip" data-testid="split-person">
                    {personName(p.person_id)}
                  </span>
                )}
                {p.tax_tag && <span className="chip amber">{tm(`tag.${p.tax_tag}`)}</span>}
                <span className="num">{fmt.money(p.amount.amount, currency)}</span>
              </li>
            ))}
          </ul>
          {data.labels_hidden && (
            <p className="muted xsmall" data-testid="split-labels-hidden">
              {t('split.labelsHidden')}
            </p>
          )}
          {data.labels_mine && shared && (
            <p className="muted xsmall" data-testid="split-labels-state">
              {data.labels_shared ? t('split.labelsShared') : t('split.labelsPrivate')}{' '}
              <button
                type="button"
                className="btn ghost"
                disabled={busy}
                data-testid="split-share"
                onClick={() => share.mutate(!data.labels_shared)}
              >
                {data.labels_shared ? t('split.unshare') : t('split.share')}
              </button>
            </p>
          )}
          <p className="muted xsmall">{t('split.rulesNote')}</p>
          {data.can_edit && (
            <div className="money-actions">
              <button
                type="button"
                className="btn"
                disabled={busy}
                data-testid="split-edit"
                onClick={startEdit}
              >
                {t('split.edit')}
              </button>
              <button
                type="button"
                className="btn ghost"
                disabled={busy}
                data-testid="split-undo"
                title={
                  data.previous_category
                    ? t('split.undoHint', { category: cats.name(data.previous_category) })
                    : undefined
                }
                onClick={() => {
                  setUndo({ done: 'removed', before: data })
                  remove.mutate()
                }}
              >
                {t('split.undo')}
              </button>
            </div>
          )}
        </>
      )}
      {!split && !draft && (
        <>
          <p className="muted xsmall split-hint">{t('split.hint')}</p>
          <div className="money-actions">
            {data.suggestions.map((s) => (
              <button
                key={s.source_id}
                type="button"
                className="btn"
                disabled={busy}
                data-testid="split-from-receipt"
                onClick={() => startFrom(s)}
              >
                {t(s.is_mine === false ? 'split.fromReceiptOther' : 'split.fromReceipt', {
                  merchant: s.merchant,
                })}
              </button>
            ))}
            <button
              type="button"
              className="btn ghost"
              disabled={busy}
              data-testid="split-manual"
              onClick={startManual}
            >
              {t('split.manual')}
            </button>
          </div>
        </>
      )}
      {draft && (
        <SplitEditor
          draft={draft}
          setDraft={setDraft}
          total={total}
          currency={currency}
          cats={cats}
          shared={shared}
          meId={me?.id}
          partner={partner ? { id: partner.id, name: memberName(partner) } : undefined}
          hiddenLabels={data.labels_hidden}
          busy={busy}
          onSave={(body) => {
            setUndo({ done: 'saved', before: split ? data : null })
            save.mutate(body)
          }}
          onCancel={() => setDraft(null)}
        />
      )}
      {undo && !busy && !failed && (save.isSuccess || remove.isSuccess) && !draft && (
        <div className="notice" role="status" data-testid="split-done">
          <span className="split-row-text">
            {undo.done === 'saved' ? t('split.saved') : t('split.removed')}
          </span>
          <button
            type="button"
            className="btn"
            data-testid="split-revert"
            onClick={() => {
              const before = undo.before
              setUndo(null)
              save.reset()
              remove.reset()
              if (before && before.parts.length > 0) save.mutate(requestOf(before))
              else remove.mutate()
            }}
          >
            {t('split.revert')}
          </button>
        </div>
      )}
      {failed && (
        <div className="notice error" role="alert" data-testid="split-error">
          {t('split.failed', { reason: errorText(failed) })}
        </div>
      )}
    </section>
  )
}

function SplitEditor({
  draft,
  setDraft,
  total,
  currency,
  cats,
  shared,
  meId,
  partner,
  hiddenLabels,
  busy,
  onSave,
  onCancel,
}: {
  draft: Draft
  setDraft: (d: Draft | null) => void
  total: number
  currency: string
  cats: Categories
  shared: boolean
  meId: string | undefined
  partner: { id: string; name: string } | undefined
  hiddenLabels: boolean
  busy: boolean
  onSave: (body: SplitRequest) => void
  onCancel: () => void
}) {
  const t = useT(splitMessages)
  const tm = useT(moneyMessages)
  const { fmt } = useLocale()
  const update = (key: number, patch: Partial<Row>) =>
    setDraft({ ...draft, rows: draft.rows.map((r) => (r.key === key ? { ...r, ...patch } : r)) })
  const cents = draft.rows.map((r) => toCents(r.amount))
  const invalid = draft.rows.some((r, i) => !r.category || cents[i] === null || cents[i] === 0)
  const sum = cents.reduce<number>((s, c) => s + (c ?? 0), 0)
  const rest = total - sum
  const parts = draft.rows.length + (rest !== 0 ? 1 : 0)
  const canSave =
    !busy && !invalid && rest >= 0 && parts >= 2 && (rest === 0 || !!draft.remainderCategory)

  const submit = () => {
    const body: SplitRequest = {
      parts: draft.rows.map((r, i) => ({
        category: r.category,
        amount: fromCents(-(cents[i] ?? 0)),
        ...(r.tag ? { tax_tag: r.tag } : {}),
        ...(r.person ? { person_id: r.person } : {}),
        ...(r.label.trim() ? { label: r.label.trim() } : {}),
        ...(r.itemIndex !== undefined && r.label.trim() ? { item_index: r.itemIndex } : {}),
      })),
      share_labels: shared && draft.shareLabels,
    }
    if (rest !== 0)
      body.parts.push({
        category: draft.remainderCategory,
        amount: fromCents(-rest),
        remainder: true,
      })
    if (draft.source && draft.source !== 'manual' && draft.sourceId) {
      body.source = draft.source
      body.source_id = draft.sourceId
    }
    onSave(body)
  }

  return (
    <form
      className="split-editor"
      data-testid="split-editor"
      onSubmit={(e) => {
        e.preventDefault()
        if (canSave) submit()
      }}
    >
      {draft.exceeds && (
        <p className="notice" data-testid="split-exceeds">
          {t('split.exceeds', { amount: fmt.money(draft.exceeds.amount, currency) })}
        </p>
      )}
      {draft.netLines > 0 && (
        <p className="muted xsmall">{t('split.netLines', { n: draft.netLines })}</p>
      )}
      {hiddenLabels && <p className="muted xsmall">{t('split.labelsHidden')}</p>}
      {draft.rows.map((r, i) => (
        <fieldset key={r.key} className="split-row" data-testid="split-row">
          <legend className="visually-hidden">{t('split.part', { n: i + 1 })}</legend>
          <div className="split-row-main">
            <CategorySelect
              cats={cats}
              value={r.category}
              placeholder={t('split.category')}
              testId="split-row-category"
              onChange={(v) => update(r.key, { category: v })}
            />
            <input
              className="fld split-amount num"
              inputMode="decimal"
              aria-label={t('split.amount')}
              value={r.amount}
              data-testid="split-row-amount"
              onChange={(e) => update(r.key, { amount: e.target.value })}
            />
            <button
              type="button"
              className="btn icon ghost"
              aria-label={t('split.removePart')}
              title={t('split.removePart')}
              data-testid="split-row-remove"
              onClick={() =>
                setDraft({ ...draft, rows: draft.rows.filter((x) => x.key !== r.key) })
              }
            >
              ×
            </button>
          </div>
          <div className="split-row-more">
            <input
              className="fld"
              aria-label={t('split.label')}
              placeholder={t('split.labelPlaceholder')}
              maxLength={200}
              value={r.label}
              data-testid="split-row-label"
              onChange={(e) => update(r.key, { label: e.target.value })}
            />
            {shared && meId && partner && (
              <select
                className="fld"
                aria-label={t('split.person')}
                value={r.person}
                data-testid="split-row-person"
                onChange={(e) => update(r.key, { person: e.target.value })}
              >
                <option value="">{t('split.joint')}</option>
                <option value={meId}>{t('split.me')}</option>
                <option value={partner.id}>{partner.name}</option>
              </select>
            )}
            <select
              className="fld"
              aria-label={t('split.taxTag')}
              value={r.tag}
              data-testid="split-row-tag"
              onChange={(e) => update(r.key, { tag: e.target.value as TaxTag | '' })}
            >
              <option value="">{t('split.taxDefault')}</option>
              {TAX_TAGS.map((x) => (
                <option key={x} value={x}>
                  {tm(`tag.${x}`)}
                </option>
              ))}
            </select>
          </div>
        </fieldset>
      ))}
      <div className="money-actions">
        <button
          type="button"
          className="btn ghost"
          data-testid="split-add"
          onClick={() =>
            setDraft({
              ...draft,
              rows: [
                ...draft.rows,
                { key: nextKey++, category: '', label: '', amount: '', person: '', tag: '' },
              ],
            })
          }
        >
          {t('split.addPart')}
        </button>
      </div>
      <div className="split-rest" data-testid="split-remainder">
        {rest > 0 ? (
          <>
            <span className="muted xsmall">{t('split.remainder')}</span>
            <div className="split-row-main">
              <CategorySelect
                cats={cats}
                value={draft.remainderCategory}
                placeholder={t('split.category')}
                testId="split-remainder-category"
                onChange={(v) => setDraft({ ...draft, remainderCategory: v })}
              />
              <span className="num split-amount">{fmt.money(fromCents(rest), currency)}</span>
            </div>
          </>
        ) : rest === 0 ? (
          <span className="muted xsmall">{t('split.remainderNone')}</span>
        ) : (
          <span className="notice error" role="alert" data-testid="split-over">
            {t('split.over', { amount: fmt.money(fromCents(-rest), currency) })}
          </span>
        )}
      </div>
      {shared && draft.rows.some((r) => r.label.trim()) && (
        <label className="field xsmall">
          <input
            type="checkbox"
            checked={draft.shareLabels}
            data-testid="split-share-labels"
            onChange={(e) => setDraft({ ...draft, shareLabels: e.target.checked })}
          />
          {t('split.shareLabels')}
        </label>
      )}
      <div className="drawer-actions">
        <button type="submit" className="btn pri" disabled={!canSave} data-testid="split-save">
          {t('split.save')}
        </button>
        <button type="button" className="btn" onClick={onCancel}>
          {t('split.cancel')}
        </button>
      </div>
    </form>
  )
}
