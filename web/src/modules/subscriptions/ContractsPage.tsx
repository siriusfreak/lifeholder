import { useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { listScope } from '../../api/listScope.ts'
import { enumOf } from '../../api/restShape.ts'
import { useDensity } from '../../app/density.tsx'
import { useScope } from '../../app/scope.tsx'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import type { ListContractsResponse } from '../../gen/lifeholder/subscriptions/v1/contracts_pb.ts'
import {
  CategorySchema,
  type Subscription,
} from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { FilterSearch } from '../../ui/FilterBar.tsx'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { SubDrawer } from './drawer/SubDrawer.tsx'
import { AddForm } from './forms/AddForm.tsx'
import { messages } from './i18n.ts'
import { SUBS_PLAN_KINDS } from './kinds.ts'
import { useSubParams } from './params.ts'
import { MonthlyAmount, SubStatus, type T, WhoPays } from './parts.tsx'
import {
  CATEGORIES,
  CONTRACT_CATEGORIES,
  ContractService,
  categoryName,
  daysUntil,
  displayName,
  initials,
  isShared,
  moneyOf,
} from './queries.ts'
import s from './subscriptions.module.css'

// «Договоры»: the contracts register over the subscriptions — rent, insurance, telecom, energy,
// gym and everything with Kündigung terms or a contract document — as a record tracker: the last
// days to cancel and the terms waiting for review on top, the figures, the list by the month of
// the next possible end, and the same SubDrawer with the Kündigung letter.
export function ContractsPage() {
  const t = useT(messages)
  const { locale } = useLocale()
  const { scope } = useScope()
  const sp = useSubParams()
  const { density, setDensity } = useDensity()
  const category = sp.category
    ? (enumOf(CategorySchema, sp.category) as number | undefined)
    : undefined
  const list = useQuery(ContractService.method.listContracts, {
    scope: listScope[scope],
    lang: locale,
    ...(category ? { category } : {}),
  })
  const items = list.data?.items ?? []
  const rows = useMemo(() => {
    const q = sp.q.toLocaleLowerCase()
    return items.filter(
      (x) =>
        !q ||
        `${displayName(x)} ${x.name} ${x.merchant} ${x.contractNumber ?? ''}`
          .toLocaleLowerCase()
          .includes(q),
    )
  }, [items, sp.q])
  const ids = useMemo(() => rows.map((x) => x.id), [rows])
  const options = useMemo(
    () =>
      [
        ...CONTRACT_CATEGORIES,
        ...CATEGORIES.map(categoryName).filter((c) => !CONTRACT_CATEGORIES.includes(c)),
      ].map((c) => ({ id: c, label: t(`cat.${c}`) })),
    [t],
  )
  const actions = useContractActions(t, items, sp.open)
  const status = list.isPending ? (
    <Skeleton rows={5} label={t('list.loading')} />
  ) : list.isError ? (
    <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  ) : rows.length === 0 ? (
    <div className={s.empty} data-testid="contracts-empty">
      <p>{sp.filtered ? t('list.emptyFiltered') : t('contracts.empty')}</p>
    </div>
  ) : undefined
  const monthly = moneyOf(list.data?.monthly)
  return (
    <div className={s.page}>
      <ObligationsHeader>
        <Button data-testid="contracts-add" onPress={() => sp.setAdding(true)}>
          <Icon name="plus" size={16} />
          {t('contracts.addShort')}
        </Button>
      </ObligationsHeader>
      <RecordTracker
        testId="contracts-page"
        actions={<ActionStrip items={actions} testId="contracts-actions" />}
        kpis={list.data && <ContractKpis t={t} data={list.data} />}
        proposals={<HubProposals kinds={SUBS_PLAN_KINDS} testId="contracts-proposals" />}
        list={
          <RecordList<Subscription>
            label={t('contracts.list')}
            testId="contracts-list"
            rowTestId="contracts-row"
            rows={rows}
            rowKey={(x) => x.id}
            rowName={displayName}
            titleLabel={t('contracts.col.name')}
            title={displayName}
            sub={(x) => contractLine(t, x)}
            lead={(x) => initials(displayName(x))}
            groupBy={{ date: (x) => endDate(x), unit: 'month' }}
            columns={[
              {
                id: 'who',
                label: t('col.who'),
                width: 'sm',
                priority: 'low',
                render: (x) => <WhoPays x={x} />,
              },
              {
                id: 'end',
                label: t('contracts.col.end'),
                width: 'lg',
                render: (x) => <EndCell t={t} x={x} />,
              },
              {
                id: 'status',
                label: t('col.status'),
                width: 'md',
                priority: 'low',
                render: (x) => <SubStatus x={x} />,
              },
              {
                id: 'amount',
                label: t('col.monthly'),
                width: 'md',
                align: 'end',
                render: (x) => <MonthlyAmount x={x} />,
              },
            ]}
            openId={sp.openId}
            onOpen={sp.open}
            toolbar={
              <>
                <FilterSearch
                  value={sp.q}
                  onChange={sp.setQ}
                  placeholder={t('contracts.search')}
                  testId="contracts-search"
                />
                <span className={s.filter}>
                  <Select<string>
                    aria-label={t('contracts.type')}
                    value={sp.category || 'any'}
                    onChange={(v) => sp.setCategory(v === 'any' || v === null ? '' : v)}
                    options={[{ id: 'any', label: t('filter.categoryAny') }, ...options]}
                    data-testid="contracts-filter-type"
                  />
                </span>
                <HelpPopover title={t('contracts.help.title')} testId="contracts-help">
                  {t('contracts.help.text')}
                </HelpPopover>
              </>
            }
            density={{ value: density, onChange: setDensity }}
            {...(status ? { status } : {})}
            foot={
              <span>
                {t('contracts.foot', { n: items.length })} · {t('foot.monthly')}{' '}
                <Amount value={monthly.amount} currency={monthly.currency} tone="none" />
              </span>
            }
          />
        }
      />
      <SubDrawer
        id={sp.openId}
        ids={ids}
        onMove={sp.open}
        onClose={() => sp.open(null)}
        returnFocusTo={() =>
          sp.openId
            ? document.querySelector<HTMLElement>(`[data-record-open="${CSS.escape(sp.openId)}"]`)
            : null
        }
      />
      <AddForm
        open={sp.add}
        signalId=""
        contract
        onClose={() => sp.setAdding(false)}
        onCreated={sp.created}
      />
    </div>
  )
}

// The day the contract's end is decided by: a sent Kündigung's end, else the last day to cancel,
// else the end of its term.
function endDate(x: Subscription): string | undefined {
  return x.cancellation?.effective ?? x.cancelBy ?? x.termEnd
}

function contractLine(t: T, x: Subscription): string {
  return [
    t(`cat.${categoryName(x.category)}`),
    x.contractNumber ? t('contracts.no', { n: x.contractNumber }) : '',
    isShared(x) ? t('row.shared') : '',
    x.isMine ? '' : t('row.of', { name: x.ownerName }),
    x.contractDocs ? t('contracts.docs', { n: x.contractDocs }) : '',
  ]
    .filter(Boolean)
    .join(' · ')
}

// What the register says about a contract's end: the last day to cancel, «any time», a sent
// Kündigung, or that no terms are known.
export function cancelText(t: T, x: Subscription, date: (iso: string) => string): string {
  const c = x.cancellation
  if (c) {
    if (c.confirmedOn)
      return c.effective
        ? t('contracts.endsOn', { date: date(c.effective) })
        : t('contracts.confirmed')
    return t('contracts.sentOn', { date: date(c.sentOn) })
  }
  if (x.cancelAnytime && x.termEnd) return t('contracts.anytime', { end: date(x.termEnd) })
  if (x.cancelBy) {
    const days = daysUntil(x.cancelBy)
    return days < 0
      ? t('contracts.missed', { date: date(x.cancelBy) })
      : t('contracts.cancelBy', { date: date(x.cancelBy), n: days })
  }
  if (x.pendingTerms > 0) return t('contracts.termsPending')
  return t('contracts.noTerms')
}

function hasTerms(x: Subscription): boolean {
  return !!(x.cancellation || (x.cancelAnytime && x.termEnd) || x.cancelBy)
}

function EndCell({ t, x }: { t: T; x: Subscription }) {
  const { fmt } = useLocale()
  const soon =
    !!x.cancelBy &&
    !x.cancelAnytime &&
    !x.cancellation &&
    daysUntil(x.cancelBy) >= 0 &&
    daysUntil(x.cancelBy) <= 60
  return (
    <span className={s.endCell}>
      <span className={soon ? s.soon : undefined} data-testid="contracts-end">
        {cancelText(t, x, fmt.date)}
      </span>
      {x.pendingTerms > 0 && hasTerms(x) && (
        <span data-testid="contracts-pending">
          <Chip tone="info">{t('contracts.pendingChip')}</Chip>
        </span>
      )}
    </span>
  )
}

function ContractKpis({ t, data }: { t: T; data: ListContractsResponse }) {
  const { fmt } = useLocale()
  const next = data.items.find(
    (x) => x.cancelBy && !x.cancelAnytime && !x.cancellation && daysUntil(x.cancelBy) >= 0,
  )
  const m = moneyOf(data.monthly)
  const y = moneyOf(data.yearly)
  const items: Kpi[] = [
    {
      id: 'count',
      label: t('contracts.kpi.count'),
      value: String(data.items.length),
      sub: t('contracts.kpi.countSub'),
    },
    {
      id: 'month',
      label: t('kpi.month'),
      value: <Amount value={m.amount} currency={m.currency} tone="none" />,
      sub: t('contracts.kpi.year', { amount: fmt.money(y.amount, y.currency) }),
    },
    {
      id: 'due',
      label: t('contracts.kpi.due'),
      value: <span data-testid="contracts-kpi-due">{data.dueSoon}</span>,
      ...(data.dueSoon ? { tone: 'warn' as const } : {}),
      sub: next?.cancelBy
        ? t('kpi.deadlinesNext', { name: displayName(next), date: fmt.date(next.cancelBy) })
        : t('contracts.kpi.dueNone'),
    },
    {
      id: 'pending',
      label: t('contracts.kpi.pending'),
      value: String(data.items.filter((x) => x.pendingTerms > 0).length),
      sub: t('contracts.kpi.pendingSub'),
    },
  ]
  return (
    <div data-testid="contracts-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

// What needs action in the register: a last day to cancel within 60 days, and terms read from a
// contract waiting for review.
function useContractActions(
  t: T,
  items: readonly Subscription[],
  open: (id: string) => void,
): ActionItem[] {
  const { fmt } = useLocale()
  const out: ActionItem[] = []
  for (const x of items) {
    if (x.cancelBy && !x.cancelAnytime && !x.cancellation) {
      const days = daysUntil(x.cancelBy)
      if (days >= 0 && days <= 60) {
        const a = moneyOf(x.monthly, x.currency)
        out.push({
          id: `deadline-${x.id}`,
          urgent: days <= 14,
          chip: { label: t('act.until', { date: fmt.date(x.cancelBy) }), tone: 'warn' },
          text: t('act.deadline', { name: displayName(x) }),
          amount: <Amount value={a.amount} currency={a.currency} tone="none" />,
          action: { label: t('act.decide'), onPress: () => open(x.id) },
        })
      }
    }
    if (x.pendingTerms > 0) {
      out.push({
        id: `terms-${x.id}`,
        chip: { label: t('act.terms'), tone: 'info' },
        text: t('act.termsText', { name: displayName(x) }),
        action: { label: t('act.open'), onPress: () => open(x.id) },
      })
    }
  }
  return out
}
