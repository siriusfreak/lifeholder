import './paper.css'
import { Code, ConnectError } from '@connectrpc/connect'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { currentUrl } from '../../app/legacy.ts'
import { links } from '../../app/links.ts'
import { usePageScopeMode } from '../../app/nav.tsx'
import { CommentsSection } from '../../components/comments/index.ts'
import { HistoryButton } from '../../components/history/index.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Document,
  DocumentService,
  type Related,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { MenuButton, MenuItem } from '../../ui/kit/Menu.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { TabPanel, Tabs } from '../../ui/kit/Tabs.tsx'
import { DocumentViewer } from '../../ui/viewer/DocumentViewer.tsx'
import type { DocNavState } from '../../ui/viewer/docLink.tsx'
import {
  parsePage,
  parseRotation,
  parseZoom,
  type ViewState,
  zoomParam,
} from '../../ui/viewer/zoom.ts'
import { ShareButton } from '../share/action.tsx'
import { CaseLinks } from '../tasks/CaseLinks.tsx'
import { DocumentForm } from './DocumentForm.tsx'
import s from './document.module.css'
import { GiroCodeCard } from './GiroCodeCard.tsx'
import { messages } from './i18n.ts'
import { isRetired, PaperTab } from './PaperTab.tsx'
import { DateText, type Key, STATUS_TONE, type T, useDocValueLabel, useMembers } from './parts.tsx'
import { VersionsPanel } from './VersionsPanel.tsx'
import {
  fileUrl,
  iso,
  LIST_URL_KEY,
  money,
  pickedDoc,
  sourceName,
  statusName,
  typeKey,
} from './view.ts'

// The documents list (Бумаги и дела → Документы).
const LIST_PATH = '/papers/documents'
const TABS = ['info', 'pages', 'talk'] as const
type TabId = (typeof TABS)[number]

function listUrl(): string {
  try {
    const u = sessionStorage.getItem(LIST_URL_KEY)
    if (u?.startsWith(LIST_PATH) && !u.startsWith(`${LIST_PATH}/`)) return u
  } catch {
    // Storage blocked: the plain list.
  }
  return LIST_PATH
}

function typing(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  const tag = el.tagName
  return el.isContentEditable || tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
}

const notFound = (e: unknown) => e instanceof ConnectError && e.code === Code.NotFound

