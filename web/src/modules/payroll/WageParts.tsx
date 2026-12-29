import { useId } from 'react'
import type { Payslip, WageBasis, WageSummary } from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { intlLocale } from '../../i18n/format.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import type { T } from './IncomePage.tsx'
import s from './income.module.css'
import {
  amt,
  certPeriod,
  gapMonths,
  monthList,
  PayslipKind,
  PayslipStatus,
  sumAmounts,
  sumIf,
  WageBasisKind,
} from './queries.ts'

// Where a year's wages come from (payroll resolves duplicates and corrections, every month counts
// once): per person and employer the year's totals, the basis lines with their warnings, and the
// twelve months with the certificate periods and the months no payslip covers.

export function basisLine(t: T, b: WageBasis, x: WageSummary, year: number): string {
  if (b.kind === WageBasisKind.CERTIFICATE) {
    return t(b.corrected ? 'wage.basisCertCorrected' : 'wage.basisCert', certPeriod(b, year))
  }
  return t(x.certificate ? 'wage.basisSlips' : 'wage.basisSlipsNoCert', {
    months: monthList(b.months),
  })
}

const basisKind = (b: WageBasis) =>
  b.kind === WageBasisKind.CERTIFICATE ? 'certificate' : 'payslips'

export function Summaries({
  t,
  summaries,
  slips,
  year,
  gaps,
}: {
  t: T
  summaries: readonly WageSummary[]
  slips: readonly Payslip[]
  year: number
  // The missing months are the caller's own, worked out from all their payslips: never on the
  // spouse's card (their private payslips are not here) nor in «Общие» (the caller's are not all).
  gaps: boolean
}) {
  if (summaries.length === 0) return null
  return (
    <div className={s.summaries} data-testid="payroll-summaries">
      {summaries.map((x) => (
        <SummaryCard
          key={`${x.personId}|${x.employer}`}
          t={t}
          x={x}
          slips={slips}
          year={year}
          gaps={gaps && x.isMine}
        />
      ))}
    </div>
  )
}

// One person's year with an employer: the gross with what it is the sum of, the deductions, the
// basis lines and the months grid.
function SummaryCard({
  t,
  x,
  slips,
  year,
  gaps: withGaps,
}: {
  t: T
  x: WageSummary
  slips: readonly Payslip[]
  year: number
  gaps: boolean
}) {
  const { fmt } = useLocale()
  const id = useId()
  const gaps = withGaps ? gapMonths(x, slips, year, new Date()) : []
  const rows: [string, string][] = [
    [t('payroll.lohnsteuer'), amt(x.lohnsteuer)],
    ['Soli', amt(x.soli)],
    ['KiSt', amt(x.kirchensteuer)],
    [
      t('payroll.sv'),
      sumAmounts(amt(x.kvEmployee), amt(x.pvEmployee), amt(x.rvEmployee), amt(x.avEmployee)),
    ],
  ]
  if (x.bav) rows.push([t('payroll.bav'), amt(x.bav)])
  // Certificate lines tax reads beyond the basics, when printed.
  const extra: [string, string | undefined][] = [
    [t('summary.commute17'), x.commuteTaxFree?.amount],
    [t('summary.commute18'), x.commuteFlatTaxed?.amount],
    [t('summary.ag24'), sumIf(x.kvEmployerFree, x.pkvEmployerFree, x.pvEmployerFree)],
    [t('summary.pkv28'), x.pkvReported?.amount],
    [t('summary.kist13'), x.kirchensteuerOneoff?.amount],
  ]
  for (const [k, v] of extra) if (v) rows.push([k, v])
  return (
    <section className={s.card} aria-labelledby={id} data-testid="payroll-summary">
      <header className={s.cardHead}>
        <h2 id={id} className={s.h}>
          {x.employer || t('payroll.summary')}
        </h2>
        <Chip tone={x.isMine ? 'private' : 'neutral'}>
          {x.isMine ? t('payroll.mine') : t('payroll.spouse')}
        </Chip>
      </header>
      <div className={s.gross}>
        <span className={s.muted}>{t('payroll.gross')}</span>
        <Amount value={amt(x.gross)} tone="none" size="lg" />
        <span className={s.muted}>
          {x.certificate && x.payslipMonths === 0
            ? t('payroll.summaryCert')
            : t('payroll.summaryPayslips', { n: x.payslipMonths })}
          {x.taxClass ? ` · ${t('payroll.taxClass', { n: x.taxClass })}` : ''}
        </span>
      </div>
      <BasisLines t={t} x={x} year={year} />
      <dl className={s.kv}>
        {rows.map(([k, v]) => (
          <div key={k} className={s.kvRow}>
            <dt>{k}</dt>
            <dd>{fmt.money(v)}</dd>
          </div>
        ))}
      </dl>
      <MonthsGrid t={t} x={x} slips={slips} year={year} />
      {gaps.length > 0 && (
        <p className={s.warn} data-testid="payroll-gaps">
          {t('wage.gaps', { months: monthList(gaps) })}
        </p>
      )}
    </section>
  )
}

