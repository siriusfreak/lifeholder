import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useDensity } from '../../app/density.tsx'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import {
  type Receivable,
  ReceivableKind,
  ReceivableStatus,
  StatusAction,
  StatusGroup,
  type Summary,
} from '../../gen/lifeholder/receivables/v1/receivables_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  type RecordGroup,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { messages } from './i18n.ts'
import {
  isExpected,
  kindName,
  ReceivableService,
  receivableName,
  statusName,
  useInvalidateReceivables,
} from './queries.ts'
import { ReceivableDrawer } from './ReceivableDrawer.tsx'
import { ReceivableForm } from './ReceivableForm.tsx'
import s from './receivables.module.css'

export type T = TFunction<MessageKey<typeof messages>>

const GROUPS = ['active', 'closed', 'all'] as const
type Group = (typeof GROUPS)[number]
const GROUP_REQ: Record<Group, StatusGroup> = {
  active: StatusGroup.ACTIVE,
  closed: StatusGroup.CLOSED,
  all: StatusGroup.ALL,
}

// The receivable open in the drawer (?item=<id>; a receivable is not a record kind of
// app/links.ts), the tab and the add form.
const schema = {
  status: param.oneOf(GROUPS, 'active'),
  item: param.string({ max: 64 }),
  add: param.flag(),
}

