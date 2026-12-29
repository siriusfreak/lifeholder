import { useInfiniteQuery, useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type DragEvent, useEffect, useMemo, useRef, useState } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import { useDensity } from '../../app/density.tsx'
import { links } from '../../app/links.ts'
import { useScope } from '../../app/scope.tsx'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { PapersHeader } from '../../components/papers/PapersHeader.tsx'
import { ListScope, Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Document,
  DocumentService,
  DocumentStatus,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { DriveService } from '../../gen/lifeholder/drive/v1/drive_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { type BulkAction, BulkBar } from '../../ui/kit/BulkBar.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { MenuButton, MenuItem } from '../../ui/kit/Menu.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  type RecordSort,
} from '../../ui/kit/RecordTracker.tsx'
import { toast } from '../../ui/kit/Toast.tsx'
import { useListKeyboard } from '../../ui/useListKeyboard.ts'
import { ShareLauncher } from '../share/action.tsx'
import { DocFilters } from './DocFilters.tsx'
import s from './documents.module.css'
import { messages } from './i18n.ts'
import { DOCUMENTS_PLAN_KINDS } from './kinds.ts'
import { type DocParams, legacyListTarget, UNPARSED_PATH, useDocParams } from './params.ts'
import { DateText, FileIcon, RowChips, Snippet, type T, Who } from './parts.tsx'
import { useUploadDocument } from './upload.ts'
import {
  combinable,
  combinedUrl,
  countText,
  LIST_URL_KEY,
  pickedDoc,
  type SortName,
  typeKey,
  VIS_ENUM,
} from './view.ts'

const PAGE = 50
// GET /api/documents/combined takes up to ten documents.
const COMBINE_MAX = 10
const ACCEPT = '.pdf,.jpg,.jpeg,.png,.heic,.csv,.xml,.sta,.mt940,.txt'

interface UploadItem {
  id: number
  name: string
  state: 'uploading' | 'done' | 'error'
  // 0..100 while the body is being sent, when the transport reports progress.
  pct?: number
  reason?: string
}

// «Бумаги и дела → Документы» (papers/documents-list.html): what needs doing and the key figures,
// one filter bar, then the documents by month as a working table (density, J/K, X to select,
// ↵ opens the document's page). An old address of the list (?filter=, ?view=grid, ?doc=) is
// rewritten first.
export function DocumentsPage() {
  const { search, hash } = useLocation()
  const legacy = legacyListTarget(search)
  if (legacy !== null) return <Navigate to={`${legacy}${hash}`} replace />
  return <Documents />
}

