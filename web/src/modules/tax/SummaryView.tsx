import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { Link } from 'react-router'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import {
  Assessment,
  ItemStatus,
  Severity,
  SourceStatusState,
  type TaxFinding,
  TaxFindingStatus,
  type TaxItem,
  type TaxOverview,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { FLAG, hasFlag, useCatalogue } from './catalogue.tsx'
import { messages } from './i18n.ts'
import { TAX_PLAN_KINDS } from './kinds.ts'
import { EvidenceChips, whoLabel } from './parts.tsx'
import { taxPath } from './paths.ts'
import { amt, mainVariant, num, TaxService, useInvalidateTax } from './rpc.ts'
import type { T } from './shared.tsx'
import css from './tax.module.css'

// «Налоги → Сводка» (papers/tax.html): the year's figures, the agent's proposals and the items
// waiting for a yes or no on the left; the estimate («Расчёт»), what is missing (the rules'
// findings), the Werbungskosten against the Pauschbetrag, the Anlagen and the data sources on the
// right.
export default function SummaryView({ t, ov }: { t: T; ov: TaxOverview }) {
  const year = ov.year?.year ?? 0
  return (
    <>
      <Kpis t={t} ov={ov} />
      <div className={css.cols}>
        <div className={css.stack}>
          <HubProposals kinds={TAX_PLAN_KINDS} testId="tax-proposals" />
          <Review t={t} ov={ov} />
        </div>
        <div className={css.stack}>
          <Estimate t={t} ov={ov} />
          <Missing t={t} year={year} />
          <Werbungskosten t={t} ov={ov} />
          <Forms t={t} ov={ov} />
          <Sources t={t} ov={ov} />
        </div>
      </div>
    </>
  )
}

function Kpis({ t, ov }: { t: T; ov: TaxOverview }) {
  const { fmt } = useLocale()
  const main = mainVariant(ov)
  const refund = amt(main?.refund)
  const back = refund.startsWith('-')
  const joint = ov.joint !== undefined
  const me = ov.persons.find((p) => p.isMe)
  const mine = ov.incomes.find((i) => i.userId === me?.userId)
  const sep = amt(ov.separate?.refund)
  const signed = (v: string) => `${v.startsWith('-') ? '−' : '+'}${fmt.money(v.replace(/^-/, ''))}`
  const items: Kpi[] = [
    {
      id: 'estimate',
      testId: 'tax-kpi-estimate',
      label: joint ? t('kpi.joint') : t('kpi.single'),
      value: <Amount value={refund} sign="always" size="lg" />,
      tone: back ? 'danger' : 'positive',
      sub: [
        back ? t('kpi.backpay') : t('kpi.refund'),
        joint && ov.chosen === Assessment.JOINT ? t('kpi.separate', { amount: signed(sep) }) : '',
        joint && ov.chosen === Assessment.SEPARATE ? t('kpi.chosenSeparate') : '',
        ov.shared ? '' : t('kpi.private'),
      ]
        .filter(Boolean)
        .join(' · '),
    },
    {
      id: 'wk',
      testId: 'tax-kpi-wk',
      label: 'Werbungskosten',
      value: mine ? <Amount value={amt(mine.wkActual)} size="lg" /> : '—',
      sub: !mine
        ? t('kpi.wkNone')
        : num(mine.lumpSumLeft) > 0
          ? t('kpi.wkLeft', { left: fmt.money(amt(mine.lumpSumLeft)) })
          : t('kpi.wkAbove', { lump: fmt.money(amt(mine.lumpSumAmount)) }),
    },
    {
      id: '35a',
      testId: 'tax-kpi-35a',
      label: t('kpi.35a'),
      value: <Amount value={amt(main?.credit35a)} size="lg" />,
      sub: t('kpi.itemsSub', {
        suggested: ov.items?.suggested ?? 0,
        missing: ov.items?.withoutEvidence ?? 0,
      }),
    },
    {
      id: 'findings',
      testId: 'tax-kpi-findings',
      label: t('kpi.findings'),
      value: String(ov.findings?.open ?? 0),
      ...((ov.findings?.urgent ?? 0) > 0 ? { tone: 'warn' as const } : {}),
      sub: t('kpi.findingsSub', {
        effect: fmt.money(amt(ov.findings?.effectTotal)),
        urgent: ov.findings?.urgent ?? 0,
      }),
    },
  ]
  return <KpiStrip items={items} label={t('kpi.label')} />
}

// Items the rules suggested, waiting for a yes or a no.
function Review({ t, ov }: { t: T; ov: TaxOverview }) {
  const errorText = useDescribeError(messages)
  const year = ov.year?.year ?? 0
  const invalidate = useInvalidateTax()
  const items = useQuery(TaxService.method.listTaxItems, { year })
  const decide = useMutation(TaxService.method.updateTaxItem, { onSettled: () => invalidate() })
  const pending = (items.data?.items ?? []).filter((i) => i.status === ItemStatus.SUGGESTED)
  return (
    <section data-testid="tax-review">
      <Card title={t('review.title')} count={pending.length}>
        {decide.isError && (
          <p className={css.error} role="alert">
            {t('findings.failed', { reason: errorText(decide.error) })}
          </p>
        )}
        {items.isPending ? (
          <Skeleton rows={3} label={t('load.loading')} />
        ) : items.isError ? (
          <p className={css.error} role="alert">
            {t('load.error', { reason: errorText(items.error) })}
          </p>
        ) : pending.length === 0 ? (
          <p className={css.muted}>{t('review.empty')}</p>
        ) : (
          <ul className={css.rows}>
            {pending.map((it) => (
              <ReviewRow
                key={it.id}
                t={t}
                it={it}
                ov={ov}
                busy={decide.isPending}
                onDecide={(status) => decide.mutate({ id: it.id, status })}
              />
            ))}
          </ul>
        )}
      </Card>
    </section>
  )
}

function ReviewRow({
  t,
  it,
  ov,
  busy,
  onDecide,
}: {
  t: T
  it: TaxItem
  ov: TaxOverview
  busy: boolean
  onDecide: (status: ItemStatus) => void
}) {
  const cat = useCatalogue()
  const year = ov.year?.year ?? 0
  return (
    <li className={css.row} data-testid="tax-review-row">
      <div className={css.rowMain}>
        <Link
          className={css.rowTitle}
          to={taxPath(year, 'declaration', 'items', { open: `tax_item:${it.id}` })}
        >
          {cat.category(it.category)}: {it.description}
        </Link>
        <div className={css.rowSub}>
          {whoLabel(t, it.personUserId, ov.persons)} ·{' '}
          <EvidenceChips t={t} evidence={it.evidence} year={year} />
        </div>
      </div>
      <span className={css.rowAmt}>
        <Amount value={amt(it.amount)} />
      </span>
      <span className={css.rowActions}>
        <Button
          size="sm"
          variant="pri"
          isDisabled={busy}
          data-testid="tax-item-confirm"
          onPress={() => onDecide(ItemStatus.CONFIRMED)}
        >
          {t('review.confirm')}
        </Button>
        <Button
          size="sm"
          isDisabled={busy}
          data-testid="tax-item-reject"
          onPress={() => onDecide(ItemStatus.REJECTED)}
        >
          {t('review.reject')}
        </Button>
      </span>
    </li>
  )
}

// «Расчёт <год>»: the estimate line by line (papers/tax.html .calc), when the rules last ran and
// «Пересчитать» (runs them now).
function Estimate({ t, ov }: { t: T; ov: TaxOverview }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const year = ov.year?.year ?? 0
  const invalidate = useInvalidateTax()
  const evaluate = useMutation(TaxService.method.evaluateTaxYear, { onSettled: () => invalidate() })
  const v = mainVariant(ov)
  const cat = useCatalogue()
  const sum = (pick: (i: TaxOverview['incomes'][number]) => number) =>
    ov.incomes.reduce((a, i) => a + pick(i), 0).toFixed(2)
  const gross = sum((i) => num(i.gross))
  const wk = sum((i) => num(i.werbungskosten))
  const vorsorge = sum((i) => num(i.vorsorge))
  const refund = amt(v?.refund)
  const rows: [string, string, string?][] = [
    ['Bruttoarbeitslohn', gross],
    ['Werbungskosten', `-${wk}`],
    ['Vorsorgeaufwendungen', `-${vorsorge}`],
  ]
  // The variant's lines as the catalogue declares them: a credit is subtracted, a line that
  // hides at zero shows only above it.
  for (const { line, entry } of cat.summary(v?.lines ?? [])) {
    if (hasFlag(entry, FLAG.personOnly)) continue
    if (hasFlag(entry, FLAG.hideZero) && !(num(line.amount) > 0)) continue
    rows.push([
      entry.label,
      hasFlag(entry, FLAG.credit) ? `-${amt(line.amount)}` : amt(line.amount),
    ])
  }
  rows.push([t('calc.withheld'), `-${amt(v?.withheld)}`])
  const stamp = ov.year?.evaluatedAt
  return (
    <section data-testid="tax-estimate">
      <Card
        title={t('calc.title', { year })}
        actions={
          <>
            {stamp && <span className={css.stamp}>{fmt.time(timestampDate(stamp))}</span>}
            <Button
              size="sm"
              variant="ghost"
              isDisabled={evaluate.isPending}
              data-testid="tax-evaluate"
              onPress={() => evaluate.mutate({ year })}
            >
              <Icon name="refresh" size={14} />
              {evaluate.isPending ? t('findings.evaluating') : t('calc.evaluate')}
            </Button>
          </>
        }
        footer={
          <>
            <span className={css.muted}>{t('calc.note')}</span>
            <Link className={css.footLink} to={taxPath(year, 'year', 'simulator')}>
              {t('view.simulator')}
            </Link>
          </>
        }
      >
        {evaluate.data?.evaluation && (
          <p className={css.muted} data-testid="tax-evaluated">
            {t('findings.evaluated', {
              created: evaluate.data.evaluation.created,
              updated: evaluate.data.evaluation.updated,
              resolved: evaluate.data.evaluation.resolved,
            })}
          </p>
        )}
        {evaluate.isError && (
          <p className={css.error} role="alert">
            {t('findings.failed', { reason: errorText(evaluate.error) })}
          </p>
        )}
        <dl className={css.calc}>
          {rows.map(([label, value]) => (
            <div key={label} className={css.calcRow}>
              <dt>{label}</dt>
              <dd>
                <Amount value={value} />
              </dd>
            </div>
          ))}
          <div className={`${css.calcRow} ${css.calcTotal}`} data-testid="tax-calc-total">
            <dt>{refund.startsWith('-') ? 'Nachzahlung' : 'Erstattung'}</dt>
            <dd>
              <Amount value={refund} sign="always" />
            </dd>
          </div>
        </dl>
      </Card>
    </section>
  )
}

const SEVERITY_ICON: Record<number, 'alert' | 'info' | 'clock'> = {
  [Severity.ACTION]: 'alert',
  [Severity.WARN]: 'alert',
  [Severity.HINT]: 'info',
  [Severity.INFO]: 'info',
}

// «Чего не хватает»: the open findings of the rules, most urgent first; each opens on
// «Декларация → проверки», where it is acted on.
function Missing({ t, year }: { t: T; year: number }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const q = useQuery(TaxService.method.listTaxFindings, { year })
  const open = (q.data?.findings ?? []).filter((f) => f.status === TaxFindingStatus.OPEN)
  const shown = open.slice(0, 5)
  return (
    <section data-testid="tax-findings">
      <Card
        title={t('missing.title')}
        count={open.length}
        padding="none"
        footer={
          <Link className={css.footLink} to={taxPath(year, 'declaration', 'checks')}>
            {t('missing.all', { year })}
          </Link>
        }
      >
        {q.isPending ? (
          <Skeleton rows={3} label={t('load.loading')} />
        ) : q.isError ? (
          <p className={css.error} role="alert">
            {t('load.error', { reason: errorText(q.error) })}
          </p>
        ) : open.length === 0 ? (
          <p className={`${css.muted} ${css.pad}`} data-testid="tax-findings-empty">
            {t('findings.empty')}
          </p>
        ) : (
          <ul className={css.miss}>
            {shown.map((f) => (
              <MissingRow key={f.id} t={t} f={f} year={year} date={fmt.date} money={fmt.money} />
            ))}
          </ul>
        )}
      </Card>
    </section>
  )
}

function MissingRow({
  t,
  f,
  year,
  date,
  money,
}: {
  t: T
  f: TaxFinding
  year: number
  date: (d: string) => string
  money: (a: string) => string
}) {
  const cat = useCatalogue()
  const urgent = f.severity === Severity.ACTION || f.deadline !== undefined
  return (
    <li className={css.missRow} data-testid="tax-finding" data-rule={f.ruleId}>
      <span className={css.missIcon} data-tone={urgent ? 'warn' : undefined} aria-hidden="true">
        <Icon name={SEVERITY_ICON[f.severity] ?? 'info'} size={16} />
      </span>
      <div className={css.grow}>
        <Link
          className={css.rowTitle}
          to={taxPath(year, 'declaration', 'checks', { open: `tax_finding:${f.id}` })}
        >
          {f.title}
        </Link>
        <div className={css.rowSub}>
          {f.deadline ? t('findings.until', { date: date(f.deadline) }) : cat.form(f.form)}
          {num(f.effect) > 0 && ` · ≈ ${money(amt(f.effect))}`}
        </div>
      </div>
    </li>
  )
}

// Roadmap #5 / T04: each person's Werbungskosten against the Arbeitnehmer-Pauschbetrag.
function Werbungskosten({ t, ov }: { t: T; ov: TaxOverview }) {
  const { fmt } = useLocale()
  const rows = ov.incomes.filter((i) => num(i.gross) > 0)
  if (rows.length === 0) return null
  return (
    <section data-testid="tax-wk">
      <Card title={t('wk.title')} footer={<span className={css.muted}>{t('wk.note')}</span>}>
        <div className={css.stackTight}>
          {rows.map((i) => {
            const lump = num(i.lumpSumAmount)
            const actual = num(i.wkActual)
            const pct = lump > 0 ? Math.min(100, Math.round((actual / lump) * 100)) : 100
            const left = num(i.lumpSumLeft) > 0
            const who = whoLabel(t, i.userId, ov.persons)
            const other = ov.persons.find((p) => p.userId === i.userId)?.isMe !== true
            return (
              <div key={i.userId} data-testid="tax-wk-row">
                <div className={css.progRow}>
                  <span className={css.grow}>{who}</span>
                  <Progress pct={pct} label={t('wk.progress', { who })} />
                  <Chip tone={left ? 'neutral' : 'ok'}>{pct} %</Chip>
                </div>
                <p className={css.line} data-testid="tax-wk-left">
                  {left
                    ? t('wk.left', {
                        left: fmt.money(amt(i.lumpSumLeft)),
                        actual: fmt.money(amt(i.wkActual)),
                        lump: fmt.money(amt(i.lumpSumAmount)),
                      })
                    : t('wk.above', {
                        above: fmt.money((actual - lump).toFixed(2)),
                        actual: fmt.money(amt(i.wkActual)),
                      })}
                </p>
                <p className={css.muted}>
                  {t('wk.parts', {
                    entfernung: fmt.money(amt(i.entfernung)),
                    homeoffice: fmt.money(amt(i.homeoffice)),
                    days: i.homeofficeDays,
                  })}
                  {num(i.employerCommute) > 0 &&
                    ` · ${t('wk.employer', { amount: fmt.money(amt(i.employerCommute)) })}`}
                  {num(i.unionOnTop) > 0 &&
                    ` · ${t('wk.union', { amount: fmt.money(amt(i.unionOnTop)) })}`}
                </p>
                {other && (
                  <p className={css.muted} data-testid="tax-wk-other">
                    {t('wk.otherPrivate', { who })}
                  </p>
                )}
              </div>
            )
          })}
        </div>
      </Card>
    </section>
  )
}

function Progress({ pct, label }: { pct: number; label: string }) {
  return (
    <div
      className={css.prog}
      role="progressbar"
      aria-valuenow={pct}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-label={label}
    >
      <div style={{ width: `${pct}%` }} />
    </div>
  )
}

function Forms({ t, ov }: { t: T; ov: TaxOverview }) {
  const cat = useCatalogue()
  const year = ov.year?.year ?? 0
  return (
    <section data-testid="tax-forms">
      <Card
        title={t('forms.title')}
        footer={
          <Link className={css.footLink} to={taxPath(year, 'declaration', 'sheet')}>
            {t('fragment.open')}
          </Link>
        }
      >
        {ov.forms.length === 0 && <p className={css.muted}>{t('forms.empty')}</p>}
        <div className={css.stackTight}>
          {ov.forms.map((f) => {
            const pct = f.total === 0 ? 100 : Math.round((f.filled / f.total) * 100)
            const who = f.personUserId ? ` · ${whoLabel(t, f.personUserId, ov.persons)}` : ''
            return (
              <div
                className={css.progRow}
                key={`${f.form}:${f.personUserId ?? ''}`}
                data-testid="tax-form"
              >
                <span className={css.grow}>
                  {cat.form(f.form)}
                  {who}
                </span>
                <Progress pct={pct} label={cat.form(f.form)} />
                {f.pending > 0 ? (
                  <Chip tone="warn">{f.pending}</Chip>
                ) : pct === 100 ? (
                  <Chip tone="ok">{t('forms.done')}</Chip>
                ) : (
                  <Chip>{pct} %</Chip>
                )}
              </div>
            )
          })}
        </div>
      </Card>
    </section>
  )
}

// The sources the dictionary names; another system's source shows by its key.
const SOURCES = new Set([
  'wages',
  'workdays',
  'capital',
  'purchases',
  'insurances',
  'documents',
  'subscriptions',
])

const STATE_KEY: Record<number, 'ok' | 'empty' | 'not_connected' | 'failed'> = {
  [SourceStatusState.OK]: 'ok',
  [SourceStatusState.EMPTY]: 'empty',
  [SourceStatusState.NOT_CONNECTED]: 'not_connected',
  [SourceStatusState.FAILED]: 'failed',
}

function Sources({ t, ov }: { t: T; ov: TaxOverview }) {
  if (ov.sources.length === 0) return null
  return (
    <section data-testid="tax-sources">
      <Card title={t('sources.title')}>
        <dl className={css.kv}>
          {ov.sources.map((src) => {
            const name = src.sourceKey
            const state = STATE_KEY[src.state] ?? 'empty'
            return (
              <div key={name} data-testid={`tax-source-${name}`}>
                <dt>{SOURCES.has(name) ? t(`source.${name as 'wages'}`) : name}</dt>
                <dd>
                  <span className={css.dot} data-state={state} aria-hidden="true" />
                  {t(`state.${state}`, { count: src.count })}
                </dd>
              </div>
            )
          })}
        </dl>
      </Card>
    </section>
  )
}
