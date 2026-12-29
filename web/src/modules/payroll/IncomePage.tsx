import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useCallback, useEffect, useMemo } from 'react'
import { listScope } from '../../api/listScope.ts'
import type { OpenRef } from '../../app/links.ts'
import { type Scope, useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { PlanHeader } from '../../components/plan/PlanHeader.tsx'
import type {
  Payslip,
  SalaryMatch,
  WageSummary,
} from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  type RecordGroup,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { PeriodPicker } from '../../ui/PeriodPicker.tsx'
import { WorkdaySummary } from '../documents/WorkdaySummary.tsx'
import { FixForm } from './FixForm.tsx'
import { messages } from './i18n.ts'
import s from './income.module.css'
import { PayslipDrawer } from './PayslipDrawer.tsx'
import {
  amt,
  canonicalSlips,
  inScope,
  monthName,
  PayrollService,
  PayslipKind,
  PayslipParser,
  salaryName,
  salaryProblem,
  statusName,
  sumAmounts,
  yearsOffered,
} from './queries.ts'
import { SalaryChip, SalaryExtras } from './SalaryParts.tsx'
import { Summaries } from './WageParts.tsx'

export type T = TFunction<MessageKey<typeof messages>>

type IncomeState = { year: number; open: OpenRef | null; doc: string }

// A link to a payslip may not know its year (a forecast's salary, an old documents link with
// ?doc=, a year in the URL that is not the payslip's): when the year shown does not have it, the
// years either side are looked up and the page moves to the one that does, the payslip open.
function useLinkedPayslip(
  p: IncomeState,
  set: (patch: Partial<IncomeState>, opts?: { replace?: boolean }) => void,
  scope: Scope,
  slips: readonly Payslip[] | undefined,
) {
  const id = p.open?.kind === 'payslip' ? p.open.id : null
  const doc = p.doc
  const is = useCallback(
    (x: Payslip) => (id ? x.id === id : doc ? x.documentId === doc : false),
    [id, doc],
  )
  const here = slips?.find(is)
  const missing = slips !== undefined && (id !== null || doc !== '') && !here
  const min = YEARS[0] ?? 2000
  const max = NOW.getFullYear()
  const prevQ = useQuery(
    PayrollService.method.listPayslips,
    { year: p.year - 1, scope: listScope[scope] },
    { enabled: missing && p.year - 1 >= min },
  )
  const nextQ = useQuery(
    PayrollService.method.listPayslips,
    { year: p.year + 1, scope: listScope[scope] },
    { enabled: missing && p.year + 1 <= max },
  )
  useEffect(() => {
    if (doc && here) {
      set({ doc: '', open: { kind: 'payslip', id: here.id } }, { replace: true })
      return
    }
    if (!missing) return
    for (const [q, y] of [
      [prevQ, p.year - 1],
      [nextQ, p.year + 1],
    ] as const) {
      const hit = q.data?.items.find(is)
      if (hit) {
        set({ year: y, doc: '', open: { kind: 'payslip', id: hit.id } }, { replace: true })
        return
      }
    }
  }, [doc, here, missing, prevQ, nextQ, p.year, is, set])
}

// DATEV Arbeitnehmer online: payslips are downloaded there by hand (no employee API).
export const ANO_URL = 'https://apps.datev.de/ano'

const NOW = new Date()
const YEARS = yearsOffered(NOW)

// The year (?year=, the old documents' filter=payroll&year= lands here), the payslip open in its
// drawer (?open=payslip:<id>) and the one being corrected (?fix=<id>).
const schema = {
  year: param.int({ fallback: NOW.getFullYear(), min: YEARS[0] ?? 2000, max: NOW.getFullYear() }),
  open: param.open(),
  fix: param.string({ max: 64 }),
  // An old documents link's payslip document (?filter=payroll&doc=): opened as its payslip.
  doc: param.string({ max: 64 }),
}

// «План и капитал → Доходы» (owner decision: payroll leaves the documents' filter) on
// lifeholder.payroll.v1. Payslips are private to their person, partly from mail: the spouse sees one
// only when it is shared, so the page follows Мои / Общие / Все. First what to do (a DATEV notice, a
// payslip to correct, a salary credit that differs or never came), the year's figures, then per
// person and employer the year's totals with where they come from and the twelve months with their
// gaps, the payslips as a list whose rows open a drawer (amounts, the salary credit, copies, the
// document by ?open=document:), the employer's one-off payments and the workdays of the year.
export function IncomePage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const { scope } = useScope()
  const year = p.year
  const slipsQ = useQuery(PayrollService.method.listPayslips, { year, scope: listScope[scope] })
  const summaryQ = useQuery(PayrollService.method.getWageSummary, {
    year,
    scope: listScope[scope],
  })
  const salaryQ = useQuery(PayrollService.method.listSalaryMatches, { year })
  const slips = slipsQ.data?.items ?? []
  // The server sums «Общие» from the shared payslips only; the filter keeps a stale answer of
  // another scope off the page while the new one loads.
  const summaries = useMemo(
    () => (summaryQ.data?.items ?? []).filter((x) => inScope(scope, x.isMine, x.visibility)),
    [summaryQ.data, scope],
  )
  const matches = salaryQ.data?.items ?? []
  useLinkedPayslip(p, set, scope, slipsQ.isSuccess ? slips : undefined)
  const openId = p.open?.kind === 'payslip' ? p.open.id : null
  const fixing = p.fix ? slips.find((x) => x.id === p.fix) : undefined
  return (
    <div className={s.page} data-testid="income-page">
      <PlanHeader>
        <HelpPopover title={t('page.help')} testId="income-help">
          {t('page.lead')}
        </HelpPopover>
        <PeriodPicker
          label={t('payroll.year')}
          value={{ kind: 'year', year }}
          granularity="year"
          presets={['thisYear', 'lastYear']}
          minYear={YEARS[0] ?? 2000}
          testId="payroll-year"
          onChange={(v) => {
            if (v.kind === 'year') set({ year: v.year, open: null })
          }}
        />
      </PlanHeader>
      {slipsQ.isPending ? (
        <Skeleton rows={6} label={t('payroll.loading')} />
      ) : slipsQ.isError ? (
        <div data-testid="payslips-error">
          <ErrorState error={slipsQ.error} onRetry={() => void slipsQ.refetch()} />
        </div>
      ) : (
        <RecordTracker
          testId="income-tracker"
          actions={
            <Actions
              t={t}
              slips={slips}
              matches={matches}
              onOpen={(id) => set({ open: { kind: 'payslip', id } })}
              onFix={(id) => set({ fix: id })}
            />
          }
          kpis={<Kpis t={t} slips={slips} summaries={summaries} />}
          list={
            <>
              <Summaries
                t={t}
                summaries={summaries}
                slips={slips}
                year={year}
                gaps={scope !== 'household'}
              />
              <Payslips
                t={t}
                year={year}
                slips={slips}
                matches={matches}
                openId={openId}
                onOpen={(id) => set({ open: { kind: 'payslip', id } })}
              />
              <SalaryExtras t={t} list={matches} />
              <div className={s.workdays}>
                <WorkdaySummary year={year} />
              </div>
            </>
          }
        />
      )}
      <PayslipDrawer
        t={t}
        slips={slips}
        matches={matches}
        id={p.fix ? null : openId}
        onMove={(id) => set({ open: { kind: 'payslip', id } })}
        onFix={(id) => set({ fix: id })}
        onClose={() => set({ open: null })}
      />
      <FixForm t={t} p={fixing} onClose={() => set({ fix: '' })} />
    </div>
  )
}

