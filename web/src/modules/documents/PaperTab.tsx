import './paper.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Document,
  DocumentService,
  DocumentStatus,
  DuplexRole,
  DuplexState,
  LineageRole,
  type PageProposal,
  PagesState,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import {
  DetectDuplexButton,
  DuplexForDocument,
  DuplexLineage,
  DuplexPicker,
} from './DuplexEditor.tsx'
import { PageThumb, usePdf } from './PageThumbs.tsx'
import { editFromProposal, planOf } from './pages.ts'
import { paperMessages } from './paperI18n.ts'
import { combinable, fileUrl, iso } from './view.ts'

type PT = TFunction<MessageKey<typeof paperMessages>>

function useRefresh() {
  const qc = useQueryClient()
  return () => void qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
}

// The file the page tools read: its hash is part of the URL, so after a rotation or deletion the
// grid opens the new file (an unchanged URL would keep the old pages, and the next action would
// hit the wrong page).
const pagesUrl = (doc: Document) => `${fileUrl(doc, true)}&v=${encodeURIComponent(doc.sha256)}`

// Whether a document is a retired source of a split or merge (kept, read by no module).
export function isRetired(doc: Document): boolean {
  return doc.status === DocumentStatus.SPLIT || doc.status === DocumentStatus.MERGED
}

// PaperTab is the paper work on one document (§9.49, §9.50, §9.69), the «Страницы» tab of its
// page: the password prompt of a locked PDF, the note on a split or merged source, the duplex
// pair, where the document came from or went, and the page tools (proposal, rotate, delete,
// split, merge) for the owner's PDFs.
export function PaperTab({ doc }: { doc: Document }) {
  const t = useT(paperMessages)
  const retired = isRetired(doc)
  const pdf = doc.mimeType === 'application/pdf'
  const locked = doc.status === DocumentStatus.NEEDS_PASSWORD
  // An open duplex pair (§9.69) takes the place of the backs' blank-pages card.
  const pairOpen = doc.duplex?.state === DuplexState.PROPOSED
  return (
    <>
      {locked && doc.isMine && <LockedNotice t={t} doc={doc} />}
      {retired && <RetiredNotice t={t} doc={doc} />}
      {pairOpen && doc.isMine && !retired && <DuplexForDocument doc={doc} />}
      {doc.duplex?.role === DuplexRole.MERGED && doc.duplex.state === DuplexState.MERGED && (
        <DuplexLineage doc={doc} />
      )}
      <LineageCard t={t} doc={doc} />
      {doc.isMine &&
        !retired &&
        !locked &&
        combinable(doc) &&
        !(pairOpen && doc.duplex?.role === DuplexRole.BACKS) && (
          <PagesCard t={t} doc={doc} pdf={pdf} />
        )}
      {!doc.isMine && !retired && (
        <p className="muted small" data-testid="pages-not-mine">
          {t('pages.notMine')}
        </p>
      )}
    </>
  )
}

