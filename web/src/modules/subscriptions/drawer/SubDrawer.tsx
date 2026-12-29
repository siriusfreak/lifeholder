import { useMutation, useQuery } from '@connectrpc/connect-query'
import { type ReactNode, useEffect, useState } from 'react'
import { CommentsSection } from '../../../components/comments/index.ts'
import { HistoryList } from '../../../components/history/index.ts'
import {
  type GetSubscriptionResponse,
  SubscriptionOrigin,
  SubscriptionStatus,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { useConfirm } from '../../../ui/kit/Dialog.tsx'
import { RecordDrawer, type RecordTab } from '../../../ui/kit/RecordDrawer.tsx'
import { EditForm } from '../forms/EditForm.tsx'
import { messages } from '../i18n.ts'
import { SubStatus, type T } from '../parts.tsx'
import {
  cadenceName,
  displayName,
  isShared,
  moneyOf,
  SubscriptionService,
  useInvalidateSubs,
} from '../queries.ts'
import s from './drawer.module.css'
import { MainTab } from './MainTab.tsx'
import { PaymentsTab } from './PaymentsTab.tsx'
import { PoolTab } from './PoolTab.tsx'

export type SubTab = 'main' | 'payments' | 'pool' | 'history' | 'comments'

export interface SubDrawerProps {
  id: string | null
  // The list the subscription was opened from, in order: J/K and the arrows move through it.
  ids: readonly string[]
  onMove: (id: string) => void
  onClose: () => void
  returnFocusTo?: () => HTMLElement | null
}

// SubDrawer (obligations-subscriptions.html, ?open=subscription:<id>): the head (name, amount per
// period, chips, who changed it), then Основное · Платежи · Участники · История · Комментарии in
// place of the old drawer's long column of sections; the footer changes the amount, period and
// the rest in a FormDrawer, and deletes one added by hand.
export function SubDrawer({ id, ids, onMove, onClose, returnFocusTo }: SubDrawerProps) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const q = useQuery(
    SubscriptionService.method.getSubscription,
    { id: id ?? '', lang: locale },
    { enabled: id !== null },
  )
  const [tab, setTab] = useState<SubTab>('main')
  const [editing, setEditing] = useState(false)
  // Another subscription opens on its main tab.
  useEffect(() => {
    if (id !== null) setTab('main')
  }, [id])
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const d = q.data?.subscription ? q.data : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('dr.kind'),
    icon: 'repeat' as const,
    testId: 'subs-drawer',
    closeTestId: 'subs-drawer-close',
    ...(returnFocusTo ? { returnFocusTo } : {}),
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  // One RecordDrawer from loading to loaded: the panel keeps its place, focus and scroll.
  const status = q.isError ? (
    <div className="notice error" role="alert" data-testid="subs-drawer-error">
      {t('dr.error', { reason: errorText(q.error) })}
    </div>
  ) : (
    <p className={s.muted}>{t('dr.loading')}</p>
  )
  return (
    <>
      <Loaded
        t={t}
        d={d}
        status={status}
        tab={tab}
        onTab={setTab}
        onEdit={() => setEditing(true)}
        onDeleted={onClose}
        onOpen={onMove}
        common={common}
      />
      {d?.subscription && (
        <EditForm open={editing} s={d.subscription} onClose={() => setEditing(false)} />
      )}
    </>
  )
}

type Common = Omit<Parameters<typeof RecordDrawer>[0], 'title'>

