import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import type { Letter } from '../../components/obligations/LetterSheet.tsx'
import {
  HeatingMode,
  type Lease,
  type Statement,
  StatementSource,
} from '../../gen/lifeholder/rent/v1/rent_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip, StatusChip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { DocLink } from '../../ui/viewer/docLink.tsx'
import { StatementForm } from './forms.tsx'
import {
  categoryName,
  isHeating,
  num,
  objectable,
  RentService,
  statementYear,
  todayISO,
  useInvalidateRent,
} from './queries.ts'
import type { T } from './RentPage.tsx'
import s from './rent.module.css'

// «Nebenkosten»: per year the statement's sums (advances, costs, the Nachzahlung or Guthaben),
// its lines grouped as Betriebskosten and Heizkosten against the year before, and every
// statement in a list; one opens in a drawer with the checks and the objection letter.
export function NkView({
  t,
  statements,
  leases,
  openId,
  onOpen,
  onLetter,
}: {
  t: T
  statements: readonly Statement[]
  leases: readonly Lease[]
  openId: string | null
  onOpen: (id: string | null) => void
  onLetter: (l: Letter) => void
}) {
  const { fmt } = useLocale()
  const [adding, setAdding] = useState(false)
  const sorted = [...statements].sort((a, b) =>
    (b.periodTo ?? b.receivedOn ?? '').localeCompare(a.periodTo ?? a.receivedOn ?? ''),
  )
  const years = [...new Set(sorted.map(statementYear).filter(Boolean))]
  const [year, setYear] = useState<string>('')
  const shownYear = years.includes(year) ? year : (years[0] ?? '')
  const current = sorted.find((x) => statementYear(x) === shownYear)
  const previous = current
    ? sorted.find(
        (x) =>
          statementYear(x) === String(Number(shownYear) - 1) &&
          (x.leaseId ?? '') === (current.leaseId ?? ''),
      )
    : undefined
  const ids = sorted.map((x) => x.id)
  return (
    <>
      <RecordTracker
        testId="rent-nk"
        kpis={current ? <NkKpis t={t} st={current} previous={previous} /> : undefined}
        proposals={
          current?.check && current.check.cats.length > 0 ? (
            <Lines t={t} st={current} previous={previous} year={shownYear} />
          ) : undefined
        }
        list={
          <RecordList<Statement>
            label={t('st.title')}
            testId="rent-statements"
            rowTestId="rent-statement"
            rows={sorted}
            groups={years.map((y) => ({
              id: y,
              label: y,
              rows: sorted.filter((x) => statementYear(x) === y),
            }))}
            rowKey={(x) => x.id}
            rowName={(x) => x.title || t('st.title')}
            titleLabel={t('st.title')}
            title={(x) => x.title || t('st.title')}
            sub={(x) =>
              x.periodFrom && x.periodTo
                ? t('st.period', { from: fmt.date(x.periodFrom), to: fmt.date(x.periodTo) })
                : x.receivedOn
                  ? t('st.received', { date: fmt.date(x.receivedOn) })
                  : ''
            }
            lead={() => <Icon name="receipt" size={16} />}
            columns={[
              {
                id: 'total',
                label: t('nk.kosten'),
                width: 'md',
                align: 'end',
                priority: 'low',
                render: (x) =>
                  x.check && x.check.cats.length > 0 ? (
                    <Amount value={x.check.total?.amount ?? '0'} currency="EUR" tone="none" />
                  ) : (
                    <span className={s.muted}>{t('st.noLines')}</span>
                  ),
              },
              {
                id: 'balance',
                label: t('nk.balance'),
                width: 'md',
                align: 'end',
                render: (x) => <Balance t={t} st={x} />,
              },
              {
                id: 'deadline',
                label: t('nk.deadline'),
                width: 'md',
                render: (x) =>
                  x.check?.objectionBy ? (
                    <StatusChip tone={objectable(x, todayISO()) ? 'warn' : 'neutral'}>
                      {t('nk.until', { date: fmt.date(x.check.objectionBy) })}
                    </StatusChip>
                  ) : (
                    '—'
                  ),
              },
            ]}
            openId={openId}
            onOpen={onOpen}
            tone={(x) => (objectable(x, todayISO()) ? 'attn' : undefined)}
            toolbar={
              <div className={s.actions}>
                {years.length > 1 && (
                  <SegmentedControl<string>
                    label={t('nk.year')}
                    size="sm"
                    value={shownYear}
                    onChange={setYear}
                    options={years.map((y) => ({ value: y, label: y }))}
                  />
                )}
                <Button
                  size="sm"
                  icon={<Icon name="plus" size={16} />}
                  onPress={() => setAdding(true)}
                  data-testid="rent-st-add"
                >
                  {t('st.add')}
                </Button>
              </div>
            }
            {...(sorted.length === 0 ? { status: <p className={s.empty}>{t('st.empty')}</p> } : {})}
            foot={t('st.lead')}
          />
        }
      />
      <StatementDrawer
        t={t}
        id={openId}
        statements={sorted}
        leases={leases}
        ids={ids}
        onMove={onOpen}
        onClose={() => onOpen(null)}
        onLetter={onLetter}
      />
      <StatementForm open={adding} leases={leases} onClose={() => setAdding(false)} />
    </>
  )
}

