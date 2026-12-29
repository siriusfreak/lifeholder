import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import {
  type Letter,
  LetterStatus,
  StatusGroup,
  type Summary,
} from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ExternalLink } from '../../ui/kit/ExternalLink.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import s from './dunning.module.css'
import { messages } from './i18n.ts'
import { LetterDrawer } from './LetterDrawer.tsx'
import { LetterForm } from './LetterForm.tsx'
import { LetterStatusChip, letterName, stageLabel, type T } from './parts.tsx'
import { byCase, DunningService, deadlineName, isCourt, sourceName } from './queries.ts'

const VZBV = 'https://www.vzbv.de/meldungen/beschwerden-ueber-inkasso-nehmen-deutlich-zu'
const INKASSO_CHECK = 'https://www.verbraucherzentrale.de/inkasso-check-start'

const GROUPS = ['active', 'closed', 'stale', 'all'] as const
type Group = (typeof GROUPS)[number]
const GROUP_REQ: Record<Group, StatusGroup> = {
  active: StatusGroup.ACTIVE,
  closed: StatusGroup.CLOSED,
  stale: StatusGroup.STALE,
  all: StatusGroup.ALL,
}

const KIND = 'dunning_letter'
const schema = {
  status: param.oneOf(GROUPS, 'active'),
  open: param.open(),
  add: param.flag(),
}

// «Mahnungen» (§9.42) on lifeholder.dunning.v1, as a record tracker: the deadlines to answer
// (a court letter's two weeks first) on top, what is claimed and what the checks found as figures,
// one row per claim (its newest letter; the timeline is in the drawer) and the drawer at
// ?open=dunning_letter:<id> with the checks, the payment, the claim's course and its cases; the
// reply letter and a letter entered by hand are FormDrawers. Only the caller's: no scope switch.
export function DunningPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const q = useQuery(DunningService.method.listDunning, { status: GROUP_REQ[p.status] })
  const check = useMutation(DunningService.method.checkDunning)
  const items = q.data?.items ?? []
  // One row per claim: its newest letter.
  const rows = useMemo(
    () =>
      byCase(items)
        .map((g) => g[0] as Letter)
        .filter(Boolean),
    [items],
  )
  const ids = useMemo(() => rows.map((l) => l.id), [rows])
  const openId = p.open?.kind === KIND ? p.open.id : null
  const open = (id: string | null) => set({ open: id ? { kind: KIND, id } : null })

  const actions: ActionItem[] = []
  // A court letter's two weeks first, then by the deadline.
  const due = rows
    .filter((l) => l.status === LetterStatus.OPEN && l.deadline)
    .sort(
      (a, b) =>
        Number(isCourt(b.stage)) - Number(isCourt(a.stage)) ||
        (a.deadline ?? '').localeCompare(b.deadline ?? ''),
    )
  for (const l of due) {
    if (l.status !== LetterStatus.OPEN || !l.deadline || l.deadlineKind === undefined) continue
    const court = isCourt(l.stage)
    actions.push({
      id: `deadline-${l.id}`,
      urgent: court,
      chip: {
        label: t(`deadline.${deadlineName(l.deadlineKind)}`, { date: fmt.date(l.deadline) }),
        tone: court ? 'danger' : 'warn',
      },
      text: `${letterName(t, l)} · ${stageLabel(t, l)}`,
      ...(l.total
        ? { amount: <Amount value={l.total.amount} currency={l.total.currency} tone="none" /> }
        : {}),
      action: { label: t('act.open'), onPress: () => open(l.id) },
    })
  }

  const status = q.isPending ? (
    <Skeleton rows={4} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={s.empty}>{p.status === 'stale' ? t('archive.empty') : t('list.empty')}</p>
  ) : undefined

  return (
    <div className={s.page} data-testid="dunning-page">
      <ObligationsHeader>
        <Button data-testid="dun-add" onPress={() => set({ add: true })}>
          <Icon name="plus" size={16} />
          {t('add')}
        </Button>
      </ObligationsHeader>
      <p className={s.lead}>{t('page.privacy')}</p>
      <RecordTracker
        testId="dun-tracker"
        actions={
          <ActionStrip
            items={actions}
            onCheck={() => check.mutate({})}
            checking={check.isPending}
            checkLabel={check.isSuccess ? t('check.queued') : t('check.now')}
            testId="dun-actions"
          />
        }
        kpis={q.data?.summary && <Kpis t={t} summary={q.data.summary} />}
        list={
          <RecordList<Letter>
            label={t('list.label')}
            testId="dun-list"
            rowTestId="dun-row"
            rows={rows}
            rowKey={(l) => l.id}
            rowName={(l) => letterName(t, l)}
            titleLabel={t('col.from')}
            title={(l) => letterName(t, l)}
            sub={(l) => subLine(t, l)}
            lead={(l) => <Icon name={isCourt(l.stage) ? 'alert' : 'file'} size={16} />}
            groupBy={{ date: (l) => l.letterDate, unit: 'month' }}
            columns={[
              {
                id: 'deadline',
                label: t('col.deadline'),
                width: 'lg',
                render: (l) =>
                  l.status === LetterStatus.OPEN && l.deadline && l.deadlineKind !== undefined ? (
                    <span className={isCourt(l.stage) ? s.court : undefined}>
                      {t(`deadline.${deadlineName(l.deadlineKind)}`, {
                        date: fmt.date(l.deadline),
                      })}
                    </span>
                  ) : (
                    <span className={s.muted}>—</span>
                  ),
              },
              {
                id: 'status',
                label: t('col.status'),
                width: 'md',
                priority: 'low',
                render: (l) => <LetterStatusChip t={t} l={l} />,
              },
              {
                id: 'total',
                label: t('row.total'),
                width: 'md',
                align: 'end',
                render: (l) =>
                  l.total ? (
                    <span data-testid="dun-total">
                      <Amount value={l.total.amount} currency={l.total.currency} tone="none" />
                    </span>
                  ) : (
                    <span className={s.muted}>—</span>
                  ),
              },
            ]}
            openId={openId}
            onOpen={open}
            tone={(l) =>
              l.status === LetterStatus.OPEN ? (isCourt(l.stage) ? 'attn' : undefined) : 'dim'
            }
            toolbar={
              <SegmentedControl<Group>
                label={t('filter.label')}
                size="sm"
                value={p.status}
                onChange={(v) => set({ status: v })}
                options={GROUPS.map((g) => ({
                  value: g,
                  label: t(`filter.${g}`),
                  ...(g === 'stale' && q.data?.summary?.stale
                    ? { count: q.data.summary.stale }
                    : {}),
                }))}
              />
            }
            density={{ value: density, onChange: setDensity }}
            {...(status ? { status } : {})}
            foot={t('foot', { n: rows.length })}
          />
        }
      />
      <p className={s.sources}>
        {t('page.vzbv')} <ExternalLink href={VZBV}>{t('page.vzbvLink')}</ExternalLink> ·{' '}
        <ExternalLink href={INKASSO_CHECK}>{t('page.check')}</ExternalLink>
      </p>
      <LetterDrawer id={openId} items={items} ids={ids} onMove={open} onClose={() => open(null)} />
      <LetterForm open={p.add} initial={null} onClose={() => set({ add: false })} />
    </div>
  )
}