// «Долги нам» (§9.28) on lifeholder.receivables.v1, as a record tracker: proposals to confirm and
// debts past their day on top, what is still expected and how much, the list by the month it is
// expected in, and a drawer per debt with the booking that settles it; adding and editing in a
// FormDrawer.
export function ReceivablesPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const errorText = useDescribeError()
  const invalidate = useInvalidateReceivables()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const q = useQuery(ReceivableService.method.listReceivables, {
    scope: listScope[scope],
    status: GROUP_REQ[p.status],
  })
  const check = useMutation(ReceivableService.method.checkReceivables)
  const status = useMutation(ReceivableService.method.setReceivableStatus, {
    onSettled: () => void invalidate(),
  })
  const items = q.data?.items ?? []
  const groups = useMemo((): RecordGroup<Receivable>[] => {
    const proposals = items.filter((r) => r.status === ReceivableStatus.PROPOSED)
    const rest = items
      .filter((r) => r.status !== ReceivableStatus.PROPOSED)
      .sort((a, b) =>
        (a.expectedBy ?? a.claimDeadline ?? '9999').localeCompare(
          b.expectedBy ?? b.claimDeadline ?? '9999',
        ),
      )
    return [
      ...(proposals.length > 0
        ? [{ id: 'proposals', label: t('proposals.title'), rows: proposals }]
        : []),
      { id: 'list', ...(proposals.length > 0 ? { label: t('list.title') } : {}), rows: rest },
    ]
  }, [items, t])
  const ids = useMemo(() => groups.flatMap((g) => g.rows.map((r) => r.id)), [groups])
  const open = (id: string | null) => set({ item: id ?? '' })
  const act = (r: Receivable, action: StatusAction) => status.mutate({ id: r.id, action })
  const name = (r: Receivable) => receivableName(r, t(`kind.${kindName(r.kind)}`))

  const actions: ActionItem[] = []
  for (const r of items) {
    if (!r.isMine) continue
    if (r.status === ReceivableStatus.PROPOSED) {
      actions.push({
        id: `proposal-${r.id}`,
        chip: { label: t('act.proposal'), tone: 'agent' },
        text: `${t(`kind.${kindName(r.kind)}`)}: ${name(r)}`,
        ...(r.amount
          ? { amount: <Amount value={r.amount.amount} currency={r.amount.currency} tone="none" /> }
          : {}),
        action: { label: t('action.confirm'), onPress: () => act(r, StatusAction.CONFIRM) },
        dismiss: { label: t('action.dismiss'), onPress: () => act(r, StatusAction.DISMISS) },
      })
    } else if (r.overdue && isExpected(r)) {
      actions.push({
        id: `overdue-${r.id}`,
        urgent: true,
        chip: { label: t('chip.overdue'), tone: 'danger' },
        text: r.expectedBy
          ? `${name(r)} — ${t('row.expected', { date: fmt.date(r.expectedBy) })}`
          : name(r),
        ...(r.outstanding
          ? {
              amount: (
                <Amount
                  value={r.outstanding.amount}
                  currency={r.outstanding.currency}
                  tone="none"
                />
              ),
            }
          : {}),
        action: { label: t('act.open'), onPress: () => open(r.id) },
      })
    }
  }

  const listStatus = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : items.length === 0 ? (
    <p className={s.empty} data-testid="rcv-empty">
      {t(`list.empty.${p.status}`)}
    </p>
  ) : undefined

  return (
    <div className={s.page} data-testid="receivables-page">
      <ObligationsHeader>
        <Button data-testid="rcv-add" onPress={() => set({ add: true })}>
          <Icon name="plus" size={16} />
          {t('add')}
        </Button>
      </ObligationsHeader>
      {status.isError && (
        <div className="notice error" role="alert">
          {t('failed', { reason: errorText(status.error) })}
        </div>
      )}
      <RecordTracker
        testId="rcv-tracker"
        actions={
          <ActionStrip
            items={actions}
            onCheck={() => check.mutate({})}
            checking={check.isPending}
            checkLabel={check.isSuccess ? t('check.queued') : t('check.now')}
            testId="rcv-actions"
          />
        }
        kpis={
          q.data?.summary && p.status !== 'closed' ? (
            <Kpis t={t} summary={q.data.summary} />
          ) : undefined
        }
        list={
          <RecordList<Receivable>
            label={t('list.title')}
            testId="rcv-list"
            rowTestId="rcv-row"
            rows={items}
            groups={groups}
            rowKey={(r) => r.id}
            rowName={name}
            titleLabel={t('col.name')}
            title={name}
            sub={(r) => subLine(t, r)}
            lead={(r) => (
              <Icon
                name={
                  r.kind === ReceivableKind.RAIL_COMP || r.kind === ReceivableKind.FLIGHT_COMP
                    ? 'calendar'
                    : 'receipt'
                }
                size={16}
              />
            )}
            columns={[
              {
                id: 'date',
                label: t('col.date'),
                width: 'md',
                render: (r) => <DateCell t={t} r={r} />,
              },
              {
                id: 'status',
                label: t('col.status'),
                width: 'md',
                priority: 'low',
                render: (r) => <ReceivableStatusChip t={t} r={r} />,
              },
              {
                id: 'amount',
                label: t('row.amount'),
                width: 'md',
                align: 'end',
                render: (r) => <AmountCell t={t} r={r} />,
              },
            ]}
            openId={p.item || null}
            onOpen={open}
            decisions={(r) => {
              if (!r.isMine) return undefined
              if (r.status === ReceivableStatus.PROPOSED)
                return [
                  {
                    label: t('action.confirm'),
                    primary: true,
                    testId: 'rcv-confirm',
                    isDisabled: status.isPending,
                    onPress: () => act(r, StatusAction.CONFIRM),
                  },
                  {
                    label: t('action.dismiss'),
                    testId: 'rcv-dismiss',
                    isDisabled: status.isPending,
                    onPress: () => act(r, StatusAction.DISMISS),
                  },
                ]
              if (isExpected(r))
                return [{ label: t('action.pick'), testId: 'rcv-pick', onPress: () => open(r.id) }]
              return undefined
            }}
            tone={(r) =>
              r.status === ReceivableStatus.PROPOSED
                ? 'agent'
                : isExpected(r)
                  ? r.overdue
                    ? 'attn'
                    : undefined
                  : 'dim'
            }
            toolbar={
              <SegmentedControl<Group>
                label={t('filter.label')}
                size="sm"
                value={p.status}
                onChange={(v) => set({ status: v })}
                options={GROUPS.map((g) => ({ value: g, label: t(`filter.${g}`) }))}
              />
            }
            density={{ value: density, onChange: setDensity }}
            {...(listStatus ? { status: listStatus } : {})}
            foot={t('foot', { n: items.length })}
          />
        }
      />
      <ReceivableDrawer
        id={p.item || null}
        items={items}
        ids={ids}
        onMove={open}
        onClose={() => open(null)}
      />
      <ReceivableForm open={p.add} initial={null} onClose={() => set({ add: false })} />
    </div>
  )
}