function LockedNotice({ t, doc }: { t: PT; doc: Document }) {
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const id = useId()
  const [password, setPassword] = useState('')
  const save = useMutation(DocumentService.method.addPdfPassword, {
    onSuccess: () => {
      setPassword('')
      refresh()
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (password) save.mutate({ label: (doc.label || doc.title).slice(0, 100), password })
  }
  return (
    <section className="card" data-testid="document-locked">
      <h3 className="doc-h3">{t('locked.title')}</h3>
      <p className="small">{t('locked.text')}</p>
      <form className="row pg-row" onSubmit={submit}>
        <label htmlFor={`${id}-pw`} className="visually-hidden">
          {t('pw.password')}
        </label>
        <input
          id={`${id}-pw`}
          className="fld grow"
          type="password"
          autoComplete="off"
          maxLength={128}
          value={password}
          placeholder={t('pw.password')}
          onChange={(e) => setPassword(e.target.value)}
          data-testid="document-locked-password"
        />
        <button
          type="submit"
          className="btn pri"
          disabled={!password || save.isPending}
          data-testid="document-locked-save"
        >
          {t('locked.save')}
        </button>
      </form>
      <Link to="/system/settings?section=connections" className="small">
        {t('locked.settings')}
      </Link>
      {save.isSuccess && (
        <p className="muted small" role="status" data-testid="document-locked-done">
          {t('pw.retried', { n: save.data.retried })}
        </p>
      )}
      {save.error != null && (
        <div className="notice error" role="alert">
          {t('pw.failed', { reason: errorText(save.error) })}
        </div>
      )}
    </section>
  )
}

function RetiredNotice({ t, doc }: { t: PT; doc: Document }) {
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const back = useMutation(DocumentService.method.reactivateDocument, { onSuccess: refresh })
  return (
    <div className="notice" data-testid="document-retired">
      <span className="ptab-banner-text">
        {t(doc.status === DocumentStatus.SPLIT ? 'retired.split' : 'retired.merged')}
      </span>
      {doc.isMine && (
        <button
          type="button"
          className="btn"
          disabled={back.isPending}
          onClick={() => back.mutate({ id: doc.id })}
          data-testid="document-reactivate"
        >
          {t('retired.reactivate')}
        </button>
      )}
      {back.error != null && (
        <span role="alert">{t('pages.failed', { reason: errorText(back.error) })}</span>
      )}
    </div>
  )
}

const roleName = (r: LineageRole | undefined) =>
  r === LineageRole.MERGED_FROM ? 'merged_from' : 'split_from'

function LineageCard({ t, doc }: { t: PT; doc: Document }) {
  const location = useLocation()
  const q = useQuery(DocumentService.method.getDocumentLineage, { id: doc.id })
  const from = q.data?.from ?? []
  const made = q.data?.made ?? []
  if (from.length === 0 && made.length === 0 && !doc.pdfUnlocked) return null
  return (
    <section className="card" data-testid="document-lineage">
      {doc.pdfUnlocked && <p className="muted small">{t('unlocked')}</p>}
      {from.length > 0 && (
        <>
          <h3 className="doc-h3">{t(`lineage.from.${roleName(from[0]?.role)}`)}</h3>
          <ul className="doc-links">
            {from.map((l) => (
              <li key={l.id}>
                <Link to={links.document(l.id)} state={location.state} data-testid="lineage-from">
                  {l.title}
                </Link>
              </li>
            ))}
          </ul>
        </>
      )}
      {made.length > 0 && (
        <>
          <h3 className="doc-h3">{t(`lineage.made.${roleName(made[0]?.role)}`)}</h3>
          <ul className="doc-links">
            {made.map((l) => (
              <li key={l.id}>
                <Link to={links.document(l.id)} state={location.state} data-testid="lineage-made">
                  {l.title}
                </Link>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}

type Mode = 'view' | 'edit' | 'plan'

function PagesCard({ t, doc, pdf }: { t: PT; doc: Document; pdf: boolean }) {
  const { confirm, dialog } = useConfirm()
  const errorText = useDescribeError()
  const proposal = doc.pagesState === PagesState.PROPOSED ? (doc.pagesProposal ?? null) : null
  const [mode, setMode] = useState<Mode>(proposal ? 'plan' : 'view')
  // A proposal that arrives while the card is open (the detection ran) opens the plan editor once;
  // closing the editor without a decision leaves it closed.
  const proposedAt = proposal ? iso(proposal.createdAt) : null
  const [seenAt, setSeenAt] = useState<string | null>(proposedAt)
  if (proposal && proposedAt !== seenAt) {
    setSeenAt(proposedAt)
    setMode('plan')
  }
  const planFromProposal: PageProposal | null = proposal
  const refresh = useRefresh()
  const detect = useMutation(DocumentService.method.detectDocumentPages, { onSuccess: refresh })
  const restore = useMutation(DocumentService.method.restoreDocumentOriginal, {
    onSuccess: refresh,
  })
  const pdfState = usePdf(pagesUrl(doc), pdf && mode !== 'view')
  const err = detect.error ?? restore.error

  return (
    <section className="card" data-testid="document-pages">
      <h3 className="doc-h3">
        {t('pages.title')}
        {doc.pageCount !== undefined && (
          <span className="muted xsmall"> · {t('pages.count', { n: doc.pageCount })}</span>
        )}
      </h3>
      {mode === 'plan' && pdf ? (
        <PlanEditor
          key={doc.sha256}
          t={t}
          doc={doc}
          proposal={planFromProposal}
          pages={
            pdfState.status === 'ready'
              ? pdfState.pages
              : (planFromProposal?.pages ?? doc.pageCount ?? 0)
          }
          pdfState={pdfState}
          onClose={() => setMode('view')}
        />
      ) : mode === 'edit' && pdf ? (
        <PageTools
          key={doc.sha256}
          t={t}
          doc={doc}
          pdfState={pdfState}
          onSplit={() => setMode('plan')}
          onClose={() => setMode('view')}
        />
      ) : (
        <div className="row pg-row">
          {pdf && (
            <>
              <button
                type="button"
                className="btn"
                onClick={() => setMode('edit')}
                data-testid="pages-edit"
              >
                {t('pages.edit')}
              </button>
              <button
                type="button"
                className="btn ghost"
                disabled={detect.isPending}
                onClick={() => detect.mutate({ id: doc.id })}
                data-testid="pages-detect"
              >
                {t('pages.detect')}
              </button>
            </>
          )}
          {doc.hasOriginal && !doc.pdfUnlocked && (
            <button
              type="button"
              className="btn ghost"
              disabled={restore.isPending}
              onClick={() =>
                confirm({
                  ...question(t('pages.restoreConfirm')),
                  confirmLabel: t('pages.restore'),
                  onConfirm: () => restore.mutateAsync({ id: doc.id }),
                })
              }
              data-testid="pages-restore"
            >
              {t('pages.restore')}
            </button>
          )}
          {dialog}
          {doc.hasOriginal && (
            <a
              className="btn ghost"
              href={`/api/documents/${encodeURIComponent(doc.id)}/original`}
              data-testid="pages-original"
            >
              {t('pages.original')}
            </a>
          )}
        </div>
      )}
      {detect.isSuccess && mode === 'view' && (
        <p className="muted small" role="status">
          {t('pages.detecting')}
        </p>
      )}
      {mode === 'view' && <MergePicker t={t} doc={doc} />}
      {mode === 'view' && pdf && !doc.duplex && (
        <div className="row pg-row">
          <DuplexPicker doc={doc} />
          <DetectDuplexButton doc={doc} />
        </div>
      )}
      {err != null && (
        <div className="notice error" role="alert">
          {t('pages.failed', { reason: errorText(err) })}
        </div>
      )}
    </section>
  )
}

function PageTools({
  t,
  doc,
  pdfState,
  onSplit,
  onClose,
}: {
  t: PT
  doc: Document
  pdfState: ReturnType<typeof usePdf>
  onSplit: () => void
  onClose: () => void
}) {
  const { confirm, dialog } = useConfirm()
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const done = () => {
    setSelected(new Set())
    refresh()
  }
  const sorted = [...selected].sort((a, b) => a - b)
  const rotate = useMutation(DocumentService.method.rotateDocumentPages, { onSuccess: done })
  const remove = useMutation(DocumentService.method.deleteDocumentPages, { onSuccess: done })
  const toggle = (n: number) =>
    setSelected((s) => {
      const next = new Set(s)
      if (next.has(n)) next.delete(n)
      else next.add(n)
      return next
    })
  const err = rotate.error ?? remove.error
  const pages = pdfState.status === 'ready' ? pdfState.pages : 0
  return (
    <>
      <ThumbState t={t} state={pdfState} />
      {pdfState.status === 'ready' && (
        <ul className="pg-grid" data-testid="pages-grid">
          {Array.from({ length: pages }, (_, i) => i + 1).map((n) => (
            <li key={n} className={`pg-cell${selected.has(n) ? ' on' : ''}`}>
              <button
                type="button"
                className="pg-btn"
                aria-pressed={selected.has(n)}
                aria-label={t('pages.select', { n })}
                onClick={() => toggle(n)}
                data-testid={`page-${n}`}
              >
                <PageThumb doc={pdfState.doc} page={n} label={t('pages.page', { n })} />
                <span className="pg-num">{t('pages.page', { n })}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="row pg-row">
        <span className="muted xsmall">{t('pages.selected', { n: selected.size })}</span>
        <button
          type="button"
          className="btn"
          disabled={selected.size === 0 || rotate.isPending}
          onClick={() =>
            rotate.mutate({ id: doc.id, pages: sorted, degrees: 90, sha256: doc.sha256 })
          }
          data-testid="pages-rotate"
        >
          {t('pages.rotate')}
        </button>
        <button
          type="button"
          className="btn"
          disabled={selected.size === 0 || selected.size >= pages || remove.isPending}
          onClick={() =>
            confirm({
              ...question(t('pages.deleteConfirm', { n: selected.size })),
              icon: <Icon name="trash" />,
              onConfirm: () =>
                remove.mutateAsync({ id: doc.id, pages: sorted, sha256: doc.sha256 }),
            })
          }
          data-testid="pages-delete"
        >
          {t('pages.delete')}
        </button>
        {dialog}
        <button
          type="button"
          className="btn"
          disabled={pages < 2}
          onClick={onSplit}
          data-testid="pages-split"
        >
          {t('pages.splitMode')}
        </button>
        <button type="button" className="btn ghost" onClick={onClose} data-testid="pages-close">
          {t('pages.close')}
        </button>
      </div>
      {err != null && (
        <div className="notice error" role="alert">
          {t('pages.failed', { reason: errorText(err) })}
        </div>
      )}
    </>
  )
}

function ThumbState({ t, state }: { t: PT; state: ReturnType<typeof usePdf> }) {
  if (state.status === 'loading')
    return (
      <p className="muted small" role="status">
        {t('pages.loading')}
      </p>
    )
  if (state.status === 'failed') return <p className="muted small">{t('pages.noPreview')}</p>
  return null
}

function PlanEditor({
  t,
  doc,
  proposal,
  pages,
  pdfState,
  onClose,
}: {
  t: PT
  doc: Document
  proposal: PageProposal | null
  pages: number
  pdfState: ReturnType<typeof usePdf>
  onClose: () => void
}) {
  const refresh = useRefresh()
  const navigate = useNavigate()
  const errorText = useDescribeError()
  const init = useMemo(
    () =>
      proposal
        ? editFromProposal(proposal)
        : { starts: new Set([1]), drop: new Set<number>(), titles: new Map() },
    [proposal],
  )
  const [starts, setStarts] = useState<Set<number>>(init.starts)
  const [drop, setDrop] = useState<Set<number>>(init.drop)
  const [titles, setTitles] = useState<Map<number, string>>(init.titles)
  const blank = new Set(proposal?.blank ?? [])
  const plan = planOf(pages, starts, drop, titles)
  const accept = useMutation(DocumentService.method.acceptDocumentPages, {
    onSuccess: (r) => {
      refresh()
      onClose()
      const first = r.documents[0]
      if (r.documents.length > 1 && first) navigate(links.document(first.id))
    },
  })
  const dismiss = useMutation(DocumentService.method.dismissDocumentPages, {
    onSuccess: () => {
      refresh()
      onClose()
    },
  })
  const flip = (set: Set<number>, n: number) => {
    const next = new Set(set)
    if (next.has(n)) next.delete(n)
    else next.add(n)
    return next
  }
  // Which part each kept page is in (for the part labels and title fields).
  const partOf = new Map<number, number>()
  plan.parts.forEach((p, i) => {
    for (const n of p.pages) partOf.set(n, i)
  })
  const err = accept.error ?? dismiss.error
  const parts = plan.parts.length
  return (
    <div data-testid="pages-plan">
      {proposal && (
        <p className="small" data-testid="pages-proposal">
          <strong>
            {proposal.parts.length > 1
              ? t('pages.proposal', { parts: proposal.parts.length })
              : t('pages.proposalOne')}
          </strong>
          {proposal.drop.length > 0 && (
            <> · {t('pages.proposalDrop', { n: proposal.drop.length })}</>
          )}
          {proposal.model && (
            <span className="muted xsmall">
              {' '}
              · {t('pages.proposalBy', { model: proposal.model })}
            </span>
          )}
        </p>
      )}
      <p className="muted xsmall">{t('pages.hint')}</p>
      <ThumbState t={t} state={pdfState} />
      <ol className="pg-grid" data-testid="pages-plan-grid">
        {Array.from({ length: pages }, (_, i) => i + 1).map((n) => {
          const dropped = drop.has(n)
          const part = partOf.get(n)
          const firstOfPart = part !== undefined && plan.parts[part]?.pages[0] === n
          return (
            <li
              key={n}
              className={`pg-cell${dropped ? ' dropped' : ''}${firstOfPart && n > 1 ? ' cut' : ''}`}
            >
              {n > 1 && (
                <button
                  type="button"
                  className={`pg-cutbtn${starts.has(n) ? ' on' : ''}`}
                  aria-pressed={starts.has(n)}
                  aria-label={starts.has(n) ? t('pages.uncut', { n }) : t('pages.cut', { n })}
                  onClick={() => setStarts((s) => flip(s, n))}
                  data-testid={`page-cut-${n}`}
                >
                  ✂
                </button>
              )}
              <button
                type="button"
                className="pg-btn"
                aria-pressed={dropped}
                aria-label={t('pages.toggleDrop', { n })}
                onClick={() => setDrop((s) => flip(s, n))}
                data-testid={`page-drop-${n}`}
              >
                {pdfState.status === 'ready' ? (
                  <PageThumb doc={pdfState.doc} page={n} label={t('pages.page', { n })} />
                ) : (
                  <span className="pg-img">
                    <span className="pg-ph">{n}</span>
                  </span>
                )}
                <span className="pg-num">
                  {t('pages.page', { n })}
                  {dropped
                    ? ` · ${t('pages.dropped')}`
                    : blank.has(n)
                      ? ` · ${t('pages.blank')}`
                      : ''}
                </span>
                {firstOfPart && part !== undefined && (
                  <span className="chip blue pg-part">{t('pages.part', { n: part + 1 })}</span>
                )}
              </button>
            </li>
          )
        })}
      </ol>
      {parts > 1 && (
        <div className="stack pg-titles">
          {plan.parts.map((p, i) => {
            const first = p.pages[0] ?? 0
            return (
              <label key={first} className="stack">
                <span className="xsmall muted">{t('pages.partTitle', { n: i + 1 })}</span>
                <input
                  className="fld"
                  maxLength={200}
                  value={titles.get(first) ?? ''}
                  onChange={(e) =>
                    setTitles((m) => {
                      const next = new Map(m)
                      next.set(first, e.target.value)
                      return next
                    })
                  }
                  data-testid={`pages-title-${i + 1}`}
                />
              </label>
            )
          })}
        </div>
      )}
      <div className="row pg-row">
        <button
          type="button"
          className="btn pri"
          disabled={parts === 0 || accept.isPending}
          onClick={() => accept.mutate({ id: doc.id, ...plan, sha256: doc.sha256 })}
          data-testid="pages-accept"
        >
          {parts > 1 ? t('pages.accept', { n: parts }) : t('pages.acceptOne')}
        </button>
        {proposal ? (
          <button
            type="button"
            className="btn ghost"
            disabled={dismiss.isPending}
            onClick={() => dismiss.mutate({ id: doc.id })}
            data-testid="pages-dismiss"
          >
            {t('pages.dismiss')}
          </button>
        ) : (
          <button type="button" className="btn ghost" onClick={onClose} data-testid="pages-close">
            {t('pages.close')}
          </button>
        )}
      </div>
      {err != null && (
        <div className="notice error" role="alert">
          {t('pages.failed', { reason: errorText(err) })}
        </div>
      )}
    </div>
  )
}

function MergePicker({ t, doc }: { t: PT; doc: Document }) {
  const refresh = useRefresh()
  const navigate = useNavigate()
  const errorText = useDescribeError()
  const id = useId()
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const [other, setOther] = useState('')
  const list = useQuery(
    DocumentService.method.listDocuments,
    { scope: ListScope.MINE, q, pageSize: 20 },
    { enabled: open },
  )
  const merge = useMutation(DocumentService.method.mergeDocuments, {
    onSuccess: (r) => {
      refresh()
      if (r.document) navigate(links.document(r.document.id))
    },
  })
  const candidates = (list.data?.items ?? []).filter(
    (d) =>
      d.id !== doc.id && d.isMine && d.status !== DocumentStatus.NEEDS_PASSWORD && combinable(d),
  )
  if (!open)
    return (
      <button
        type="button"
        className="btn ghost"
        onClick={() => setOpen(true)}
        data-testid="merge-open"
      >
        {t('merge.title')}
      </button>
    )
  return (
    <div className="stack pg-merge" data-testid="merge-picker">
      <strong className="small">{t('merge.title')}</strong>
      <label htmlFor={`${id}-q`} className="visually-hidden">
        {t('merge.search')}
      </label>
      <input
        id={`${id}-q`}
        className="fld"
        type="search"
        placeholder={t('merge.search')}
        value={q}
        onChange={(e) => setQ(e.target.value)}
        data-testid="merge-search"
      />
      <label htmlFor={`${id}-sel`} className="visually-hidden">
        {t('merge.choose')}
      </label>
      <select
        id={`${id}-sel`}
        className="fld"
        value={other}
        onChange={(e) => setOther(e.target.value)}
        data-testid="merge-select"
      >
        <option value="">{candidates.length ? t('merge.choose') : t('merge.none')}</option>
        {candidates.map((d) => (
          <option key={d.id} value={d.id}>
            {d.label || d.title}
          </option>
        ))}
      </select>
      <p className="muted xsmall">{t('merge.hint')}</p>
      <div className="row pg-row">
        <button
          type="button"
          className="btn pri"
          disabled={!other || merge.isPending}
          onClick={() => merge.mutate({ id: doc.id, otherId: other })}
          data-testid="merge-go"
        >
          {t('merge.go')}
        </button>
        <button type="button" className="btn ghost" onClick={() => setOpen(false)}>
          {t('pages.close')}
        </button>
      </div>
      {merge.error != null && (
        <div className="notice error" role="alert">
          {t('pages.failed', { reason: errorText(merge.error) })}
        </div>
      )}
    </div>
  )
}