function Documents() {
  const t = useT(messages)
  const { locale } = useLocale()
  const { scope } = useScope()
  const ls = listScope[scope]
  const dp = useDocParams()
  const navigate = useNavigate()
  const location = useLocation()
  const searchRef = useRef<HTMLInputElement>(null)
  const [helpOpen, setHelpOpen] = useState(false)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const { density, setDensity } = useDensity()
  // The list's own keys (J/K, ↵, X) are the table's; / and ? reach the search and its help.
  useListKeyboard({
    ids: [],
    activeId: null,
    onMove: () => undefined,
    onOpen: () => undefined,
    focusSearch: () => searchRef.current?.focus(),
    openHelp: () => setHelpOpen(true),
  })

  // Remember where the list was, for the document page's way back.
  useEffect(() => {
    try {
      sessionStorage.setItem(LIST_URL_KEY, location.pathname + location.search)
    } catch {
      // Storage blocked: «back» then goes to the plain list.
    }
  }, [location.pathname, location.search])

  const list = useInfiniteQuery(
    DocumentService.method.listDocuments,
    { ...dp.request(ls), pageSize: PAGE, pageToken: '' },
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
      placeholderData: (prev) => prev,
    },
  )
  const facets = useQuery(
    DocumentService.method.getDocumentFacets,
    { scope: ls },
    { staleTime: 60_000 },
  )
  const docs = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data])
  const total = list.data?.pages[0]?.page?.totalSize ?? 0

  // A selection keeps only rows still on the list.
  useEffect(() => {
    setSelected((prev) => {
      const ids = new Set(docs.map((d) => d.id))
      const next = new Set([...prev].filter((id) => ids.has(id)))
      return next.size === prev.size ? prev : next
    })
  }, [docs])

  const open = (id: string) =>
    navigate(links.document(id, { q: dp.q }), { state: { fromList: true } })
  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  const toggleAll = () =>
    setSelected((prev) =>
      docs.length > 0 && docs.every((d) => prev.has(d.id))
        ? new Set()
        : new Set(docs.map((d) => d.id)),
    )

  const filtered = dp.activeCount > 0
  const sortOf = recordSort(dp.sort)
  const status = list.isPending ? (
    <Skeleton rows={6} label={t('list.loading')} />
  ) : list.isError ? (
    <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  ) : docs.length === 0 ? (
    <EmptyState
      inline
      title={filtered ? t('list.emptyFilter') : t('list.empty')}
      {...(filtered
        ? {
            actions: (
              <Button size="sm" onPress={dp.reset}>
                {t('list.reset')}
              </Button>
            ),
          }
        : {})}
    />
  ) : undefined

  return (
    <div className={s.page}>
      <PapersHeader>
        <Upload t={t} />
        <ScanButton t={t} />
        <ButtonLink size="sm" variant="ghost" href={links.shareLinks()} data-testid="share-links">
          <Icon name="link" size={14} /> {t('page.links')}
        </ButtonLink>
      </PapersHeader>

      <div className={s.top}>
        <ActionsNeeded t={t} />
        <Figures t={t} scope={ls} dp={dp} filteredTotal={list.data ? total : undefined} />
      </div>

      {/* The agent's plans for the documents: names, types and cases (documents_plan_meta), duplex
          merges; nothing when there are none. */}
      <HubProposals kinds={DOCUMENTS_PLAN_KINDS} testId="documents-proposals" />

      <RecordList<Document>
        label={t('list.label')}
        testId="documents-list"
        rowTestId="document-row"
        rows={docs}
        rowKey={(d) => d.id}
        titleLabel={t('list.col.title')}
        title={(d) => d.label || d.title}
        sub={(d) => <RowSub t={t} doc={d} />}
        lead={(d) => <FileIcon doc={d} />}
        rowName={(d) => d.label || d.title}
        columns={[
          {
            id: 'type',
            label: t('list.col.type'),
            width: 'lg',
            render: (d) => (
              <span className={s.chips}>
                <span className={s.type}>{t(typeKey(d.docType))}</span>
                <RowChips t={t} doc={d} />
              </span>
            ),
          },
          {
            id: 'who',
            label: t('list.col.who'),
            width: 'xs',
            priority: 'low',
            render: (d) => <Who doc={d} />,
          },
          {
            id: 'date',
            label: t('list.col.date'),
            width: 'md',
            sortable: true,
            render: (d) => (
              <span className={s.date}>
                <DateText doc={d} compact />
              </span>
            ),
          },
          {
            id: 'amount',
            label: t('list.col.amount'),
            width: 'md',
            align: 'end',
            sortable: true,
            render: (d) =>
              d.total?.amount ? (
                <Amount value={d.total.amount} currency={d.total.currency || 'EUR'} />
              ) : (
                <span className={s.none}>—</span>
              ),
          },
        ]}
        {...(dp.sort === 'date'
          ? { groupBy: { date: (d: Document) => d.effectiveDate, unit: 'month' as const } }
          : {})}
        onOpen={open}
        selected={selected}
        onToggle={toggle}
        onToggleAll={toggleAll}
        {...(sortOf ? { sort: sortOf } : {})}
        onSort={(v) => dp.setSort(sortName(v, dp.q !== ''))}
        toolbar={
          <DocFilters
            dp={dp}
            facets={facets.data}
            searchRef={searchRef}
            helpOpen={helpOpen}
            onHelpOpen={setHelpOpen}
          />
        }
        density={{ value: density, onChange: setDensity }}
        {...(status ? { status } : {})}
        foot={
          <span data-testid="documents-count" title={t('list.countHint')}>
            {docs.length < total
              ? t('list.foot', { shown: docs.length, total: countText(t, locale, total) })
              : countText(t, locale, total)}
          </span>
        }
      />

      {list.hasNextPage && (
        <LoadMore
          busy={list.isFetchingNextPage}
          label={list.isFetchingNextPage ? t('list.loadingMore') : t('list.more')}
          onMore={() => void list.fetchNextPage()}
        />
      )}

      {selected.size > 0 && (
        <Bulk
          t={t}
          docs={docs.filter((d) => selected.has(d.id))}
          onClear={() => setSelected(new Set())}
        />
      )}
    </div>
  )
}

function recordSort(sort: SortName): RecordSort | undefined {
  switch (sort) {
    case 'date':
      return { column: 'date', dir: 'desc' }
    case 'amount_desc':
      return { column: 'amount', dir: 'desc' }
    case 'amount_asc':
      return { column: 'amount', dir: 'asc' }
    case 'added':
      return { column: 'title', dir: 'desc' }
    default:
      return undefined
  }
}