function Kpis({ t, summary }: { t: T; summary: Summary }) {
  const out = summary.outstanding
  const items: Kpi[] = [
    {
      id: 'outstanding',
      label: t('kpi.outstanding'),
      value: (
        <span data-testid="rcv-outstanding">
          <Amount value={out?.amount ?? '0'} currency={out?.currency || 'EUR'} tone="none" />
        </span>
      ),
      ...(summary.unknownAmount > 0 ? { sub: t('kpi.unknown', { n: summary.unknownAmount }) } : {}),
    },
    { id: 'expected', label: t('kpi.expected'), value: String(summary.expected) },
    {
      id: 'overdue',
      label: t('kpi.overdue'),
      value: <span data-testid="rcv-overdue">{summary.overdue}</span>,
      ...(summary.overdue > 0 ? { tone: 'danger' as const } : {}),
    },
    { id: 'claim', label: t('kpi.claimSoon'), value: String(summary.claimSoon) },
  ]
  return (
    <div data-testid="rcv-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

function subLine(t: T, r: Receivable): string {
  return [
    t(`kind.${kindName(r.kind)}`),
    r.counterparty && r.counterparty !== r.title ? r.counterparty : '',
    !r.isMine ? t('chip.partner') : r.isShared ? t('chip.shared') : t('chip.private'),
  ]
    .filter(Boolean)
    .join(' · ')
}

export function ReceivableStatusChip({ t, r }: { t: T; r: Receivable }) {
  let tone: StatusTone = 'neutral'
  let text: string = t(`status.${statusName(r.status)}`)
  if (r.status === ReceivableStatus.PROPOSED) tone = 'agent'
  else if (r.status === ReceivableStatus.PAID) tone = 'ok'
  else if (r.overdue && isExpected(r)) {
    tone = 'danger'
    text = t('chip.overdue')
  } else if (isExpected(r)) tone = 'info'
  return <StatusChip tone={tone}>{text}</StatusChip>
}

function DateCell({ t, r }: { t: T; r: Receivable }) {
  const { fmt } = useLocale()
  const comp = r.kind === ReceivableKind.RAIL_COMP || r.kind === ReceivableKind.FLIGHT_COMP
  if (r.paidOn)
    return <span className={s.muted}>{t('row.paid', { date: fmt.date(r.paidOn) })}</span>
  if (r.expectedBy) return <span>{t('row.expected', { date: fmt.date(r.expectedBy) })}</span>
  if (r.claimDeadline)
    return (
      <span>
        {comp
          ? t('row.claimBy', { date: fmt.date(r.claimDeadline) })
          : t('row.limitation', { date: fmt.date(r.claimDeadline) })}
      </span>
    )
  return <span className={s.muted}>—</span>
}

function AmountCell({ t, r }: { t: T; r: Receivable }) {
  if (!r.amount) return <span className={s.muted}>{t('row.unknownAmount')}</span>
  const part = isExpected(r) && Number(r.received?.amount ?? 0) > 0 && r.outstanding
  return (
    <span className={s.amount}>
      <Amount value={r.amount.amount} currency={r.amount.currency} tone="none" />
      {part && r.outstanding && (
        <span className={s.muted}>
          {t('row.outstandingShort')}{' '}
          <Amount value={r.outstanding.amount} currency={r.outstanding.currency} tone="none" />
        </span>
      )}
    </span>
  )
}