// /papers/documents/:id (papers/document-view.html): the head with the way back, the document's
// name, kind, sender, date and amount and its actions; the viewer on the left and the aside on the
// right with «Сведения» (what was read from it, its links, versions and copies), «Страницы» (the
// paper work) and «Обсуждение». Page, zoom, rotation and the aside's tab live in the URL
// (?page=2&zoom=150&rot=90&tab=pages); Esc and the back button return to the list as it was.
export function DocumentPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const location = useLocation()
  const [params, setParams] = useSearchParams()
  // One record whoever owns it: the header's Мои / Общие / Все means nothing here.
  usePageScopeMode('household')
  const nav = location.state as DocNavState | null
  const returnTo = nav?.returnTo?.startsWith('/') ? nav.returnTo : null
  const back = returnTo ?? listUrl()
  // Opened in the app (from the list, mail, tax, search): Back is one step back in history.
  const inApp = nav?.fromList === true || returnTo !== null

  const doc = useQuery(
    DocumentService.method.getDocument,
    { id },
    { retry: (n, e) => !notFound(e) && n < 2 },
  )

  const view = useMemo<ViewState>(
    () => ({
      page: parsePage(params.get('page')),
      zoom: parseZoom(params.get('zoom')),
      rotation: parseRotation(params.get('rot')),
    }),
    [params],
  )
  const tabParam = params.get('tab')
  const tab: TabId = (TABS as readonly string[]).includes(tabParam ?? '')
    ? (tabParam as TabId)
    : 'info'
  const patchParams = useCallback(
    (fn: (p: URLSearchParams) => void) =>
      setParams(
        (prev) => {
          const p = new URLSearchParams(prev)
          fn(p)
          return p
        },
        // Page turns, zoom steps and tabs would flood the history; Back returns to the list.
        { replace: true, state: location.state },
      ),
    [setParams, location.state],
  )
  const onViewChange = useCallback(
    (patch: Partial<ViewState>) =>
      patchParams((p) => {
        if (patch.page !== undefined) {
          if (patch.page <= 1) p.delete('page')
          else p.set('page', String(patch.page))
        }
        if (patch.zoom !== undefined) {
          const z = zoomParam(patch.zoom)
          if (z === null) p.delete('zoom')
          else p.set('zoom', z)
        }
        if (patch.rotation !== undefined) {
          if (patch.rotation === 0) p.delete('rot')
          else p.set('rot', String(patch.rotation))
        }
      }),
    [patchParams],
  )
  const setTab = (next: TabId) =>
    patchParams((p) => {
      if (next === 'info') p.delete('tab')
      else p.set('tab', next)
    })

  const goBack = useCallback(() => {
    if (inApp && window.history.length > 1) navigate(-1)
    else navigate(back)
  }, [inApp, navigate, back])

  // Esc returns to the list, unless something else (a field, a popover, full screen) takes it.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || e.isComposing) return
      if (typing(e.target) || document.fullscreenElement) return
      if (document.querySelector('[aria-modal="true"], [data-popover], [data-form-drawer]')) return
      e.preventDefault()
      goBack()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [goBack])

  const d = doc.data?.document
  const name = d ? d.label || d.title : ''
  useEffect(() => {
    if (!d) return
    const parts = [name, money(fmt, d), d.documentDate ? fmt.date(d.documentDate) : null]
    document.title = `${parts.filter(Boolean).join(' · ')} — lifeholder`
  }, [d, name, fmt])

  const backLink = (
    <Link
      to={back}
      className={s.back}
      aria-label={returnTo ? t('doc.backReturn') : t('doc.back')}
      title={returnTo ? t('doc.backReturn') : t('doc.back')}
      data-testid="document-back"
      onClick={(e) => {
        e.preventDefault()
        goBack()
      }}
    >
      <Icon name="back" size={18} />
    </Link>
  )

  if (doc.isPending)
    return (
      <div className={s.page} data-testid="document-page">
        <div className={s.head}>{backLink}</div>
        <Skeleton rows={6} label={t('doc.loading')} />
      </div>
    )
  if (doc.isError || !d)
    return (
      <div className={s.page} data-testid="document-page">
        <div className={s.head}>{backLink}</div>
        {notFound(doc.error) ? (
          <div data-testid="document-not-found">
            <EmptyState title={t('doc.notFound')} />
          </div>
        ) : (
          <div data-testid="document-error">
            <ErrorState error={doc.error} onRetry={() => void doc.refetch()} />
          </div>
        )}
      </div>
    )

  return (
    <div className={s.page} data-testid="document-page">
      <Head t={t} doc={d} back={backLink} onGone={() => navigate(LIST_PATH, { replace: true })} />
      <div className={s.body}>
        <div className={s.viewer}>
          <DocumentViewer
            src={`${fileUrl(d, true)}&v=${encodeURIComponent(d.sha256)}`}
            downloadUrl={fileUrl(d)}
            mimeType={d.mimeType}
            filename={d.filename}
            view={view}
            onViewChange={onViewChange}
            query={params.get('q') ?? undefined}
          />
        </div>
        <aside className={s.aside} aria-label={t('doc.details')} data-testid="document-detail">
          <Tabs
            label={t('doc.details')}
            size="sm"
            selectedKey={tab}
            onSelectionChange={setTab}
            items={[
              { id: 'info', label: t('doc.tab.info') },
              {
                id: 'pages',
                label: t('doc.tab.pages'),
                ...(d.pageCount ? { count: d.pageCount } : {}),
              },
              { id: 'talk', label: t('doc.tab.talk') },
            ]}
          >
            <TabPanel id="info">
              <div className={s.panel}>
                <InfoTab t={t} doc={d} />
              </div>
            </TabPanel>
            <TabPanel id="pages">
              <div className={s.panel}>
                <PaperTab doc={d} />
              </div>
            </TabPanel>
            <TabPanel id="talk">
              <div className={s.panel} data-testid="document-comments">
                {d.visibility === Visibility.PRIVATE && (
                  <p className={s.privateNote}>{t('doc.talkPrivate')}</p>
                )}
                <CommentsSection kind="document" id={d.id} headingClassName="doc-h3" />
              </div>
            </TabPanel>
          </Tabs>
        </aside>
      </div>
    </div>
  )
}