// «Что сделать»: a DATEV notice from mail (the payslip waits in Arbeitnehmer online), an own
// payslip with implausible values (it feeds no tax until fixed), and an own salary credit that
// differs from the payslip or never came. The salary check against the bank runs from its head.
function Actions({
  t,
  slips,
  matches,
  onOpen,
  onFix,
}: {
  t: T
  slips: readonly Payslip[]
  matches: readonly SalaryMatch[]
  onOpen: (id: string) => void
  onFix: (id: string) => void
}) {
  const { fmt, locale } = useLocale()
  const notices = useQuery(PayrollService.method.listPayslipNotices, {})
  const dismiss = useMutation(PayrollService.method.dismissPayslipNotice)
  const check = useMutation(PayrollService.method.checkSalary)
  const items: ActionItem[] = []
  for (const n of notices.data?.items ?? []) {
    items.push({
      id: `notice-${n.id}`,
      chip: { label: 'DATEV', tone: 'info' },
      text: (
        <span data-testid="payroll-notice">
          {t('payroll.notice', {
            date: n.receivedAt ? fmt.date(timestampDate(n.receivedAt)) : '',
          })}{' '}
          <a className={s.ext} href={ANO_URL} target="_blank" rel="noopener noreferrer">
            {t('payroll.noticeOpen')}
          </a>
        </span>
      ),
      action: {
        label: t('payroll.noticeDismiss'),
        isDisabled: dismiss.isPending,
        onPress: () => dismiss.mutate({ id: n.id }, { onSettled: () => void notices.refetch() }),
      },
    })
  }
  for (const p of slips) {
    if (!p.isMine || p.review.length === 0) continue
    items.push({
      id: `review-${p.id}`,
      chip: { label: t('wage.needsReview'), tone: 'warn' },
      text: `${monthName(p.period, locale)} · ${p.employer} · ${p.review
        .map((r) => t(`wage.r.${r}` as Parameters<T>[0]))
        .join(', ')}`,
      action: { label: t('wage.fix'), onPress: () => onFix(p.id) },
    })
  }
  for (const m of matches) {
    if (!m.isMine || !m.payslipId || !salaryProblem(m.status)) continue
    const id = m.payslipId
    items.push({
      id: `salary-${id}`,
      chip: { label: t(`salary.status.${salaryName(m.status)}`), tone: 'danger' },
      text: `${monthName(m.period, locale)} · ${m.employer}${
        m.difference ? ` · ${t('salary.diff', { amount: fmt.money(amt(m.difference)) })}` : ''
      }`,
      action: { label: t('open'), onPress: () => onOpen(id) },
    })
  }
  const mine = slips.some((p) => p.isMine)
  return (
    <ActionStrip
      title={t('actions.title')}
      items={items}
      {...(mine
        ? {
            onCheck: () => check.mutate({}),
            checking: check.isPending,
            checkLabel: check.isSuccess ? t('salary.checkQueued') : t('salary.check'),
          }
        : {})}
      testId="income-actions"
    />
  )
}

