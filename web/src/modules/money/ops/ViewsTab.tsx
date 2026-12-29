import './ops.css'
import type { JsonObject } from '@bufbuild/protobuf'
import { createClient } from '@connectrpc/connect'
import {
  useInfiniteQuery as useRpcInfiniteQuery,
  useMutation as useRpcMutation,
  useQuery as useRpcQuery,
  useTransport,
} from '@connectrpc/connect-query'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useMemo, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { listScope } from '../../../api/listScope.ts'
import { enumOf } from '../../../api/restShape.ts'
import { useRpcClient } from '../../../api/rpcClient.ts'
import { svcKey } from '../../../api/rpcKeys.ts'
import { useScope } from '../../../app/scope.tsx'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  DocTypeFilterSchema,
  DocumentService,
} from '../../../gen/lifeholder/documents/v1/documents_pb.ts'
import { AccountService } from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { TransactionService } from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import {
  SavedViewService,
  ViewModule as ViewModuleEnum,
} from '../../../gen/lifeholder/finance/v1/views_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { DateInput } from '../../../ui/DateInputs.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { question, useConfirm } from '../../../ui/kit/Dialog.tsx'
import { SegmentedControl } from '../../../ui/kit/SegmentedControl.tsx'
import { CasesService, ItemKind, useInvalidateCases } from '../../tasks/cases.ts'
import { TAX_TAGS } from '../financeApi.ts'
import { messages as moneyMessages } from '../i18n.ts'
import { bookingPeriod, moneyHref } from '../links.ts'
import { CategorySelect, useCategories, useErrorText } from '../shared.tsx'
import { TxTable } from '../TxTable.tsx'
import { BulkBar } from './BulkBar.tsx'
import { opsMessages } from './i18n.ts'
import {
  type BookingFilter,
  cleanFilter,
  type DocBulkPatch,
  type DocBulkResult,
  documentsCsv,
  exportCsv as exportBookings,
  opsKeys,
  type SavedView,
  saveBlob,
  toFilter,
  type ViewModule,
} from './opsApi.ts'

const MODULE: Record<ViewModule, ViewModuleEnum> = {
  bookings: ViewModuleEnum.BOOKINGS,
  documents: ViewModuleEnum.DOCUMENTS,
}

type DocQuery = Record<string, string | boolean>

const DOC_TYPES = [
  'receipt',
  'invoice',
  'bank_letter',
  'tax_notice',
  'insurance',
  'contract',
  'payslip',
  'broker_statement',
  'other',
  'unknown',
] as const

// «Виды» (§9.57): exact filters over bookings or documents, saved under a name, pinned on the
// overview, exported as CSV, and the selection changed in bulk.
export function ViewsTab() {
  const t = useT(opsMessages)
  const [params, setParams] = useSearchParams()
  const module: ViewModule = params.get('kind') === 'documents' ? 'documents' : 'bookings'
  const viewId = params.get('view')
  const viewsQ = useRpcQuery(SavedViewService.method.listSavedViews, { module: MODULE[module] })
  const views = { ...viewsQ, data: viewsQ.data?.views }
  const current = (views.data ?? []).find((v) => v.id === viewId) ?? null
  const pick = (next: { kind?: ViewModule; view?: string | null }) => {
    const p = new URLSearchParams(params)
    if (next.kind) {
      if (next.kind === 'documents') p.set('kind', 'documents')
      else p.delete('kind')
      p.delete('view')
    }
    if (next.view !== undefined) {
      if (next.view) p.set('view', next.view)
      else p.delete('view')
    }
    setParams(p)
  }
  return (
    <div data-testid="views-tab">
      <section className="card">
        <div className="ops-row ops-head">
          <h2 className="ops-flush">{t('views.title')}</h2>
          <SegmentedControl
            label={t('views.kind')}
            size="sm"
            options={(['bookings', 'documents'] as const).map((k) => ({
              value: k,
              label: t(`views.kind.${k}`),
              testId: `views-kind-${k}`,
            }))}
            value={module}
            onChange={(k) => pick({ kind: k })}
          />
        </div>
        <p className="muted xsmall">{t(`views.hint.${module}`)}</p>
        {(views.data ?? []).length > 0 ? (
          <ul className="ops-views" data-testid="views-list">
            {(views.data ?? []).map((v) => (
              <li key={v.id}>
                <button
                  type="button"
                  className={`btn${v.id === viewId ? ' sel' : ''}`}
                  aria-pressed={v.id === viewId}
                  data-testid="view-chip"
                  onClick={() => pick({ view: v.id === viewId ? null : v.id })}
                >
                  {v.pinned ? '★ ' : ''}
                  {v.name}
                  {!v.isMine ? ` · ${t('views.shared')}` : ''}
                </button>
              </li>
            ))}
          </ul>
        ) : (
          views.isSuccess && <p className="muted xsmall">{t('views.none')}</p>
        )}
        {viewId && views.isSuccess && !current && (
          <div className="notice" role="status" data-testid="view-missing">
            <span className="grow">{t('views.missing')}</span>
            <button type="button" className="btn" onClick={() => pick({ view: null })}>
              {t('views.missingReset')}
            </button>
          </div>
        )}
      </section>
      {module === 'bookings' ? (
        <BookingsView
          key={current?.id ?? 'new'}
          view={current}
          onSaved={(id) => pick({ view: id })}
        />
      ) : (
        <DocumentsView
          key={current?.id ?? 'new'}
          view={current}
          onSaved={(id) => pick({ view: id })}
        />
      )}
    </div>
  )
}