// The head (papers/document-view.html .vhead): back, the name with its kind, sender, date and
// whose it is, the amount, and the actions — «Изменить» and «Удалить…» for the owner.
function Head({
  t,
  doc,
  back,
  onGone,
}: {
  t: T
  doc: Document
  back: ReactNode
  onGone: () => void
}) {
  const docValueLabel = useDocValueLabel()
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const [editing, setEditing] = useState(false)
  const remove = useMutation(DocumentService.method.deleteDocument, {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
      onGone()
    },
  })
  const status = statusName(doc.status)
  const name = doc.label || doc.title
  return (
    <header className={s.head}>
      {back}
      <div className={s.titleBox}>
        <h1 className={s.title} data-testid="page-title" title={doc.filename}>
          {name}
        </h1>
        <div className={s.meta}>
          <Chip tone="outline">{t(typeKey(doc.docType))}</Chip>
          {doc.issuer && doc.issuer !== name && <span>{doc.issuer}</span>}
          <span className={s.num}>
            <DateText doc={doc} />
          </span>
          {doc.visibility === Visibility.PRIVATE ? (
            <Chip tone="private">{t('doc.onlyMine')}</Chip>
          ) : (
            <Chip tone="neutral">{t('visibility.household')}</Chip>
          )}
          {status !== 'extracted' && (
            <Chip tone={STATUS_TONE[status]}>{t(`status.${status}` as Key)}</Chip>
          )}
          {isRetired(doc) && <Chip tone="neutral">{t('doc.retired')}</Chip>}
        </div>
      </div>
      {doc.total?.amount && (
        <span className={s.amount} data-testid="document-amount">
          <Amount
            value={doc.total.amount}
            currency={doc.total.currency || doc.currency || 'EUR'}
            size="lg"
          />
        </span>
      )}
      <div className={s.actions}>
        {!isRetired(doc) && <ShareButton documents={[pickedDoc(doc)]} />}
        {doc.isMine && (
          <Button size="sm" onPress={() => setEditing(true)} data-testid="document-edit">
            {t('doc.edit')}
          </Button>
        )}
        <ButtonLink
          size="sm"
          variant="ghost"
          href={fileUrl(doc)}
          download={doc.filename}
          data-testid="document-download"
        >
          {t('detail.download')}
        </ButtonLink>
        <HistoryButton
          table="documents"
          id={doc.id}
          what={name || doc.filename}
          className="btn ghost sm"
          valueLabel={docValueLabel}
        />
        {doc.isMine && (
          <MenuButton
            label={t('doc.more')}
            iconOnly
            size="sm"
            variant="ghost"
            onAction={(key) => {
              if (key === 'delete')
                confirm({
                  ...question(t('doc.deleteDocConfirm', { name })),
                  icon: <Icon name="trash" />,
                  confirmLabel: t('doc.deleteDoc'),
                  onConfirm: () => remove.mutateAsync({ id: doc.id }),
                })
            }}
          >
            <MenuItem id="delete" icon={<Icon name="trash" size={14} />}>
              {t('doc.deleteDoc')}
            </MenuItem>
          </MenuButton>
        )}
        {!doc.isMine && (
          <span className={s.notMine} data-testid="document-not-mine">
            {t('detail.notMine')}
          </span>
        )}
      </div>
      {dialog}
      {remove.error != null && (
        <div className={s.error} role="alert">
          {t('doc.deleteFailed', { reason: errorText(remove.error) })}
        </div>
      )}
      {doc.isMine && <DocumentForm doc={doc} open={editing} onClose={() => setEditing(false)} />}
    </header>
  )
}

// The extraction as an object of unknown shape (model output): every field is checked.
type Json = Record<string, unknown>
const obj = (v: unknown): Json | null =>
  v && typeof v === 'object' && !Array.isArray(v) ? (v as Json) : null
const str = (v: unknown): string | null => (typeof v === 'string' && v.trim() !== '' ? v : null)