function Loaded({
  t,
  d,
  status,
  tab,
  onTab,
  onEdit,
  onDeleted,
  onOpen,
  common,
}: {
  t: T
  d: GetSubscriptionResponse | undefined
  status: ReactNode
  tab: SubTab
  onTab: (t: SubTab) => void
  onEdit: () => void
  onDeleted: () => void
  onOpen: (id: string) => void
  common: Common
}) {
  const x = d?.subscription
  const { fmt } = useLocale()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateSubs()
  const remove = useMutation(SubscriptionService.method.deleteSubscription, {
    onSuccess: () => {
      void invalidate()
      onDeleted()
    },
  })
  if (!d || !x) return <RecordDrawer {...common} status={status} />
  const amount = moneyOf(x.amount, x.currency)
  const name = displayName(x)
  const canDelete = x.origin === SubscriptionOrigin.MANUAL && x.isMine
  const tabs: RecordTab<SubTab>[] = [
    {
      id: 'main',
      label: t('dr.tab.main'),
      render: () => <MainTab t={t} d={d} onOpen={onOpen} />,
    },
    {
      id: 'payments',
      label: t('dr.tab.payments'),
      count: d.charges.length,
      render: () => <PaymentsTab t={t} d={d} />,
    },
    ...(x.mergedInto
      ? []
      : [
          {
            id: 'pool' as const,
            label: t('dr.tab.pool'),
            ...(x.poolMembers ? { count: x.poolMembers } : {}),
            render: () => <PoolTab t={t} s={x} />,
          },
        ]),
    {
      id: 'history',
      label: t('dr.tab.history'),
      render: () => <HistoryList table="subscriptions" id={x.id} />,
    },
    {
      id: 'comments',
      label: t('dr.tab.comments'),
      render: () => <CommentsSection kind="subscription" id={x.id} headingClassName="" />,
    },
  ]
  return (
    <RecordDrawer<SubTab>
      {...common}
      title={name}
      amount={
        <span className={s.headAmount}>
          <Amount value={amount.amount} currency={amount.currency} size="xl" tone="none" />
          <span className={s.muted}>{t(`per.${cadenceName(x.cadence)}`)}</span>
        </span>
      }
      meta={
        <>
          <SubStatus x={x} />
          {isShared(x) && <Chip tone="neutral">{t('row.shared')}</Chip>}
          {(x.poolMembers ?? 0) > 0 && (
            <Chip tone="info" icon={<Icon name="users" size={12} />}>
              {t('row.poolN', { n: x.poolMembers ?? 0 })}
            </Chip>
          )}
          {x.accountName && <Chip>{x.accountName}</Chip>}
          {x.status === SubscriptionStatus.SUGGESTED && (
            <Chip tone="agent">{t('dr.confidence', { pct: Math.round(x.confidence * 100) })}</Chip>
          )}
        </>
      }
      byline={
        <span data-testid="subs-byline">
          {t('dr.byline', {
            origin: t(`dr.origin.${originName(x.origin)}`),
            date: x.updatedAt ? fmt.date(isoOf(x.updatedAt)) : '—',
          })}
        </span>
      }
      tabs={tabs}
      tab={tab}
      onTabChange={onTab}
      footer={
        x.editable ? (
          <>
            {canDelete && (
              <Button
                variant="ghost"
                data-testid="subs-act-delete"
                isDisabled={remove.isPending}
                onPress={() =>
                  void confirm({
                    title: t('act.confirmDelete', { name }),
                    message: t('act.confirmDeleteText'),
                    icon: <Icon name="trash" />,
                    onConfirm: () => remove.mutateAsync({ id: x.id }),
                  })
                }
              >
                <Icon name="trash" size={16} />
                {t('act.delete')}…
              </Button>
            )}
            <span className={s.grow} />
            <Button variant="pri" data-testid="subs-edit-open" onPress={onEdit}>
              {t('edit.open')}
            </Button>
            {dialog}
          </>
        ) : undefined
      }
    />
  )
}

function originName(o: SubscriptionOrigin): 'bank' | 'mail' | 'manual' {
  return o === SubscriptionOrigin.MAIL
    ? 'mail'
    : o === SubscriptionOrigin.MANUAL
      ? 'manual'
      : 'bank'
}

// A protobuf Timestamp as its day (YYYY-MM-DD) in the local zone.
function isoOf(ts: { seconds: bigint; nanos: number }): string {
  const d = new Date(Number(ts.seconds) * 1000)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}