// Save / update / pin / share / delete the view being edited.
function ViewActions({
  module,
  view,
  filter,
  onSaved,
  onExport,
  exporting,
}: {
  module: ViewModule
  view: SavedView | null
  filter: Record<string, unknown>
  onSaved: (id: string | null) => void
  onExport: () => void
  exporting: boolean
}) {
  const { confirm, dialog } = useConfirm()
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const client = useRpcClient(SavedViewService)
  const queryClient = useQueryClient()
  const [name, setName] = useState(view?.name ?? '')
  const [pinned, setPinned] = useState(view?.pinned ?? false)
  const [shared, setShared] = useState(view?.visibility === Visibility.HOUSEHOLD)
  const mine = !view || view.isMine
  const invalidate = () => queryClient.invalidateQueries({ queryKey: svcKey(SavedViewService) })
  const save = useMutation({
    mutationFn: async () => {
      const visibility = shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE
      const body = { name: name.trim(), filter: filter as JsonObject, pinned, visibility }
      const res = view?.isMine
        ? await client.updateSavedView({ id: view.id, ...body })
        : await client.createSavedView({ module: MODULE[module], ...body })
      return res.view?.id ?? null
    },
    onSuccess: (id) => onSaved(id),
    onSettled: invalidate,
  })
  const del = useMutation({
    mutationFn: (id: string) => client.deleteSavedView({ id }),
    onSuccess: () => onSaved(null),
    onSettled: invalidate,
  })
  return (
    <div className="ops-row" data-testid="view-actions">
      {mine && (
        <>
          <label className="field grow ops-view-name">
            {t('views.name')}
            <input
              className="fld"
              value={name}
              maxLength={80}
              data-testid="view-name"
              placeholder={
                module === 'documents' ? t('views.namePlaceholderDocs') : t('views.namePlaceholder')
              }
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label className="field">
            <span>
              <input
                type="checkbox"
                checked={pinned}
                data-testid="view-pinned"
                onChange={(e) => setPinned(e.target.checked)}
              />{' '}
              {t('views.pin')}
            </span>
          </label>
          <label className="field">
            <span>
              <input
                type="checkbox"
                checked={shared}
                data-testid="view-shared"
                onChange={(e) => setShared(e.target.checked)}
              />{' '}
              {t('views.share')}
            </span>
          </label>
          <button
            type="button"
            className="btn pri"
            disabled={!name.trim() || save.isPending}
            data-testid="view-save"
            onClick={() => save.mutate()}
          >
            {view ? t('views.update') : t('views.save')}
          </button>
          {view && (
            <button
              type="button"
              className="btn ghost"
              disabled={del.isPending}
              data-testid="view-delete"
              onClick={() =>
                confirm({
                  ...question(t('views.confirmDelete', { name: view.name })),
                  icon: <Icon name="trash" />,
                  onConfirm: () => del.mutateAsync(view.id),
                })
              }
            >
              {t('views.delete')}
            </button>
          )}
        </>
      )}
      {dialog}
      <button
        type="button"
        className="btn"
        disabled={exporting}
        data-testid="view-export"
        onClick={onExport}
      >
        {t('views.export')}
      </button>
      {save.isSuccess && (
        <span className="muted xsmall" role="status">
          {t('views.saved')}
        </span>
      )}
      {(save.isError || del.isError) && (
        <div className="notice error ops-full" role="alert">
          {errorText(save.error ?? del.error)}
        </div>
      )}
    </div>
  )
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

// ---- bookings ----

function BookingsView({
  view,
  onSaved,
}: {
  view: SavedView | null
  onSaved: (id: string | null) => void
}) {
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const navigate = useNavigate()
  const cats = useCategories()
  const id = useId()
  const accountsQ = useRpcQuery(AccountService.method.listAccounts, { scope: listScope[scope] })
  const accounts = accountsQ.data?.accounts
  const initial = (view?.filter ?? {}) as BookingFilter
  const [draft, setDraft] = useState<BookingFilter>(initial)
  const [applied, setApplied] = useState<BookingFilter>(initial)
  const filter = useMemo(() => cleanFilter({ ...applied, scope }), [applied, scope])
  const list = useRpcInfiniteQuery(
    TransactionService.method.searchTransactions,
    { filter: toFilter(filter), pageSize: 200, pageToken: '' },
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
    },
  )
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.transactions) ?? [], [list.data])
  const totals = list.data?.pages[0]?.totals
  const accountMap = useMemo(() => new Map((accounts ?? []).map((a) => [a.id, a])), [accounts])
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const toggle = (txId: string) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(txId)) next.delete(txId)
      else next.add(txId)
      return next
    })
  const toggleAll = () =>
    setSelected((prev) =>
      items.every((x) => prev.has(x.id)) ? new Set() : new Set(items.map((x) => x.id)),
    )
  const exp = useMutation({
    mutationFn: () => exportBookings(filter, view?.name),
    onSuccess: (blob) =>
      saveBlob(blob, `lifeholder-${(view?.name ?? 'bookings').replace(/[^\w-]+/g, '-')}.csv`),
  })
  const set = (patch: { [K in keyof BookingFilter]?: BookingFilter[K] | undefined }) =>
    setDraft((d) => cleanFilter({ ...d, ...patch } as BookingFilter))
  const stored = cleanFilter({ ...applied })
  return (
    <section className="card" data-testid="views-bookings">
      <form
        className="ops-filters"
        onSubmit={(e) => {
          e.preventDefault()
          setApplied(draft)
          setSelected(new Set())
        }}
      >
        <label className="field">
          {t('f.counterparty')}
          <input
            className="fld"
            value={str(draft.counterparty)}
            maxLength={100}
            data-testid="f-counterparty"
            onChange={(e) => set({ counterparty: e.target.value })}
          />
        </label>
        <label className="field">
          {t('f.iban')}
          <input
            className="fld"
            value={str(draft.iban)}
            maxLength={40}
            onChange={(e) => set({ iban: e.target.value })}
          />
        </label>
        <label className="field" htmlFor={`${id}-from`}>
          {t('f.from')}
          <DateInput
            id={`${id}-from`}
            className="fld"
            value={str(draft.from)}
            data-testid="f-from"
            onChange={(e) => set({ from: e.target.value })}
          />
        </label>
        <label className="field" htmlFor={`${id}-to`}>
          {t('f.to')}
          <DateInput
            id={`${id}-to`}
            className="fld"
            value={str(draft.to)}
            data-testid="f-to"
            onChange={(e) => set({ to: e.target.value })}
          />
        </label>
        <label className="field">
          {t('f.direction')}
          <select
            className="fld"
            value={str(draft.direction)}
            data-testid="f-direction"
            onChange={(e) =>
              set({ direction: (e.target.value || undefined) as BookingFilter['direction'] })
            }
          >
            <option value="">{t('f.any')}</option>
            <option value="out">{t('f.out')}</option>
            <option value="in">{t('f.in')}</option>
          </select>
        </label>
        <label className="field">
          {t('f.amountMin')}
          <input
            className="fld num"
            inputMode="decimal"
            value={str(draft.amount_min)}
            data-testid="f-amount-min"
            onChange={(e) => set({ amount_min: e.target.value })}
          />
        </label>
        <label className="field">
          {t('f.amountMax')}
          <input
            className="fld num"
            inputMode="decimal"
            value={str(draft.amount_max)}
            onChange={(e) => set({ amount_max: e.target.value })}
          />
        </label>
        <label className="field" htmlFor={`${id}-cat`}>
          {t('f.category')}
          <CategorySelect
            id={`${id}-cat`}
            cats={cats}
            value={str(draft.category)}
            onChange={(category) => set({ category })}
            placeholder={t('f.any')}
          />
        </label>
        <label className="field">
          {t('f.taxTag')}
          <select
            className="fld"
            value={str(draft.tax_tag)}
            onChange={(e) => set({ tax_tag: e.target.value })}
          >
            <option value="">{t('f.any')}</option>
            <option value="none">{t('f.noTag')}</option>
            {TAX_TAGS.map((x) => (
              <option key={x} value={x}>
                {tm(`tag.${x}`)}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          {t('f.receipt')}
          <select
            className="fld"
            value={draft.has_receipt === undefined ? '' : draft.has_receipt ? 'yes' : 'no'}
            data-testid="f-receipt"
            onChange={(e) =>
              set({ has_receipt: e.target.value === '' ? undefined : e.target.value === 'yes' })
            }
          >
            <option value="">{t('f.any')}</option>
            <option value="yes">{t('f.withReceipt')}</option>
            <option value="no">{t('f.noReceipt')}</option>
          </select>
        </label>
        <label className="field">
          {t('f.account')}
          <select
            className="fld"
            value={str(draft.account_id)}
            onChange={(e) => set({ account_id: e.target.value })}
          >
            <option value="">{t('f.any')}</option>
            {(accounts ?? []).map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          {t('f.q')}
          <input
            className="fld"
            value={str(draft.q)}
            maxLength={100}
            onChange={(e) => set({ q: e.target.value })}
          />
        </label>
        <button type="submit" className="btn pri" data-testid="f-apply">
          {t('f.apply')}
        </button>
      </form>
      {totals && (
        <div className="ops-totals" data-testid="view-totals" role="status">
          <span>{t('totals.count', { n: totals.count })}</span>
          <span>
            {t('totals.sum', {
              amount: fmt.money(totals.sum?.amount ?? '0', totals.sum?.currency || 'EUR'),
            })}
          </span>
          <span className="muted">
            {t('totals.split', {
              income: fmt.money(totals.income?.amount ?? '0', totals.sum?.currency || 'EUR'),
              expenses: fmt.money(totals.expenses?.amount ?? '0', totals.sum?.currency || 'EUR'),
            })}
          </span>
        </div>
      )}
      <ViewActions
        module="bookings"
        view={view}
        filter={stored as Record<string, unknown>}
        onSaved={onSaved}
        onExport={() => exp.mutate()}
        exporting={exp.isPending}
      />
      {exp.isError && <div className="notice error">{errorText(exp.error)}</div>}
      {list.isPending ? (
        <p className="muted small">{tm('list.loading')}</p>
      ) : list.isError ? (
        <div className="notice error" role="alert">
          {errorText(list.error)}
        </div>
      ) : items.length === 0 ? (
        <p className="muted small" data-testid="view-empty">
          {t('views.empty')}
        </p>
      ) : (
        <>
          <TxTable
            t={tm}
            cats={cats}
            items={items}
            accounts={accountMap}
            selectedId={null}
            focusId={null}
            withYear
            onOpen={(txId) => {
              const x = items.find((i) => i.id === txId)
              navigate(
                moneyHref({ tx: txId, period: x ? bookingPeriod(x.bookingDate) : 'all' }, scope),
              )
            }}
            onFocusRow={() => {}}
            selected={selected}
            onToggleSelect={toggle}
            onToggleAll={toggleAll}
          />
          {list.hasNextPage && (
            <button
              type="button"
              className="btn"
              disabled={list.isFetchingNextPage}
              onClick={() => void list.fetchNextPage()}
            >
              {tm('list.more')}
            </button>
          )}
        </>
      )}
      <BulkBar selected={[...selected]} cats={cats} onClear={() => setSelected(new Set())} />
    </section>
  )
}

// ---- documents ----

// At most this many pages of 100 are loaded (the bulk edit takes 200 at once; the export what is
// shown). total is always the server's count over all pages, so a capped list says so.
export const DOC_PAGES = 5

export interface DocPage<T> {
  items: T[]
  total: number
  next_cursor?: string | null | undefined
}

export async function loadDocumentPages<T>(
  fetchPage: (cursor: string | undefined) => Promise<DocPage<T>>,
): Promise<{ items: T[]; total: number; truncated: boolean }> {
  const items: T[] = []
  let cursor: string | undefined
  let total = 0
  for (let i = 0; i < DOC_PAGES; i++) {
    const page = await fetchPage(cursor)
    items.push(...page.items)
    total = page.total
    cursor = page.next_cursor ?? undefined
    if (!cursor) break
  }
  return { items, total: Math.max(total, items.length), truncated: cursor !== undefined }
}

// An amount as typed («12,50») as the request's decimal.
const decimal = (v: string | boolean | undefined) =>
  typeof v === 'string' && v.trim() ? v.trim().replace(',', '.') : undefined

// The saved filter keeps the REST list's names (q, type, merchant, from, to, amount_min,
// amount_max); the pages come from lifeholder.documents.v1, under the service's key so document.*
// events refresh them.
function useDocumentsList(query: DocQuery, enabled: boolean) {
  const transport = useTransport()
  const { scope } = useScope()
  return useQuery({
    queryKey: opsKeys.documents(scope, query),
    enabled,
    queryFn: () => {
      const docs = createClient(DocumentService, transport)
      const str = (k: string) => (typeof query[k] === 'string' ? (query[k] as string) : '')
      const min = decimal(query.amount_min)
      const max = decimal(query.amount_max)
      return loadDocumentPages(async (cursor) => {
        const r = await docs.listDocuments({
          scope: listScope[scope],
          q: str('q'),
          type: enumOf(DocTypeFilterSchema, str('type')) ?? 0,
          merchant: str('merchant'),
          from: str('from'),
          to: str('to'),
          ...(min ? { amountMin: min } : {}),
          ...(max ? { amountMax: max } : {}),
          pageSize: 100,
          ...(cursor ? { pageToken: cursor } : {}),
        })
        return {
          items: r.items,
          total: r.page?.totalSize ?? 0,
          next_cursor: r.page?.nextPageToken || null,
        }
      })
    },
  })
}

function DocumentsView({
  view,
  onSaved,
}: {
  view: SavedView | null
  onSaved: (id: string | null) => void
}) {
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const { fmt } = useLocale()
  const documents = useRpcClient(DocumentService)
  const queryClient = useQueryClient()
  const initial = (view?.filter ?? {}) as DocQuery
  const [draft, setDraft] = useState<DocQuery>(initial)
  const [applied, setApplied] = useState<DocQuery>(initial)
  const docs = useDocumentsList(applied, true)
  const id = useId()
  const items = docs.data?.items ?? []
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [location, setLocation] = useState('')
  const [caseId, setCaseId] = useState('')
  const [result, setResult] = useState<string>('')
  const cases = useRpcQuery(CasesService.method.listCases, {})
  const addToCase = useRpcMutation(CasesService.method.addCaseItem)
  const invalidateCases = useInvalidateCases()
  const set = (k: string, v: string | boolean | undefined) =>
    setDraft((d) => {
      const n = { ...d }
      if (v === undefined || v === '') delete n[k]
      else n[k] = v
      return n
    })
  const toggle = (docId: string) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(docId)) next.delete(docId)
      else next.add(docId)
      return next
    })
  const summarize = (r: DocBulkResult) =>
    [
      t('docs.done', { n: r.changed }),
      r.unchanged > 0 ? t('bulk.skip.unchanged', { n: r.unchanged }) : '',
      r.forbidden > 0 ? t('bulk.skip.forbidden', { n: r.forbidden }) : '',
    ]
      .filter(Boolean)
      .join(' · ')
  const after = () => {
    setSelected(new Set())
    void queryClient.invalidateQueries({ queryKey: svcKey(DocumentService) })
  }
  const bulk = useMutation({
    mutationFn: (patch: DocBulkPatch) =>
      documents.bulkUpdateDocuments({ ...patch, ids: [...selected] }),
    onSuccess: (r) => {
      setResult(summarize(r))
      after()
    },
  })
  const toCase = useMutation({
    mutationFn: async () => {
      let n = 0
      for (const docId of selected) {
        await addToCase.mutateAsync({ id: caseId, kind: ItemKind.DOCUMENT, subjectId: docId })
        n++
      }
      return n
    },
    onSuccess: (n) => {
      setResult(t('docs.toCaseDone', { n }))
      after()
      void invalidateCases()
    },
  })
  const exportCsv = () => {
    const head = [
      t('docs.col.date'),
      t('docs.col.title'),
      t('docs.col.type'),
      t('docs.col.issuer'),
      t('docs.col.total'),
      t('docs.col.currency'),
      t('docs.col.paper'),
    ]
    const rows = items.map((d) => [
      d.effectiveDate,
      d.title,
      d.docType ?? '',
      d.issuer ?? '',
      d.total?.amount ?? '',
      d.total?.currency || (d.currency ?? ''),
      d.originalLocation ?? '',
    ])
    saveBlob(
      documentsCsv(head, rows),
      `lifeholder-${(view?.name ?? 'documents').replace(/[^\w-]+/g, '-')}.csv`,
    )
  }
  const mineSelected = items.filter((d) => selected.has(d.id) && d.isMine).length
  return (
    <section className="card" data-testid="views-documents">
      <form
        className="ops-filters"
        onSubmit={(e) => {
          e.preventDefault()
          setApplied(draft)
          setSelected(new Set())
        }}
      >
        <label className="field">
          {t('f.q')}
          <input
            className="fld"
            value={str(draft.q)}
            maxLength={100}
            data-testid="d-q"
            onChange={(e) => set('q', e.target.value)}
          />
        </label>
        <label className="field">
          {t('docs.type')}
          <select
            className="fld"
            value={str(draft.type)}
            onChange={(e) => set('type', e.target.value)}
          >
            <option value="">{t('f.any')}</option>
            {DOC_TYPES.map((x) => (
              <option key={x} value={x}>
                {t(`docs.type.${x}`)}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          {t('docs.merchant')}
          <input
            className="fld"
            value={str(draft.merchant)}
            maxLength={100}
            onChange={(e) => set('merchant', e.target.value)}
          />
        </label>
        <label className="field" htmlFor={`${id}-from`}>
          {t('f.from')}
          <DateInput
            id={`${id}-from`}
            className="fld"
            value={str(draft.from)}
            onChange={(e) => set('from', e.target.value)}
          />
        </label>
        <label className="field" htmlFor={`${id}-to`}>
          {t('f.to')}
          <DateInput
            id={`${id}-to`}
            className="fld"
            value={str(draft.to)}
            onChange={(e) => set('to', e.target.value)}
          />
        </label>
        <label className="field">
          {t('f.amountMin')}
          <input
            className="fld num"
            inputMode="decimal"
            value={str(draft.amount_min)}
            onChange={(e) => set('amount_min', e.target.value)}
          />
        </label>
        <label className="field">
          {t('f.amountMax')}
          <input
            className="fld num"
            inputMode="decimal"
            value={str(draft.amount_max)}
            onChange={(e) => set('amount_max', e.target.value)}
          />
        </label>
        <button type="submit" className="btn pri" data-testid="d-apply">
          {t('f.apply')}
        </button>
      </form>
      {docs.data && (
        <p className="ops-totals" role="status" data-testid="docs-total">
          {docs.data.truncated
            ? t('docs.totalCapped', { n: docs.data.total, shown: items.length })
            : t('docs.total', { n: docs.data.total })}
        </p>
      )}
      <ViewActions
        module="documents"
        view={view}
        filter={applied}
        onSaved={onSaved}
        onExport={exportCsv}
        exporting={false}
      />
      {docs.isPending ? (
        <p className="muted small">{tm('list.loading')}</p>
      ) : docs.isError ? (
        <div className="notice error" role="alert">
          {errorText(docs.error)}
        </div>
      ) : items.length === 0 ? (
        <p className="muted small">{t('views.empty')}</p>
      ) : (
        <ul className="ops-doc-list" data-testid="docs-list">
          {items.map((d) => (
            <li key={d.id}>
              <input
                type="checkbox"
                aria-label={t('docs.select', { title: d.title })}
                checked={selected.has(d.id)}
                data-testid="doc-select"
                onChange={() => toggle(d.id)}
              />
              <span className="grow">
                {d.title}
                <span className="muted xsmall">
                  {' · '}
                  {fmt.date(d.effectiveDate)}
                  {d.issuer ? ` · ${d.issuer}` : ''}
                  {d.originalLocation ? ` · ${d.originalLocation}` : ''}
                  {d.visibility === Visibility.HOUSEHOLD ? ` · ${t('views.shared')}` : ''}
                </span>
              </span>
              {d.total?.amount && (
                <span className="num">
                  {fmt.money(d.total.amount, d.total.currency || d.currency || 'EUR')}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      <div className="ops-bulk" data-testid="docs-bulk">
        {selected.size > 0 ? (
          <>
            <strong className="small">{t('bulk.selected', { n: selected.size })}</strong>
            {mineSelected < selected.size && (
              <span className="muted xsmall">
                {t('docs.notMine', { n: selected.size - mineSelected })}
              </span>
            )}
            <button
              type="button"
              className="btn"
              disabled={bulk.isPending}
              data-testid="docs-share"
              onClick={() => bulk.mutate({ visibility: Visibility.HOUSEHOLD })}
            >
              {t('docs.share')}
            </button>
            <button
              type="button"
              className="btn"
              disabled={bulk.isPending}
              onClick={() => bulk.mutate({ visibility: Visibility.PRIVATE })}
            >
              {t('docs.unshare')}
            </button>
            <input
              className="fld"
              value={location}
              maxLength={200}
              aria-label={t('docs.paper')}
              placeholder={t('docs.paperPlaceholder')}
              data-testid="docs-paper"
              onChange={(e) => setLocation(e.target.value)}
            />
            <button
              type="button"
              className="btn"
              disabled={bulk.isPending}
              data-testid="docs-paper-set"
              onClick={() => bulk.mutate({ originalLocation: location })}
            >
              {location ? t('docs.paperSet') : t('docs.paperClear')}
            </button>
            {(cases.data?.items ?? []).length > 0 && (
              <>
                <select
                  className="fld"
                  aria-label={t('docs.case')}
                  value={caseId}
                  data-testid="docs-case"
                  onChange={(e) => setCaseId(e.target.value)}
                >
                  <option value="">{t('docs.case')}</option>
                  {(cases.data?.items ?? []).map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.title}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  className="btn"
                  disabled={!caseId || toCase.isPending}
                  data-testid="docs-case-add"
                  onClick={() => toCase.mutate()}
                >
                  {t('docs.toCase')}
                </button>
              </>
            )}
          </>
        ) : (
          <span className="muted small">{t('docs.bulkNone')}</span>
        )}
        {result && (
          <span className="small" role="status" data-testid="docs-result">
            {result}
          </span>
        )}
        {(bulk.isError || toCase.isError) && (
          <div className="notice error ops-full" role="alert">
            {errorText(bulk.error ?? toCase.error)}
          </div>
        )}
      </div>
    </section>
  )
}
