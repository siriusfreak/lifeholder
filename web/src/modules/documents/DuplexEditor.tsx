import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useMemo, useState } from 'react'
import { useNavigate } from 'react-router'
import { isErrorReason } from '../../api/rpcErrors.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Document,
  DocumentService,
  DocumentStatus,
  DuplexConfidence,
  DuplexOrder,
  type DuplexPair,
  DuplexState,
  Sort,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { duplexMessages } from './duplexI18n.ts'
import { PageThumb, usePdf } from './PageThumbs.tsx'
import { fileUrl, iso } from './view.ts'

// The duplex pairing of one document (§9.69) on lifeholder.documents.v1: the open pair's editor,
// the merged document's way back, the pairing by hand and the detection on request. The decision
// cards of «Входящие → Не распознано» take a pair as proposed; turning pages, keeping a blank back
// or flipping the order is done here.

type DT = TFunction<MessageKey<typeof duplexMessages>>
type OrderName = 'reversed' | 'same'

const CONFIDENCE: Readonly<Record<DuplexConfidence, 'high' | 'medium' | 'low'>> = {
  [DuplexConfidence.UNSPECIFIED]: 'low',
  [DuplexConfidence.HIGH]: 'high',
  [DuplexConfidence.MEDIUM]: 'medium',
  [DuplexConfidence.LOW]: 'low',
}

const orderName = (o: DuplexOrder): OrderName => (o === DuplexOrder.SAME ? 'same' : 'reversed')

export interface PreviewPage {
  src: 'f' | 'b'
  page: number
  sheet: number
  dropped: boolean
  rotate: 0 | 180
}

// previewOf mirrors the server's sequence: for each sheet its front, then its back — the last back
// of the file for sheet 1 when the order is reversed. drop and rotate are in backs file numbering.
export function previewOf(
  pages: number,
  order: OrderName,
  drop: ReadonlySet<number>,
  rotate: ReadonlySet<number>,
): PreviewPage[] {
  const out: PreviewPage[] = []
  for (let i = 1; i <= pages; i++) {
    out.push({ src: 'f', page: i, sheet: i, dropped: false, rotate: 0 })
    const b = order === 'reversed' ? pages + 1 - i : i
    out.push({ src: 'b', page: b, sheet: i, dropped: drop.has(b), rotate: rotate.has(b) ? 180 : 0 })
  }
  return out
}

function toggled(set: ReadonlySet<number>, n: number): Set<number> {
  const next = new Set(set)
  if (next.has(n)) next.delete(n)
  else next.add(n)
  return next
}

const sorted = (s: ReadonlySet<number>) => [...s].sort((a, b) => a - b)

function useRefresh() {
  const qc = useQueryClient()
  return () => void qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
}