function BasisLines({ t, x, year }: { t: T; x: WageSummary; year: number }) {
  const { fmt } = useLocale()
  return (
    <ul className={s.basis} data-testid="wage-basis">
      {x.basis.map((b) => (
        <li
          key={`${b.kind}-${b.periodFrom ?? b.from}-${b.periodTo ?? b.to}`}
          data-testid={`wage-basis-${basisKind(b)}`}
        >
          {basisLine(t, b, x, year)} · {fmt.money(amt(b.gross))}
        </li>
      ))}
      {x.mismatch && (
        <li className={s.warn} data-testid="wage-mismatch">
          {t('wage.mismatch', { amount: fmt.money(amt(x.mismatch).replace(/^-/, '')) })}
        </li>
      )}
      {x.restated && (
        <li data-testid="wage-restated">
          {t('wage.restated', { amount: fmt.money(amt(x.restated).replace(/^-/, '')) })}
        </li>
      )}
      {x.uncovered && (
        <li className={s.warn} data-testid="wage-uncovered">
          {t('wage.uncovered', {
            amount: fmt.money(amt(x.uncovered)),
            month: monthList([x.uncoveredBefore ?? 1]),
          })}
        </li>
      )}
      {x.derivedMonths.length > 0 && (
        <li data-testid="wage-derived">
          {t('wage.derived', { months: monthList(x.derivedMonths) })}
        </li>
      )}
      {x.needsReview > 0 && (
        <li className={s.warn} data-testid="wage-review">
          {t('wage.review', { n: x.needsReview })}
        </li>
      )}
      {x.duplicates > 0 && (
        <li data-testid="wage-duplicates">{t('wage.duplicates', { n: x.duplicates })}</li>
      )}
    </ul>
  )
}

const MONTHS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]

// Twelve months of one person's employer (four a row on a phone, six or twelve wider): per month the
// Steuer-Brutto (else gross) of the payslips that count — the regular one and a Sonderabrechnung
// next to it — their collapsed copies, review and equity marks; a month a certificate covers is
// tinted, and the certificates' periods are listed under it. The server says which payslips belong
// to the summary (payslip_ids): it matches employer spellings and copies, the client does not guess.
export function MonthsGrid({
  t,
  x,
  slips,
  year,
}: {
  t: T
  x: WageSummary
  slips: readonly Payslip[]
  year: number
}) {
  const { fmt, locale } = useLocale()
  const ids = new Set(x.payslipIds)
  const byMonth = new Map<number, Payslip[]>()
  for (const p of slips) {
    if (p.status !== PayslipStatus.CANONICAL || !ids.has(p.id)) continue
    const m = Number(p.period.slice(5, 7))
    byMonth.set(m, [...(byMonth.get(m) ?? []), p])
  }
  const certs = x.basis.filter((b) => b.kind === WageBasisKind.CERTIFICATE)
  const short = new Intl.DateTimeFormat(intlLocale(locale), { month: 'short' })
  return (
    <div className={s.grid} data-testid="months-grid">
      <span className={s.muted}>{t('wage.grid', { employer: x.employer || '—' })}</span>
      <ol className={s.months}>
        {MONTHS.map((m) => {
          const ps = byMonth.get(m) ?? []
          const covered = certs.some((b) => m >= b.from && m <= b.to)
          const review = ps.flatMap((p) => p.review)
          const copies = ps.reduce((n, p) => n + p.copies, 0)
          const supplement = ps.some((p) => p.kind === PayslipKind.SUPPLEMENT)
          const value = ps.reduce((sum, p) => sum + Number(amt(p.taxGross ?? p.gross)), 0)
          const state =
            review.length > 0 ? 'review' : ps.length > 0 ? 'slip' : covered ? 'covered' : 'empty'
          const title = [
            covered ? t('wage.cellCovered') : '',
            ps.length > 0 ? '' : t('wage.cellEmpty'),
            supplement ? t('wage.kind.supplement') : '',
            ...review.map((r) => t(`wage.r.${r}` as Parameters<T>[0])),
            ps.length > 0 ? fmt.money(value.toFixed(2)) : '',
          ]
            .filter(Boolean)
            .join(' · ')
          return (
            <li
              key={m}
              className={s.cell}
              data-state={state}
              data-covered={covered ? '' : undefined}
              title={title || undefined}
              data-testid={`mg-${m}`}
            >
              <span className={s.cellMonth}>{short.format(new Date(year, m - 1, 1))}</span>
              <span className={s.cellValue} data-testid={`mg-value-${m}`}>
                {/* Whole euros: twelve cells (four a row on a phone) have no room for cents;
                    the exact sum is in the cell's title and in the payslips' list. */}
                {ps.length > 0 ? fmt.amount(Math.round(value), 0) : '—'}
              </span>
              <span className={s.marks}>
                {copies > 0 && <span data-testid={`mg-copies-${m}`}>×{copies + 1}</span>}
                {supplement && <span data-testid={`mg-supplement-${m}`}>+S</span>}
                {review.length > 0 && <span className={s.warn}>!</span>}
                {ps.some((p) => p.equity) && <span>RSU</span>}
              </span>
            </li>
          )
        })}
      </ol>
      {certs.length > 0 && (
        <ul className={s.certs}>
          {certs.map((b) => {
            const { from, to } = certPeriod(b, year)
            return (
              <li key={`${b.periodFrom ?? b.from}-${b.periodTo ?? b.to}`} data-testid="mg-cert">
                <Chip tone="accent">
                  {t('wage.gridCert')} {from}–{to}
                </Chip>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