// The headers sort as the server can: by the document's date (newest first), by amount either
// way, and the title column by relevance while searching, else by when the file arrived.
function sortName(v: RecordSort, searching: boolean): SortName {
  if (v.column === 'amount') return v.dir === 'asc' ? 'amount_asc' : 'amount_desc'
  if (v.column === 'date') return 'date'
  return searching ? 'relevance' : 'added'
}

function RowSub({ t, doc }: { t: T; doc: Document }) {
  const parts = [doc.issuer && doc.issuer !== doc.label ? doc.issuer : doc.filename]
  if (doc.pageCount && doc.pageCount > 0) parts.push(t('list.pages', { n: doc.pageCount }))
  return (
    <>
      {parts.join(' · ')}
      <Snippet parts={doc.snippet} />
    </>
  )
}

// «Требует действия»: the caller's own files that could not be read, locked PDFs and scans that
// look like one paper — all handled in «Входящие → Не распознано».
function ActionsNeeded({ t }: { t: T }) {
  const navigate = useNavigate()
  const own = (status: DocumentStatus) => ({ status, scope: ListScope.MINE, pageSize: 1 })
  const failed = useQuery(DocumentService.method.listDocuments, own(DocumentStatus.FAILED))
  const locked = useQuery(DocumentService.method.listDocuments, own(DocumentStatus.NEEDS_PASSWORD))
  const duplex = useQuery(DocumentService.method.listDuplexPairs, {})
  const items: ActionItem[] = []
  const nFailed = failed.data?.page?.totalSize ?? 0
  const nLocked = locked.data?.page?.totalSize ?? 0
  const nPairs = duplex.data?.items.length ?? 0
  const toInbox = { label: t('act.toInbox'), onPress: () => navigate(UNPARSED_PATH) }
  if (nFailed > 0)
    items.push({
      id: 'failed',
      chip: { label: t('act.failedChip'), tone: 'danger' },
      text: t('act.failed', { n: nFailed }),
      action: toInbox,
    })
  const firstLocked = locked.data?.items[0]
  if (nLocked > 0 && firstLocked)
    items.push({
      id: 'locked',
      chip: { label: t('act.lockedChip'), tone: 'warn' },
      text: t('act.locked', { n: nLocked }),
      action: {
        label: t('act.open'),
        onPress: () => navigate(nLocked === 1 ? links.document(firstLocked.id) : UNPARSED_PATH),
      },
    })
  if (nPairs > 0)
    items.push({
      id: 'duplex',
      chip: { label: t('act.duplexChip'), tone: 'info' },
      text: t('act.duplex', { n: nPairs }),
      action: toInbox,
    })
  return <ActionStrip title={t('act.title')} items={items} testId="documents-actions" />
}

// The key figures (papers/documents-list.html .kpis): how many documents the scope holds, the
// private ones, those that matter for taxes and the files waiting to be read.
function Figures({
  t,
  scope,
  dp,
  filteredTotal,
}: {
  t: T
  scope: ListScope
  dp: DocParams
  filteredTotal: number | undefined
}) {
  const count = (req: object) => ({ scope, pageSize: 1, ...req })
  const all = useQuery(DocumentService.method.listDocuments, count({}))
  const priv = useQuery(
    DocumentService.method.listDocuments,
    count({ visibility: Visibility.PRIVATE }),
  )
  const tax = useQuery(DocumentService.method.listDocuments, count({ tax: 'relevant' }))
  const failed = useQuery(DocumentService.method.listDocuments, {
    scope: ListScope.MINE,
    pageSize: 1,
    status: DocumentStatus.FAILED,
  })
  const { fmt } = useLocale()
  const n = (q: { data?: { page?: { totalSize: number } | undefined } | undefined }) =>
    q.data ? fmt.number(q.data.page?.totalSize ?? 0) : '…'
  return (
    <KpiStrip
      label={t('kpi.label')}
      columns={2}
      items={[
        {
          id: 'total',
          label: t('kpi.total'),
          value: n(all),
          ...(dp.activeCount > 0 && filteredTotal !== undefined
            ? { sub: t('kpi.filtered', { n: filteredTotal }) }
            : {}),
          testId: 'kpi-total',
        },
        {
          id: 'tax',
          label: t('kpi.tax'),
          value: n(tax),
          sub: t('kpi.taxSub'),
          testId: 'kpi-tax',
        },
        {
          id: 'private',
          label: t('kpi.private'),
          value: n(priv),
          sub: t('kpi.privateSub'),
          testId: 'kpi-private',
        },
        {
          id: 'failed',
          label: t('kpi.failed'),
          value: n(failed),
          ...((failed.data?.page?.totalSize ?? 0) > 0
            ? { tone: 'warn' as const, sub: <a href={UNPARSED_PATH}>{t('kpi.failedSub')}</a> }
            : {}),
          testId: 'kpi-failed',
        },
      ]}
    />
  )
}