// DuplexCard is one proposed pair: the merged page order with thumbnails from both scans, a flip of
// the backs' order, a keep/drop toggle and a 180° turn per back, and the one-click merge.
export function DuplexCard({ pair }: { pair: DuplexPair }) {
  const t = useT(duplexMessages)
  const navigate = useNavigate()
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const proposed = orderName(pair.order)
  const [order, setOrder] = useState<OrderName>(proposed)
  const [drop, setDrop] = useState<Set<number>>(() => new Set(pair.dropBacks))
  const [rotate, setRotate] = useState<Set<number>>(() => new Set(pair.rotateBacks))
  const preview = useMemo(
    () => previewOf(pair.pages, order, drop, rotate),
    [pair.pages, order, drop, rotate],
  )
  const kept = preview.filter((p) => !p.dropped).length
  const url = (d: { id: string; sha256: string } | undefined) =>
    d ? `${fileUrl({ id: d.id, contentUrl: '' }, true)}&v=${encodeURIComponent(d.sha256)}` : ''
  const fronts = usePdf(url(pair.fronts), Boolean(pair.fronts))
  const backs = usePdf(url(pair.backs), Boolean(pair.backs))
  const accept = useMutation(DocumentService.method.acceptDuplexPair, {
    onSuccess: (r) => {
      refresh()
      if (r.document) navigate(links.document(r.document.id))
    },
  })
  const dismiss = useMutation(DocumentService.method.dismissDuplexPair, { onSuccess: refresh })
  const err = accept.error ?? dismiss.error
  const thumbsFailed = fronts.status === 'failed' || backs.status === 'failed'
  const confidence = CONFIDENCE[pair.confidence]

  return (
    <section className="card" data-testid="duplex-card">
      <h3 className="doc-h3">{t('card.title')}</h3>
      <p className="small" data-testid="duplex-files">
        {t('card.files', {
          fronts: pair.fronts?.filename ?? '—',
          backs: pair.backs?.filename ?? '—',
          n: pair.pages,
        })}
      </p>
      <p className="small">
        <strong data-testid="duplex-order">
          {t('card.order', { order: t(`order.${order}`) })}
        </strong>
        {' · '}
        <span className={`dx-conf ${confidence}`} data-testid="duplex-confidence">
          {order === proposed ? t(`conf.${confidence}`) : t('conf.low')}
        </span>
      </p>
      <p className="muted xsmall" data-testid="duplex-drops">
        {drop.size > 0 ? t('card.drops', { n: drop.size }) : t('card.noDrops')} ·{' '}
        {t('card.pages', { n: kept })}
      </p>
      {thumbsFailed && <p className="muted xsmall">{t('card.thumbsFailed')}</p>}
      <ol className="pg-grid dx-strip" data-testid="duplex-strip">
        {preview.map((p) => (
          <PreviewCell
            key={`${p.src}${p.page}`}
            t={t}
            p={p}
            pdf={p.src === 'f' ? fronts : backs}
            onDrop={() => setDrop((s) => toggled(s, p.page))}
            onRotate={() => setRotate((s) => toggled(s, p.page))}
          />
        ))}
      </ol>
      <div className="row pg-row">
        <button
          type="button"
          className="btn pri"
          disabled={accept.isPending || kept === 0}
          onClick={() =>
            accept.mutate({
              id: pair.id,
              order: order === 'same' ? DuplexOrder.SAME : DuplexOrder.REVERSED,
              dropBacks: { pages: sorted(drop) },
              rotateBacks: { pages: sorted(rotate) },
              frontsSha256: pair.fronts?.sha256 ?? '',
              backsSha256: pair.backs?.sha256 ?? '',
            })
          }
          data-testid="duplex-accept"
        >
          {accept.isPending ? t('card.merging') : t('card.accept')}
        </button>
        <button
          type="button"
          className="btn"
          aria-pressed={order !== proposed}
          onClick={() => setOrder((o) => (o === 'reversed' ? 'same' : 'reversed'))}
          data-testid="duplex-flip"
        >
          {t('card.flip')}
        </button>
        <button
          type="button"
          className="btn ghost"
          disabled={dismiss.isPending}
          onClick={() => dismiss.mutate({ id: pair.id })}
          data-testid="duplex-dismiss"
        >
          {t('card.dismiss')}
        </button>
      </div>
      <p className="muted xsmall">{t('card.privacy')}</p>
      {err != null && (
        <div className="notice error" role="alert">
          {t('card.failed', { reason: errorText(err) })}
        </div>
      )}
    </section>
  )
}

function PreviewCell({
  t,
  p,
  pdf,
  onDrop,
  onRotate,
}: {
  t: DT
  p: PreviewPage
  pdf: ReturnType<typeof usePdf>
  onDrop: () => void
  onRotate: () => void
}) {
  const label = p.src === 'f' ? t('card.front', { n: p.sheet }) : t('card.back', { n: p.sheet })
  const thumb =
    pdf.status === 'ready' ? (
      <span className={p.rotate ? 'dx-turned' : undefined}>
        <PageThumb doc={pdf.doc} page={p.page} label={label} />
      </span>
    ) : (
      <span className="pg-img">
        <span className="pg-ph">{p.page}</span>
      </span>
    )
  if (p.src === 'f') {
    return (
      <li className="pg-cell" data-testid={`duplex-page-f${p.page}`}>
        <span className="pg-btn dx-static">
          {thumb}
          <span className="pg-num">{label}</span>
        </span>
      </li>
    )
  }
  return (
    <li
      className={`pg-cell dx-back${p.dropped ? ' dropped' : ''}`}
      data-testid={`duplex-page-b${p.page}`}
    >
      <button
        type="button"
        className="pg-btn"
        aria-pressed={p.dropped}
        aria-label={t('card.toggleDrop', { n: p.sheet })}
        onClick={onDrop}
        data-testid={`duplex-drop-${p.page}`}
      >
        {thumb}
        <span className="pg-num">
          {label}
          {p.dropped ? ` · ${t('card.dropped')}` : ''}
        </span>
      </button>
      {!p.dropped && (
        <button
          type="button"
          className="btn ghost dx-rot"
          aria-pressed={p.rotate === 180}
          aria-label={t('card.rotate', { n: p.sheet })}
          onClick={onRotate}
          data-testid={`duplex-rotate-${p.page}`}
        >
          ↻
        </button>
      )}
    </li>
  )
}

// DuplexForDocument shows the open pair of a document in its pages tab.
export function DuplexForDocument({ doc }: { doc: Document }) {
  const open = doc.duplex?.state === DuplexState.PROPOSED
  const q = useQuery(
    DocumentService.method.listDuplexPairs,
    { state: DuplexState.PROPOSED },
    { enabled: open },
  )
  const pair = q.data?.items.find((p) => p.id === doc.duplex?.pairId)
  if (!pair) return null
  return <DuplexCard key={`${pair.id}-${doc.sha256}`} pair={pair} />
}