function subLine(t: T, l: Letter): string {
  return [
    stageLabel(t, l),
    l.collector && l.creditor ? t('row.creditor', { name: l.creditor }) : '',
    l.reference ? t('row.ref', { ref: l.reference }) : '',
    l.caseSize > 1 ? t('row.case', { n: l.caseSize }) : '',
    t(`source.${sourceName(l.source)}`),
  ]
    .filter(Boolean)
    .join(' · ')
}

function Kpis({ t, summary }: { t: T; summary: Summary }) {
  const { fmt } = useLocale()
  const total = summary.openTotal
  const items: Kpi[] = [
    {
      id: 'open',
      label: t('kpi.open'),
      value: <span data-testid="dun-open">{summary.open}</span>,
      ...(summary.nextDeadline
        ? { sub: t('kpi.next', { date: fmt.date(summary.nextDeadline) }) }
        : {}),
    },
    {
      id: 'total',
      label: t('kpi.total'),
      value: (
        <Amount value={total?.amount ?? '0'} currency={total?.currency || 'EUR'} tone="none" />
      ),
    },
    {
      id: 'court',
      label: t('kpi.court'),
      value: <span data-testid="dun-court">{summary.court}</span>,
      ...(summary.court > 0 ? { tone: 'danger' as const } : {}),
    },
    {
      id: 'paidBefore',
      label: t('kpi.paidBefore'),
      value: <span data-testid="dun-paid-before">{summary.paidBefore}</span>,
    },
    { id: 'timeBarred', label: t('kpi.timeBarred'), value: String(summary.timeBarred) },
  ]
  return (
    <div data-testid="dun-kpis">
      <KpiStrip label={t('kpi.label')} items={items} columns={5} />
    </div>
  )
}