// What only an e-invoice (ZUGFeRD / XRechnung, extraction_provider "einvoice") carries.
interface EInvoiceFacts {
  invoiceNo: string | null
  periodStart: string | null
  periodEnd: string | null
  payable: string | null
  iban: string | null
  reference: string | null
  directDebit: boolean
  labourGross: string | null
}

interface Facts {
  vatId: string | null
  vat: { rate: number; amount: string }[]
  items: { desc: string; qty: number | null; amount: string | null; labour: boolean }[]
  einvoice: EInvoiceFacts | null
  taxCategory: string | null
  taxPerson: TaxPerson | null
  // The member a v2 extraction matched by name (tax_relevance.person_member_id), when it did.
  taxPersonMember: string | null
  taxYear: number | null
  deadline: string | null
  action: string | null
}

export function facts(extracted: unknown): Facts {
  const x = obj(extracted) ?? {}
  const amounts = obj(x.amounts) ?? {}
  const tax = obj(x.tax_relevance) ?? {}
  const vat = Array.isArray(amounts.vat)
    ? amounts.vat.flatMap((v) => {
        const o = obj(v)
        const amount = str(o?.amount)
        return o && typeof o.rate === 'number' && amount ? [{ rate: o.rate, amount }] : []
      })
    : []
  const items = Array.isArray(x.line_items)
    ? x.line_items.flatMap((v) => {
        const o = obj(v)
        const desc = str(o?.desc)
        return o && desc
          ? [
              {
                desc,
                qty: typeof o.qty === 'number' ? o.qty : null,
                amount: str(o.amount),
                labour: o.labour === true,
              },
            ]
          : []
      })
    : []
  const category = str(tax.category)
  return {
    vatId: str(obj(x.issuer)?.vat_id),
    vat,
    items,
    einvoice: einvoiceFacts(x),
    taxCategory: category && category !== 'none' ? category : null,
    taxPerson: taxPerson(str(tax.person)),
    taxPersonMember: str(tax.person_member_id),
    taxYear: typeof tax.year === 'number' ? tax.year : null,
    deadline: str(x.deadline),
    action: str(x.action_required),
  }
}

// tax_relevance.person as document_extraction v2 says it (ADR 0008 §6): v1's owner is self, spouse
// other_member, as the server reads them (documents.NormalizeTaxPerson); anything else is unknown.
function taxPerson(v: string | null): TaxPerson | null {
  if (v === null) return null
  if (v === 'owner') return 'self'
  if (v === 'spouse') return 'other_member'
  return (TAX_PERSONS as readonly string[]).includes(v) ? (v as TaxPerson) : 'unknown'
}

const TAX_PERSONS = ['self', 'other_member', 'joint', 'unknown'] as const
type TaxPerson = (typeof TAX_PERSONS)[number]

function einvoiceFacts(x: Json): EInvoiceFacts | null {
  const e = obj(x.einvoice)
  if (x.source !== 'einvoice' || !e) return null
  const period = obj(e.service_period) ?? {}
  const pay = obj(e.payment) ?? {}
  return {
    invoiceNo: str(e.invoice_number),
    periodStart: str(period.start),
    periodEnd: str(period.end),
    payable: str(pay.payable),
    iban: str(pay.iban),
    reference: str(pay.reference),
    directDebit: pay.direct_debit === true,
    labourGross: str(obj(e.labour)?.gross),
  }
}

const RELATED_KINDS = new Set([
  'transaction',
  'tax_item',
  'tax_finding',
  'email',
  'mail_extraction',
  'payslip',
  'shipment',
  'document',
])

function kindKey(kind: string): Key {
  return RELATED_KINDS.has(kind) ? (`doc.kind.${kind}` as Key) : 'doc.kind.other'
}

const ITEMS_SHOWN = 8