// Брутто за год · Налоги · Соцстрахование · Нетто: the totals of the people and employers in
// scope (a Lohnsteuerbescheinigung where there is one, else the payslips), net from the payslips.
function Kpis({
  t,
  slips,
  summaries,
}: {
  t: T
  slips: readonly Payslip[]
  summaries: readonly WageSummary[]
}) {
  const rows = canonicalSlips(slips).rows
  const net = rows.length > 0 ? sumAmounts(...rows.map((p) => amt(p.net))) : undefined
  const months = new Set(rows.map((p) => p.period)).size
  const sum = (pick: (x: WageSummary) => string[]) =>
    summaries.length > 0 ? sumAmounts(...summaries.flatMap(pick)) : undefined
  const gross = sum((x) => [amt(x.gross)])
  const taxes = sum((x) => [amt(x.lohnsteuer), amt(x.soli), amt(x.kirchensteuer)])
  const sv = sum((x) => [
    amt(x.kvEmployee),
    amt(x.pvEmployee),
    amt(x.rvEmployee),
    amt(x.avEmployee),
  ])
  const items: Kpi[] = [
    {
      id: 'gross',
      label: t('kpi.gross'),
      value: gross ? <Amount value={gross} tone="none" /> : '—',
      sub: t('kpi.months', { n: months }),
    },
    {
      id: 'taxes',
      label: t('kpi.taxes'),
      value: taxes ? <Amount value={taxes} tone="none" /> : '—',
    },
    { id: 'sv', label: t('payroll.sv'), value: sv ? <Amount value={sv} tone="none" /> : '—' },
    {
      id: 'net',
      label: t('kpi.net'),
      value: net ? <Amount value={net} tone="none" /> : '—',
      sub: t('kpi.netSub'),
    },
  ]
  return (
    <div data-testid="income-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

function PayslipChips({ t, p }: { t: T; p: Payslip }) {
  const { fmt } = useLocale()
  return (
    <>
      {statusName(p.status) !== 'canonical' && (
        <Chip>
          <span data-testid="payslip-status">
            {t(`wage.status.${statusName(p.status)}` as Parameters<T>[0])}
          </span>
        </Chip>
      )}
      {p.kind === PayslipKind.CORRECTION && <Chip tone="info">{t('wage.kind.correction')}</Chip>}
      {p.kind === PayslipKind.SUPPLEMENT && <Chip tone="info">{t('wage.kind.supplement')}</Chip>}
      {p.review.length > 0 && (
        <span
          title={p.review.map((r) => t(`wage.r.${r}` as Parameters<T>[0])).join(' · ')}
          data-testid="payslip-review"
        >
          <Chip tone="warn">{t('wage.needsReview')}</Chip>
        </span>
      )}
      {p.equity && (
        <span data-testid="payslip-equity">
          <Chip>{t('wage.equity', { amount: fmt.money(amt(p.equity), p.currency) })}</Chip>
        </span>
      )}
    </>
  )
}

export { PayslipChips }

// The payslips that count (copies and replaced ones collapse under them, the drawer shows them),
// by person when both are on screen; a row opens the payslip's drawer.
function Payslips({
  t,
  year,
  slips,
  matches,
  openId,
  onOpen,
}: {
  t: T
  year: number
  slips: readonly Payslip[]
  matches: readonly SalaryMatch[]
  openId: string | null
  onOpen: (id: string) => void
}) {
  const { fmt, locale } = useLocale()
  const { rows, copies } = useMemo(() => canonicalSlips(slips), [slips])
  const bySlip = useMemo(() => {
    const m = new Map<string, SalaryMatch>()
    for (const x of matches) if (x.payslipId) m.set(x.payslipId, x)
    return m
  }, [matches])
  const groups = useMemo((): RecordGroup<Payslip>[] | undefined => {
    const mine = rows.filter((p) => p.isMine)
    const theirs = rows.filter((p) => !p.isMine)
    if (mine.length === 0 || theirs.length === 0) return undefined
    return [
      { id: 'mine', label: t('group.mine'), rows: mine },
      { id: 'spouse', label: t('group.spouse'), rows: theirs },
    ]
  }, [rows, t])
  return (
    <RecordList<Payslip>
      label={t('payroll.title')}
      testId="payslips"
      rowTestId="payslip-row"
      rows={rows}
      {...(groups ? { groups } : {})}
      rowKey={(p) => p.id}
      rowName={(p) => `${monthName(p.period, locale)} ${p.employer}`}
      titleLabel={t('payroll.month')}
      title={(p) => (
        <span className={s.title}>
          {monthName(p.period, locale)}
          <Chip tone={p.isMine ? 'private' : 'neutral'}>
            {p.isMine ? t('payroll.mine') : t('payroll.spouse')}
          </Chip>
          <PayslipChips t={t} p={p} />
        </span>
      )}
      sub={(p) => (
        <span>
          {p.employer}
          {p.parser === PayslipParser.LLM && ` · ${t('payroll.byModel')}`}
          {p.parser === PayslipParser.MANUAL && ` · ${t('wage.manual')}`}
          {(copies.get(p.id)?.length ?? 0) > 0 &&
            ` · ${t('wage.copies', { n: copies.get(p.id)?.length ?? 0 })}`}
        </span>
      )}
      columns={[
        {
          id: 'gross',
          label: t('payroll.gross'),
          align: 'end',
          width: 'md',
          render: (p) => <Amount value={amt(p.gross)} currency={p.currency} tone="none" />,
        },
        {
          id: 'taxes',
          label: t('col.taxes'),
          align: 'end',
          width: 'md',
          priority: 'low',
          render: (p) =>
            p.lohnsteuer ? (
              <Amount
                value={sumAmounts(amt(p.lohnsteuer), amt(p.soli), amt(p.kirchensteuer))}
                currency={p.currency}
                tone="none"
              />
            ) : (
              '—'
            ),
        },
        {
          id: 'net',
          label: t('payroll.net'),
          align: 'end',
          width: 'md',
          render: (p) => <Amount value={amt(p.net)} currency={p.currency} tone="none" />,
        },
        {
          id: 'salary',
          label: t('salary.col'),
          width: 'sm',
          priority: 'low',
          render: (p) => {
            const m = bySlip.get(p.id)
            return m ? <SalaryChip t={t} m={m} /> : '—'
          },
        },
      ]}
      openId={openId}
      onOpen={onOpen}
      {...(rows.length === 0
        ? {
            status: (
              <div data-testid="payslips-empty">
                <EmptyState
                  title={t('payroll.title')}
                  message={t('payroll.empty', { year })}
                  inline
                />
              </div>
            ),
          }
        : {})}
      foot={
        rows.length > 0 ? (
          <span className={s.muted}>
            {t('list.foot', {
              n: rows.length,
              amount: fmt.money(sumAmounts(...rows.map((p) => amt(p.payout ?? p.net)))),
            })}
          </span>
        ) : undefined
      }
    />
  )
}
