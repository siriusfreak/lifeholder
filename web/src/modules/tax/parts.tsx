import { Fragment, type ReactNode, useState } from 'react'
import { Link } from 'react-router'
import { links } from '../../app/links.ts'
import type { Citation, Evidence, TaxPerson } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { DocLink } from '../../ui/viewer/docLink.tsx'
import { taxPath } from './paths.ts'
import { groupCitations, isPayslip, refParts } from './rpc.ts'
import { EVIDENCE_SHOWN, evidenceLabel, plural, type T } from './shared.tsx'
import css from './tax.module.css'

// Pieces the rewritten tax views share (proto types): who a record is, an evidence record's
// link and chip, a finding's or a sheet line's citations.

// "мой" / the spouse's name / "общий" for a person-scoped record.
export function whoLabel(t: T, personUserId: string | undefined, persons: readonly TaxPerson[]) {
  if (!personUserId) return t('who.household')
  const p = persons.find((x) => x.userId === personUserId)
  if (!p) return t('who.spouse')
  return p.isMe ? t('who.mine') : p.displayName || t('who.spouse')
}

// The year's payslips («План и капитал → Доходы»), where they are listed by month.
export function payrollPath(year: number): string {
  return `/plan/income?year=${year}`
}

// The in-app page of an evidence record, null for a kind without one. A document opens in the
// viewer (DocLink keeps the way back).
export function evidenceHref(kind: string, id: string, year: number): string | null {
  switch (kind) {
    case 'document':
      return links.record('document', id)
    case 'transaction':
    case 'subscription':
    case 'broker_event':
    case 'payslip':
      return links.record(kind, id)
    case 'tax_item':
      return taxPath(year, 'declaration', 'items', { open: `tax_item:${id}` })
    default:
      return null
  }
}

export function EvidenceLink({
  kind,
  id,
  year,
  className,
  children,
}: {
  kind: string
  id: string
  year: number
  className?: string | undefined
  children: ReactNode
}) {
  if (kind === 'document') {
    return (
      <DocLink id={id} className={className} testId="tax-evidence-document">
        {children}
      </DocLink>
    )
  }
  const href = evidenceHref(kind, id, year)
  if (!href) return <span className={className}>{children}</span>
  return (
    <Link to={href} className={className}>
      {children}
    </Link>
  )
}

const ROLES = ['receipt', 'order', 'invoice', 'payment', 'refund', 'contract', 'certificate']

// What an evidence record is, in the UI's formats: «12.03.2025 · <payee> · 74,95 €».
function evidenceText(e: EvidenceLike, fmt: ReturnType<typeof useLocale>['fmt']): string {
  const parts: string[] = []
  if (e.date) parts.push(fmt.date(e.date))
  if (e.title) parts.push(e.title)
  if (e.amount) parts.push(fmt.money(e.amount, e.currency ?? 'EUR'))
  return parts.join(' · ')
}

// An evidence record of any tax package (tax.v1, taxpurchases.v1, taxinsurance.v1, taxextras.v1
// carry the same fields).
export type EvidenceLike = Omit<Evidence, '$typeName' | '$unknown'>

// One evidence record: its role (чек, платёж…) as a link to it; a record the viewer may not see is
// a plain chip «из почты Anna» (the API sends no id for it).
// detailed: «платёж: Musterhost · 9,99 €» (a drawer has room for what the record is), else the role
// alone with the text as its title.
export function EvidenceChip({
  t,
  e,
  year,
  detailed,
}: {
  t: T
  e: EvidenceLike
  year: number
  detailed?: boolean
}) {
  const { fmt } = useLocale()
  if (e.hidden || !e.subjectId) {
    return (
      <span data-testid="tax-evidence-hidden">
        <Chip tone="private">
          {e.ownerName ? t('evidence.hidden', { owner: e.ownerName }) : t('evidence.hiddenNoOwner')}
        </Chip>
      </span>
    )
  }
  const role = ROLES.includes(e.role)
    ? t(`role.${e.role as 'receipt'}`)
    : evidenceLabel(t, e.subjectKind)
  const text = evidenceText(e, fmt)
  const label = detailed && text ? `${role}: ${text}` : role
  if (e.subjectKind === 'mail_extraction') {
    return e.url ? (
      <Link to={e.url} className={css.ev} title={text || undefined}>
        {label}
      </Link>
    ) : (
      <span className={css.ev}>{label}</span>
    )
  }
  return (
    <span title={text || undefined}>
      <EvidenceLink kind={e.subjectKind} id={e.subjectId} year={year} className={css.ev}>
        {label}
      </EvidenceLink>
    </span>
  )
}