// «Сведения»: what was read from the document, its GiroCode, what it is linked to (records and
// cases), its versions and the paper original, its copies and the file itself.
function InfoTab({ t, doc }: { t: T; doc: Document }) {
  const { fmt } = useLocale()
  const f = useMemo(() => facts(doc.extracted), [doc.extracted])
  const members = useMembers()
  const [allItems, setAllItems] = useState(false)
  const related = useQuery(DocumentService.method.listRelatedDocumentRecords, { id: doc.id })
  const cur = doc.total?.currency || doc.currency || 'EUR'
  const rows: [Key, ReactNode][] = [
    ['detail.type', t(typeKey(doc.docType))],
    ['detail.date', <DateText key="d" doc={doc} />],
  ]
  const total = money(fmt, doc)
  if (total) rows.push(['doc.total', total])
  for (const v of f.vat)
    rows.push(['doc.vat', `${fmt.number(v.rate)} % · ${fmt.money(v.amount, cur)}`])
  if (doc.issuer) rows.push(['detail.issuer', doc.issuer])
  if (f.vatId) rows.push(['doc.vatId', f.vatId])
  if (f.taxCategory) {
    // The member the extraction matched by name, else whom it says (self: the document's owner).
    const matched =
      f.taxPersonMember && (f.taxPerson === 'self' || f.taxPerson === 'other_member')
        ? members.me?.household?.members.find((m) => m.id === f.taxPersonMember)
        : undefined
    const who = matched
      ? members.name(matched.id)
      : f.taxPerson && f.taxPerson !== 'unknown'
        ? t(`doc.taxPerson.${f.taxPerson}`)
        : ''
    rows.push([
      'doc.tax',
      [f.taxCategory.replaceAll('_', ' '), who, f.taxYear ? String(f.taxYear) : '']
        .filter(Boolean)
        .join(' · '),
    ])
  }
  const ei = f.einvoice
  if (ei) {
    rows.push(['doc.einvoice', doc.extractionModel ?? ''])
    if (ei.invoiceNo) rows.push(['doc.invoiceNo', ei.invoiceNo])
    if (ei.periodStart || ei.periodEnd)
      rows.push([
        'doc.servicePeriod',
        [ei.periodStart, ei.periodEnd].map((d) => (d ? fmt.date(d) : '…')).join(' – '),
      ])
    if (ei.payable && Number(ei.payable) !== Number(doc.total?.amount))
      rows.push(['doc.payable', fmt.money(ei.payable, cur)])
    if (ei.directDebit) rows.push(['doc.payment', t('doc.directDebit')])
    if (ei.iban) rows.push(['doc.iban', ei.iban])
    if (ei.reference) rows.push(['doc.reference', ei.reference])
    if (ei.labourGross) rows.push(['doc.labourTotal', fmt.money(ei.labourGross, cur)])
  }
  if (f.deadline) rows.push(['doc.deadline', fmt.date(f.deadline)])
  if (f.action) rows.push(['doc.action', f.action])
  const items = allItems ? f.items : f.items.slice(0, ITEMS_SHOWN)

  return (
    <>
      <section className="card">
        <h3 className="doc-h3">{t('doc.extracted')}</h3>
        {doc.summary && (
          <p className="small" data-testid="document-summary">
            {doc.summary}
          </p>
        )}
        <dl className="doc-kv">
          {rows.map(([k, v], i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: VAT rows repeat a key.
            <div className="kv" key={`${k}${i}`}>
              <dt>{t(k)}</dt>
              <dd>{v}</dd>
            </div>
          ))}
        </dl>
        {f.items.length > 0 && (
          <>
            <h3 className="doc-h3">{t('doc.items')}</h3>
            <table className="table doc-items" data-testid="document-items">
              <tbody>
                {items.map((it, i) => (
                  // biome-ignore lint/suspicious/noArrayIndexKey: line items have no ids.
                  <tr key={i}>
                    <td>
                      {it.qty !== null && it.qty !== 1 ? `${fmt.number(it.qty)} × ` : ''}
                      {it.desc}
                      {it.labour && (
                        <span className="chip doc-labour" data-testid="item-labour">
                          {t('doc.labour')}
                        </span>
                      )}
                    </td>
                    <td className="num">{it.amount ? fmt.money(it.amount, cur) : ''}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {f.items.length > ITEMS_SHOWN && !allItems && (
              <button type="button" className="btn ghost" onClick={() => setAllItems(true)}>
                {t('doc.itemsMore', { n: f.items.length - ITEMS_SHOWN })}
              </button>
            )}
          </>
        )}
      </section>

      <GiroCodeCard doc={doc} />

      <section className="card" data-testid="document-related">
        <h3 className="doc-h3">{t('doc.related')}</h3>
        {related.data && related.data.items.length > 0 ? (
          <ul className="doc-links">
            {related.data.items.map((r: Related) => (
              <li key={`${r.kind}:${r.id}`}>
                <span className="muted xsmall">{t(kindKey(r.kind))}</span>
                <Link to={currentUrl(r.url)} data-testid={`related-${r.kind}`}>
                  {r.title}
                </Link>
              </li>
            ))}
          </ul>
        ) : (
          <p className="muted small">{related.isPending ? '…' : t('doc.relatedNone')}</p>
        )}
      </section>
      <CaseLinks kind="document" id={doc.id} title={doc.label} />

      <VersionsPanel doc={doc} />
      <Copies t={t} doc={doc} />
      <FileFacts t={t} doc={doc} />
    </>
  )
}

// The owner's other copies of the same purchase, to compare and delete.
function Copies({ t, doc }: { t: T; doc: Document }) {
  const { confirm, dialog } = useConfirm()
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const qc = useQueryClient()
  const location = useLocation()
  const remove = useMutation(DocumentService.method.deleteDocument, {
    onSuccess: () => void qc.invalidateQueries({ queryKey: svcKey(DocumentService) }),
  })
  const dups = doc.duplicates
  if (dups.length === 0) return null
  return (
    <section className="card" data-testid="document-copies-panel">
      <h3 className="doc-h3">{t('doc.copies', { n: dups.length + 1 })}</h3>
      <p className="muted xsmall">{t('doc.copiesHint')}</p>
      <ul className="doc-links">
        <li className="doc-copy">
          <span className="grow">
            {doc.filename} <span className="muted xsmall">· {t('doc.thisCopy')}</span>
          </span>
        </li>
        {dups.map((c) => (
          <li key={c.id} className="doc-copy" data-testid="document-copy">
            <span className="grow">
              {c.filename || c.title}
              <span className="muted xsmall">
                {' '}
                · {t(`source.${sourceName(c.source)}`)} · {fmt.date(iso(c.createdAt))} ·{' '}
                {fmt.bytes(Number(c.sizeBytes))}
              </span>
            </span>
            <Link className="btn ghost" to={links.document(c.id)} state={location.state} replace>
              {t('doc.openCopy')}
            </Link>
            {doc.isMine && (
              <button
                type="button"
                className="btn ghost"
                disabled={remove.isPending}
                data-testid="document-copy-delete"
                onClick={() =>
                  confirm({
                    ...question(t('doc.deleteConfirm', { name: c.filename || c.title })),
                    icon: <Icon name="trash" />,
                    onConfirm: () => remove.mutateAsync({ id: c.id }),
                  })
                }
              >
                {t('doc.deleteCopy')}
              </button>
            )}
          </li>
        ))}
      </ul>
      {dialog}
      {remove.error != null && (
        <div className="notice error" role="alert">
          {t('doc.deleteFailed', { reason: errorText(remove.error) })}
        </div>
      )}
    </section>
  )
}

function FileFacts({ t, doc }: { t: T; doc: Document }) {
  const { fmt } = useLocale()
  const status = statusName(doc.status)
  const rows: [Key, ReactNode][] = [
    ['detail.file', doc.filename],
    ['detail.size', fmt.bytes(Number(doc.sizeBytes))],
    ['detail.added', fmt.dateTime(iso(doc.createdAt))],
    ['detail.source', t(`source.${sourceName(doc.source)}`)],
    [
      'detail.status',
      <Chip key="s" tone={STATUS_TONE[status]}>
        {t(`status.${status}` as Key)}
      </Chip>,
    ],
    [
      'detail.visibility',
      t(doc.visibility === Visibility.HOUSEHOLD ? 'visibility.household' : 'visibility.private'),
    ],
  ]
  if (doc.extractionModel) rows.push(['detail.extractedBy', doc.extractionModel])
  return (
    <section className="card" data-testid="document-file">
      <h3 className="doc-h3">{t('doc.file')}</h3>
      <dl className="doc-kv">
        {rows.map(([k, v]) => (
          <div className="kv" key={k}>
            <dt>{t(k)}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}