// DuplexLineage is the merged document's «Собран из двух сканов» with «Разъединить».
export function DuplexLineage({ doc }: { doc: Document }) {
  const { confirm, dialog } = useConfirm()
  const t = useT(duplexMessages)
  const navigate = useNavigate()
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const undo = useMutation(DocumentService.method.undoDuplexPair, {
    onSuccess: (r) => {
      refresh()
      const first = r.items[0]
      if (first) navigate(links.document(first.id))
    },
  })
  const hasParts = isErrorReason(undo.error, 'has_parts')
  return (
    <section className="card" data-testid="duplex-lineage">
      <h3 className="doc-h3">{t('lineage.title')}</h3>
      <p className="muted small">{t('lineage.text')}</p>
      {doc.isMine && (
        <button
          type="button"
          className="btn"
          disabled={undo.isPending}
          onClick={() =>
            confirm({
              ...question(t('lineage.undoConfirm')),
              confirmLabel: t('lineage.undo'),
              onConfirm: () => undo.mutateAsync({ id: doc.duplex?.pairId ?? '' }),
            })
          }
          data-testid="duplex-undo"
        >
          {t('lineage.undo')}
        </button>
      )}
      {dialog}
      {undo.error != null && (
        <div className="notice error" role="alert">
          {hasParts ? t('lineage.hasParts') : t('card.failed', { reason: errorText(undo.error) })}
        </div>
      )}
    </section>
  )
}

// DuplexPicker pairs this document with another scan by hand: the nearest scans with the same
// page count first, a swap of fronts and backs, then the preview card.
export function DuplexPicker({ doc }: { doc: Document }) {
  const t = useT(duplexMessages)
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const id = useId()
  const [open, setOpen] = useState(false)
  const [other, setOther] = useState('')
  const [isBacks, setIsBacks] = useState(false)
  const list = useQuery(
    DocumentService.method.listDocuments,
    { scope: ListScope.MINE, sort: Sort.ADDED, pageSize: 50 },
    { enabled: open },
  )
  const at = Date.parse(iso(doc.createdAt))
  const candidates = (list.data?.items ?? [])
    .filter(
      (d) =>
        d.id !== doc.id &&
        d.isMine &&
        d.mimeType === 'application/pdf' &&
        d.status !== DocumentStatus.NEEDS_PASSWORD &&
        (doc.pageCount === undefined || d.pageCount === undefined || d.pageCount === doc.pageCount),
    )
    .sort(
      (a, b) =>
        Math.abs(Date.parse(iso(a.createdAt)) - at) - Math.abs(Date.parse(iso(b.createdAt)) - at),
    )
  const create = useMutation(DocumentService.method.createDuplexPair, {
    onSuccess: () => {
      setOpen(false)
      refresh()
    },
  })
  if (!open)
    return (
      <button
        type="button"
        className="btn ghost"
        onClick={() => setOpen(true)}
        data-testid="duplex-manual-open"
      >
        {t('manual.open')}
      </button>
    )
  return (
    <div className="stack pg-merge" data-testid="duplex-manual">
      <strong className="small">{t('manual.open')}</strong>
      <p className="muted xsmall">{t('manual.hint')}</p>
      <label htmlFor={`${id}-sel`} className="visually-hidden">
        {t('manual.choose')}
      </label>
      <select
        id={`${id}-sel`}
        className="fld"
        value={other}
        onChange={(e) => setOther(e.target.value)}
        data-testid="duplex-manual-select"
      >
        <option value="">{candidates.length ? t('manual.choose') : t('manual.none')}</option>
        {candidates.map((d) => (
          <option key={d.id} value={d.id}>
            {d.filename || d.label || d.title}
          </option>
        ))}
      </select>
      <label className="row small">
        <input
          type="checkbox"
          checked={isBacks}
          onChange={(e) => setIsBacks(e.target.checked)}
          data-testid="duplex-manual-swap"
        />
        <span>{t('manual.isBacks')}</span>
      </label>
      <div className="row pg-row">
        <button
          type="button"
          className="btn pri"
          disabled={!other || create.isPending}
          onClick={() =>
            create.mutate(
              isBacks ? { frontsId: other, backsId: doc.id } : { frontsId: doc.id, backsId: other },
            )
          }
          data-testid="duplex-manual-go"
        >
          {t('manual.go')}
        </button>
        <button type="button" className="btn ghost" onClick={() => setOpen(false)}>
          {t('manual.close')}
        </button>
      </div>
      {create.error != null && (
        <div className="notice error" role="alert">
          {t('card.failed', { reason: errorText(create.error) })}
        </div>
      )}
    </div>
  )
}

// DetectDuplexButton asks the detector to look for this scan's partner now.
export function DetectDuplexButton({ doc }: { doc: Document }) {
  const t = useT(duplexMessages)
  const detect = useMutation(DocumentService.method.detectDocumentDuplex)
  return (
    <>
      <button
        type="button"
        className="btn ghost"
        disabled={detect.isPending}
        onClick={() => detect.mutate({ id: doc.id })}
        data-testid="duplex-detect"
      >
        {t('detect.go')}
      </button>
      {detect.isSuccess && (
        <span className="muted small" role="status">
          {t('detect.queued')}
        </span>
      )}
    </>
  )
}