// A record's evidence: documents first, payments after by date; «ещё N» past a few.
export function EvidenceChips({
  t,
  evidence,
  year,
  detailed,
}: {
  t: T
  evidence: readonly EvidenceLike[]
  year: number
  detailed?: boolean
}) {
  const [all, setAll] = useState(false)
  if (evidence.length === 0) return <Chip tone="danger">{t('evidence.none')}</Chip>
  const seenHidden = new Set<string>()
  const visible = evidence.filter((e) => {
    if (!(e.hidden || !e.subjectId)) return true
    const k = e.ownerName ?? ''
    if (seenHidden.has(k)) return false
    seenHidden.add(k)
    return true
  })
  const sorted = [
    ...visible.filter((e) => e.role !== 'payment'),
    ...visible
      .filter((e) => e.role === 'payment')
      .sort((a, b) => (a.date ?? '').localeCompare(b.date ?? '')),
  ]
  const shown =
    all || sorted.length <= EVIDENCE_SHOWN + 1 ? sorted : sorted.slice(0, EVIDENCE_SHOWN)
  const rest = sorted.length - shown.length
  return (
    <span className={css.evs}>
      {shown.map((e, i) => (
        <EvidenceChip
          key={e.id ?? `${e.subjectKind}:${e.subjectId ?? i}:${e.role}`}
          t={t}
          e={e}
          year={year}
          {...(detailed ? { detailed } : {})}
        />
      ))}
      {rest > 0 && (
        <button type="button" className={css.ev} onClick={() => setAll(true)}>
          {t('evidence.more', { n: String(rest) })}
        </button>
      )}
    </span>
  )
}

// A finding's citations: its records (an employer's payslips as one link to the year's payslips,
// the source's other records as their own links), in-app sources, and the laws and parameters
// folded under «Нормы и параметры: N».
export function FindingCitations({
  t,
  cites,
  year,
}: {
  t: T
  cites: readonly Citation[]
  year: number
}) {
  const { locale } = useLocale()
  const [all, setAll] = useState(false)
  const evidence = cites.filter((c) => c.ref)
  const inApp = cites.filter((c) => !c.ref && c.url?.startsWith('/'))
  const laws = cites.filter((c) => !c.ref && !inApp.includes(c))
  const groups = groupCitations(evidence).flatMap((g) => {
    const slips = g.cites.filter(isPayslip).length
    const payroll =
      slips > 0
        ? [
            {
              key: `${g.label}:payroll`,
              node: (
                <Link to={payrollPath(year)}>
                  {`${g.label} · ${plural(t, locale, 'sheet.payslips', slips)}`}
                </Link>
              ),
            },
          ]
        : []
    return payroll.concat(
      g.cites.flatMap((c) => {
        const [kind, id] = refParts(c.ref)
        if (kind === 'payslip' || !evidenceHref(kind, id, year)) return []
        return [
          {
            key: c.ref ?? c.label,
            node: (
              <EvidenceLink kind={kind} id={id} year={year}>
                {c.label}
              </EvidenceLink>
            ),
          },
        ]
      }),
    )
  })
  const shown =
    all || groups.length <= EVIDENCE_SHOWN + 1 ? groups : groups.slice(0, EVIDENCE_SHOWN)
  const rest = groups.length - shown.length
  return (
    <span className={css.citesRow}>
      {shown.map((g) => (
        <Fragment key={g.key}>{g.node}</Fragment>
      ))}
      {rest > 0 && (
        <button
          type="button"
          className={css.ev}
          data-testid="tax-finding-evidence-more"
          onClick={() => setAll(true)}
        >
          {t('evidence.more', { n: String(rest) })}
        </button>
      )}
      {inApp.map((c) => (
        <Link key={c.url} to={inAppUrl(c.url ?? '/')} data-testid="tax-finding-link">
          {c.url === '/invest' ? t('link.invest') : c.label}
        </Link>
      ))}
      {laws.length > 0 && (
        <details className={css.laws}>
          <summary>{t('findings.sources', { count: laws.length })}</summary>
          <ul>
            {laws.map((c) => (
              <li key={`${c.label}:${c.url ?? ''}`}>
                {c.url ? <LawLink href={c.url}>{c.label}</LawLink> : c.label}
                {c.verified === false && (
                  <>
                    {' '}
                    <Chip tone="warn">{t('params.unverified')}</Chip>
                  </>
                )}
              </li>
            ))}
          </ul>
        </details>
      )}
    </span>
  )
}

// The server cites some pages by their old address (/invest); they live under the hubs now.
function inAppUrl(url: string): string {
  return url === '/invest' ? links.hub('plan', { tab: 'invest' }) : url
}

// A law or parameter source of the tax catalogue (params.go: gesetze-im-internet.de, the BMF): our
// own addresses, opened in a new tab as before.
export function LawLink({ href, children }: { href: string; children: ReactNode }) {
  if (!/^https?:\/\//.test(href)) return <>{children}</>
  return (
    <a href={href} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  )
}