function Balance({ t, st }: { t: T; st: Statement }) {
  if (!st.balance) return <span className={s.muted}>—</span>
  const b = num(st.balance)
  return (
    <span title={b >= 0 ? t('nk.nachzahlung') : t('nk.guthaben')}>
      <Amount value={-b} currency="EUR" sign="always" />
    </span>
  )
}

function NkKpis({ t, st, previous }: { t: T; st: Statement; previous?: Statement | undefined }) {
  const { fmt } = useLocale()
  const c = st.check
  const total = num(c?.total)
  const before = num(previous?.check?.total)
  const b = st.balance ? num(st.balance) : null
  const items: Kpi[] = [
    {
      id: 'advances',
      label: t('st.advances'),
      value: st.advances ? <Amount value={st.advances.amount} currency="EUR" tone="none" /> : '—',
    },
    {
      id: 'costs',
      label: t('nk.kosten'),
      value: c && c.cats.length > 0 ? <Amount value={total} currency="EUR" tone="none" /> : '—',
      ...(before > 0 && total > 0
        ? {
            sub: t('nk.vsYear', {
              pct: `${total >= before ? '+' : ''}${fmt.number(((total - before) / before) * 100, 1)}`,
            }),
          }
        : {}),
    },
    {
      id: 'balance',
      label: b === null ? t('nk.balance') : b >= 0 ? t('nk.nachzahlung') : t('nk.guthaben'),
      value: b === null ? '—' : <Amount value={-b} currency="EUR" sign="always" />,
      ...(b !== null && b > 0 ? { tone: 'danger' as const } : {}),
    },
    {
      id: 'objection',
      label: t('nk.deadline'),
      value: c?.objectionBy ? fmt.date(c.objectionBy) : '—',
      ...(c?.objectionBy && objectable(st, todayISO()) ? { tone: 'warn' as const } : {}),
    },
  ]
  return <KpiStrip label={t('kpi.label')} items={items} />
}