// The selection's actions: one PDF of up to ten documents (for an upload form), and the access of
// the caller's own documents.
function Bulk({ t, docs, onClear }: { t: T; docs: Document[]; onClear: () => void }) {
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const update = useMutation(DocumentService.method.updateDocument)
  const [sharing, setSharing] = useState(false)
  const mine = docs.filter((d) => d.isMine)
  const toShare = mine.filter((d) => d.visibility === Visibility.PRIVATE)
  const toHide = mine.filter((d) => d.visibility === Visibility.HOUSEHOLD)
  const canCombine = docs.length <= COMBINE_MAX && docs.every(combinable)
  const setVis = async (list: Document[], to: 'private' | 'household') => {
    try {
      for (const d of list) await update.mutateAsync({ id: d.id, visibility: VIS_ENUM[to] })
      toast({ message: t('bulk.done', { n: list.length }), tone: 'ok' })
      onClear()
    } catch (e) {
      toast({ message: t('bulk.failed', { reason: errorText(e) }), tone: 'danger' })
    } finally {
      await qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
    }
  }
  const actions: BulkAction[] = [
    { label: t('bulk.share'), primary: true, onPress: () => setSharing(true) },
    {
      label: t('bulk.combined'),
      isDisabled: !canCombine,
      onPress: () => download(combinedUrl(docs.map((d) => d.id))),
    },
  ]
  if (toShare.length > 0)
    actions.push({
      label: t('bulk.makeShared', { n: toShare.length }),
      isDisabled: update.isPending,
      onPress: () => void setVis(toShare, 'household'),
    })
  if (toHide.length > 0)
    actions.push({
      label: t('bulk.makePrivate', { n: toHide.length }),
      isDisabled: update.isPending,
      onPress: () => void setVis(toHide, 'private'),
    })
  return (
    <>
      <BulkBar
        count={docs.length}
        meta={
          <>
            {!canCombine && <span>{t('bulk.combineHint', { n: COMBINE_MAX })}</span>}
            {docs.length > mine.length && (
              <span>{t('bulk.notMine', { n: docs.length - mine.length })}</span>
            )}
          </>
        }
        actions={actions}
        onClear={onClear}
      />
      <ShareLauncher
        open={sharing}
        onClose={() => setSharing(false)}
        documents={docs.map(pickedDoc)}
      />
    </>
  )
}

function download(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.rel = 'noopener'
  a.download = ''
  document.body.append(a)
  a.click()
  a.remove()
}

// «Скан»: the scanner's Google Drive folder is read now instead of at the next run.
function ScanButton({ t }: { t: T }) {
  const errorText = useDescribeError()
  const settings = useQuery(DriveService.method.getDriveSettings, {})
  const sync = useMutation(DriveService.method.syncDrive, {
    onSuccess: () => toast({ message: t('page.scanStarted'), tone: 'info' }),
    onError: (e) =>
      toast({ message: t('page.scanFailed', { reason: errorText(e) }), tone: 'danger' }),
  })
  // Only once the scanner's folder is set up and switched on.
  const st = settings.data?.settings
  if (!st?.configured || !st.enabled) return null
  return (
    <Button
      size="sm"
      variant="pri"
      icon={<Icon name="camera" size={14} />}
      isDisabled={sync.isPending}
      onPress={() => sync.mutate({})}
      data-testid="documents-scan"
      aria-label={t('page.scanHint')}
    >
      {t('page.scan')}
    </Button>
  )
}