// The statement's lines by group (Betriebskosten, Heizkosten) with the year before beside them.
function Lines({
  t,
  st,
  previous,
  year,
}: {
  t: T
  st: Statement
  previous?: Statement | undefined
  year: string
}) {
  const { fmt } = useLocale()
  const cats = st.check?.cats ?? []
  const before = new Map((previous?.check?.cats ?? []).map((c) => [c.cat, num(c.amount)]))
  const groups = [
    { id: 'operating', label: t('nk.operating'), rows: cats.filter((c) => !isHeating(c.cat)) },
    { id: 'heating', label: t('nk.heating'), rows: cats.filter((c) => isHeating(c.cat)) },
  ].filter((g) => g.rows.length > 0)
  return (
    <Card title={t('nk.lines', { year })} padding="none">
      <div className={s.tableWrap}>
        <table className={s.table} data-testid="rent-lines">
          <thead>
            <tr>
              <th>{t('st.colCat')}</th>
              {previous && <th data-num="">{String(Number(year) - 1)}</th>}
              <th data-num="">{year}</th>
              <th data-num="">{previous ? t('nk.growth') : t('st.colPerM2')}</th>
            </tr>
          </thead>
          {groups.map((g) => (
            <tbody key={g.id}>
              {/* The group's sums under their years' columns; the last column stays empty. */}
              <tr className={s.group} data-testid={`rent-group-${g.id}`}>
                <td>
                  {g.label} · {g.rows.length}
                </td>
                {previous && (
                  <td data-num="">
                    {fmt.money(g.rows.reduce((sum, c) => sum + (before.get(c.cat) ?? 0), 0))}
                  </td>
                )}
                <td data-num="">{fmt.money(g.rows.reduce((sum, c) => sum + num(c.amount), 0))}</td>
                <td />
              </tr>
              {g.rows.map((c) => {
                const prev = before.get(c.cat)
                const now = num(c.amount)
                return (
                  <tr key={c.cat} data-testid={`rent-cat-${categoryName(c.cat)}`}>
                    <td>
                      {t(`cat.${categoryName(c.cat)}`)}
                      {c.flag && (
                        <>
                          {' '}
                          <Chip tone={c.flag === 'above_avg' ? 'neutral' : 'warn'}>
                            {flagText(t, c.flag)}
                          </Chip>
                        </>
                      )}
                    </td>
                    {previous && <td data-num="">{prev !== undefined ? fmt.money(prev) : '—'}</td>}
                    <td data-num="">{fmt.money(now)}</td>
                    <td data-num="">
                      {previous
                        ? prev
                          ? `${now >= prev ? '+' : ''}${fmt.number(((now - prev) / prev) * 100, 0)} %`
                          : '—'
                        : c.perM2Month
                          ? fmt.amount(Number(c.perM2Month), 2)
                          : '—'}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          ))}
        </table>
      </div>
    </Card>
  )
}

type Tab = 'check' | 'lines'

// One statement (?st=<id>): the Nachzahlung or Guthaben, the checks (the cut of flat-rate
// Heizkosten, costs that are not Betriebskosten, the benchmark) and its lines; the letter of
// objection, edit and delete below.
function StatementDrawer({
  t,
  id,
  statements,
  leases,
  ids,
  onMove,
  onClose,
  onLetter,
}: {
  t: T
  id: string | null
  statements: readonly Statement[]
  leases: readonly Lease[]
  ids: readonly string[]
  onMove: (id: string) => void
  onClose: () => void
  onLetter: (l: Letter) => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateRent()
  const [tab, setTab] = useState<Tab>('check')
  const [editing, setEditing] = useState(false)
  const remove = useMutation(RentService.method.deleteStatement, {
    onSuccess: () => onClose(),
    onSettled: () => invalidate(),
  })
  const letter = useMutation(RentService.method.buildStatementLetter, {
    onSuccess: (r) => r.letter && onLetter(r.letter),
  })
  const st = id ? statements.find((x) => x.id === id) : undefined
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('st.title'),
    icon: 'receipt' as const,
    testId: 'rent-st-drawer',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!st) return <RecordDrawer {...common} status={<p className={s.muted}>{t('loading')}</p>} />
  const c = st.check
  const b = st.balance ? num(st.balance) : null
  const canObject =
    !!c &&
    (num(c.heatCut) > 0 ||
      c.flags.some((f) => f === 'high' || f === 'not_allowed' || f === 'cable_after'))
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'check',
      label: t('nk.tab.check'),
      attn: canObject,
      render: () => (
        <div className={s.col}>
          <dl className={s.kv}>
            {st.periodFrom && st.periodTo && (
              <div>
                <dt>{t('nk.period')}</dt>
                <dd>
                  {t('st.period', { from: fmt.date(st.periodFrom), to: fmt.date(st.periodTo) })}
                </dd>
              </div>
            )}
            {st.receivedOn && (
              <div>
                <dt>{t('reqform.received')}</dt>
                <dd>{fmt.date(st.receivedOn)}</dd>
              </div>
            )}
            {c?.objectionBy && (
              <div>
                <dt>{t('nk.deadline')}</dt>
                <dd data-testid="rent-objection-by">
                  {t('st.objectionBy', { date: fmt.date(c.objectionBy) })}
                </dd>
              </div>
            )}
            <div>
              <dt>{t('st.heating')}</dt>
              <dd>
                {t(
                  `heat.${st.heatingMode === HeatingMode.CONSUMPTION ? 'consumption' : st.heatingMode === HeatingMode.FLAT ? 'flat' : 'unknown'}`,
                )}
              </dd>
            </div>
            {c?.coldPerM2 && (
              <div>
                <dt>{t('nk.perM2')}</dt>
                <dd>
                  {t('st.cold', { value: fmt.amount(Number(c.coldPerM2), 2) })}
                  {c.warmPerM2 &&
                    ` · ${t('st.warm', { value: fmt.amount(Number(c.warmPerM2), 2) })}`}
                </dd>
              </div>
            )}
          </dl>
          {c && num(c.heatCut) > 0 && (
            <div className={s.box} data-tone="danger" data-testid="rent-heat-cut">
              <span>
                {t('st.heatCut', {
                  pct: fmt.number(Number(c.heatCutPct)),
                  amount: fmt.money(c.heatCut?.amount ?? '0'),
                })}
              </span>
              {c.heatCutMaybe && <span className={s.muted}>{t('st.heatCutMaybe')}</span>}
            </div>
          )}
          {c && num(c.notAllowed) > 0 && (
            <p className={s.warn}>
              {t('st.notAllowed', { amount: fmt.money(c.notAllowed?.amount ?? '0') })}
            </p>
          )}
          {c?.benchmark && <p className={s.muted}>{c.benchmark}</p>}
          {st.documentId && <DocLink id={st.documentId}>{t('nk.document')}</DocLink>}
        </div>
      ),
    },
    {
      id: 'lines',
      label: t('nk.tab.lines'),
      count: c?.cats.length ?? 0,
      render: () =>
        c && c.cats.length > 0 ? (
          <div className={s.tableWrap}>
            <table className={s.table}>
              <thead>
                <tr>
                  <th>{t('st.colCat')}</th>
                  <th data-num="">{t('st.colAmount')}</th>
                  <th data-num="">{t('st.colPerM2')}</th>
                  <th>{t('st.colBench')}</th>
                </tr>
              </thead>
              <tbody>
                {c.cats.map((cc) => (
                  <tr key={cc.cat}>
                    <td>{t(`cat.${categoryName(cc.cat)}`)}</td>
                    <td data-num="">{fmt.money(cc.amount?.amount ?? '0')}</td>
                    <td data-num="">
                      {cc.perM2Month ? fmt.amount(Number(cc.perM2Month), 2) : '—'}
                    </td>
                    <td>
                      {cc.mean &&
                        (cc.upper
                          ? t('bench.range', {
                              mean: fmt.number(Number(cc.mean), 2),
                              upper: fmt.number(Number(cc.upper), 2),
                            })
                          : t('bench.mean', { mean: fmt.number(Number(cc.mean), 2) }))}
                      {cc.flag && (
                        <>
                          {' '}
                          <Chip tone={cc.flag === 'above_avg' ? 'neutral' : 'warn'}>
                            {flagText(t, cc.flag)}
                          </Chip>
                        </>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className={s.muted} data-testid="rent-st-nolines">
            {t('st.noLines')}
          </p>
        ),
    },
  ]
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={st.title || t('st.title')}
        amount={
          b === null ? undefined : <Amount value={-b} currency="EUR" sign="always" size="xl" />
        }
        meta={
          <>
            {b !== null && (
              <Chip tone={b > 0 ? 'danger' : 'ok'}>
                {b > 0
                  ? t('st.balance', { amount: fmt.money(b) })
                  : t('st.credit', { amount: fmt.money(-b) })}
              </Chip>
            )}
            {st.source === StatementSource.DOCUMENT && <Chip>{t('st.fromDoc')}</Chip>}
            <Chip tone={st.isShared ? 'neutral' : 'private'}>
              {!st.isMine ? t('chip.partner') : st.isShared ? t('chip.shared') : t('chip.private')}
            </Chip>
          </>
        }
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={
          <div className={s.actions}>
            {canObject && (
              <Button
                variant="pri"
                icon={<Icon name="mail" size={16} />}
                isDisabled={letter.isPending}
                onPress={() => letter.mutate({ id: st.id })}
                data-testid="rent-st-letter"
              >
                {t('st.letter')}
              </Button>
            )}
            <Button onPress={() => setEditing(true)} data-testid="rent-st-edit">
              {t('form.edit')}
            </Button>
            {st.isMine && (
              <Button
                variant="danger-soft"
                isDisabled={remove.isPending}
                onPress={() =>
                  confirm({
                    title: t('confirm.statement'),
                    icon: <Icon name="trash" />,
                    onConfirm: () => remove.mutateAsync({ id: st.id }),
                  })
                }
              >
                {t('form.delete')}
              </Button>
            )}
            {(remove.error ?? letter.error) && (
              <span className="notice error" role="alert">
                {t('failed', { reason: errorText(remove.error ?? letter.error) })}
              </span>
            )}
          </div>
        }
      />
      {dialog}
      <StatementForm
        open={editing}
        statement={st}
        leases={leases}
        onClose={() => setEditing(false)}
      />
    </>
  )
}

function flagText(t: T, f: string): string {
  switch (f) {
    case 'high':
      return t('flag.high')
    case 'above_avg':
      return t('flag.above_avg')
    case 'not_allowed':
      return t('flag.not_allowed')
    case 'cable_after':
      return t('flag.cable_after')
    default:
      return f
  }
}