// «Загрузить»: files picked or dropped anywhere on the page, private or for the household; the
// upload itself stays plain HTTP (POST /api/documents with progress, ARCH-V2 §2.5).
function Upload({ t }: { t: T }) {
  const upload = useUploadDocument()
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const input = useRef<HTMLInputElement>(null)
  const vis = useRef<'private' | 'household'>('private')
  const [items, setItems] = useState<UploadItem[]>([])
  const [over, setOver] = useState(false)
  const next = useRef(0)

  const patch = (id: number, p: Partial<UploadItem>) =>
    setItems((prev) => prev.map((u) => (u.id === id ? { ...u, ...p } : u)))
  const start = (files: FileList | File[], visibility: 'private' | 'household') => {
    for (const file of Array.from(files)) {
      const id = next.current++
      setItems((prev) => [...prev, { id, name: file.name, state: 'uploading' }])
      upload(file, visibility, {
        onProgress: (f) => patch(id, { pct: Math.min(100, Math.round(f * 100)) }),
      })
        .then(
          () => patch(id, { state: 'done' }),
          (e: unknown) => patch(id, { state: 'error', reason: errorText(e) }),
        )
        // SSE also announces document.created; this makes the row appear while it reconnects.
        .finally(() => void qc.invalidateQueries({ queryKey: svcKey(DocumentService) }))
    }
  }

  useEffect(() => {
    const has = (e: globalThis.DragEvent) =>
      Array.from(e.dataTransfer?.types ?? []).includes('Files')
    const enter = (e: globalThis.DragEvent) => {
      if (has(e)) {
        e.preventDefault()
        setOver(true)
      }
    }
    const leave = (e: globalThis.DragEvent) => {
      if (e.relatedTarget === null) setOver(false)
    }
    const drop = () => setOver(false)
    window.addEventListener('dragover', enter)
    window.addEventListener('dragleave', leave)
    window.addEventListener('drop', drop)
    return () => {
      window.removeEventListener('dragover', enter)
      window.removeEventListener('dragleave', leave)
      window.removeEventListener('drop', drop)
    }
  }, [])

  const onDrop = (e: DragEvent<HTMLElement>) => {
    e.preventDefault()
    setOver(false)
    if (e.dataTransfer.files.length > 0) start(e.dataTransfer.files, 'private')
  }

  return (
    <>
      <input
        ref={input}
        type="file"
        multiple
        accept={ACCEPT}
        className="visually-hidden"
        tabIndex={-1}
        aria-label={t('drop.input')}
        data-testid="upload-input"
        onChange={(e) => {
          if (e.target.files && e.target.files.length > 0) start(e.target.files, vis.current)
          e.target.value = ''
        }}
      />
      <MenuButton
        label={t('page.upload')}
        size="sm"
        icon={<Icon name="upload" size={14} />}
        onAction={(key) => {
          vis.current = key === 'household' ? 'household' : 'private'
          input.current?.click()
        }}
      >
        <MenuItem id="private" hint={t('drop.privateHint')}>
          {t('page.uploadPrivate')}
        </MenuItem>
        <MenuItem id="household" hint={t('drop.householdHint')}>
          {t('page.uploadHousehold')}
        </MenuItem>
      </MenuButton>
      {items.length > 0 && (
        <ul className={s.uploads} aria-label={t('upload.listLabel')} data-testid="upload-list">
          {items.map((u) => (
            <li key={u.id} data-testid="upload-item" data-state={u.state}>
              <span className={s.uploadName}>{u.name}</span>
              <Chip tone={u.state === 'error' ? 'danger' : u.state === 'done' ? 'ok' : 'neutral'}>
                {u.state === 'uploading'
                  ? u.pct === undefined
                    ? t('upload.uploading')
                    : t('upload.progress', { pct: u.pct })
                  : u.state === 'done'
                    ? t('upload.done')
                    : t('upload.failed', { reason: u.reason ?? '' })}
              </Chip>
            </li>
          ))}
        </ul>
      )}
      {over && (
        <section
          className={s.dropOverlay}
          data-testid="documents-drop-overlay"
          aria-label={t('drop.title')}
          onDragOver={(e) => e.preventDefault()}
          onDrop={onDrop}
        >
          <Icon name="upload" size={28} />
          <div>
            <b>{t('drop.title')}</b>
            <div className={s.hint}>{t('drop.hint')}</div>
          </div>
        </section>
      )}
    </>
  )
}

// «Показать ещё» that also presses itself when it scrolls into view (infinite list).
function LoadMore({ busy, label, onMore }: { busy: boolean; label: string; onMore: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  const cb = useRef(onMore)
  cb.current = onMore
  useEffect(() => {
    const el = ref.current
    if (!el || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) cb.current()
      },
      { rootMargin: '400px' },
    )
    io.observe(el)
    return () => io.disconnect()
  }, [])
  return (
    <div ref={ref} className={s.more}>
      <Button isDisabled={busy} onPress={onMore} data-testid="documents-more">
        {label}
      </Button>
    </div>
  )
}
