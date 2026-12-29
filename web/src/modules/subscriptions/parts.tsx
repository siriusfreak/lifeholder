import type { Subscription } from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { SubscriptionStatus } from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Avatar } from '../../ui/kit/Avatar.tsx'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { messages } from './i18n.ts'
import {
  CADENCES,
  cadenceName,
  categoryName,
  daysUntil,
  displayName,
  isEnded,
  isShared,
  moneyOf,
  statusName,
  useMemberTone,
  useSpouse,
  withoutPrice,
} from './queries.ts'
import s from './subscriptions.module.css'

export type T = TFunction<MessageKey<typeof messages>>

// The «в месяц»-style words of every cadence, for names made of a price.
export function perLabels(t: T): string[] {
  return CADENCES.map((c) => t(`per.${cadenceName(c)}`))
}

// The name in a list that shows the amount in a column of its own: without the price part a
// same-merchant name carries («Patreon · 5,50 € в месяц»).
export function useListName(t: T) {
  const { fmt } = useLocale()
  return (x: Subscription) => {
    const a = moneyOf(x.amount, x.currency)
    return withoutPrice(displayName(x), fmt.money(a.amount, a.currency), perLabels(t))
  }
}

// The line under a subscription's name: its category, account, who shares it, a pool, merges.
export function subLine(t: T, x: Subscription, date: (iso: string) => string): string {
  return [
    t(`cat.${categoryName(x.category)}`),
    cancelHint(t, x, date),
    x.accountName ?? '',
    isShared(x) ? t('row.shared') : '',
    x.isMine || !x.ownerName.trim() ? '' : t('row.of', { name: x.ownerName }),
    (x.poolMembers ?? 0) > 0 ? t('row.poolN', { n: x.poolMembers ?? 0 }) : '',
    x.variable ? t('row.variable') : '',
    x.mergedCount ? t('merge.badge', { n: x.mergedCount }) : '',
  ]
    .filter(Boolean)
    .join(' · ')
}

// When a running contract can end, on the row's line: «в любой момент», or its last day to cancel
// when that is more than 30 days away (a closer one is the row's chip, a sent Kündigung too).
function cancelHint(t: T, x: Subscription, date: (iso: string) => string): string {
  if (isEnded(x) || x.cancellation || x.status === SubscriptionStatus.SUGGESTED) return ''
  if (x.cancelAnytime) return t('row.cancelAnytime')
  if (x.cancelBy && daysUntil(x.cancelBy) > 30)
    return t('row.cancelByShort', { date: date(x.cancelBy) })
  return ''
}

// What state a subscription is in, as one chip: a suggestion, alerts, a Kündigung deadline close,
// a sent Kündigung, ended, or simply running.
export function SubStatus({ x, owing }: { x: Subscription; owing?: string | undefined }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  let tone: StatusTone = 'ok'
  let text: string = t(`status.${statusName(x.status)}`)
  if (x.status === SubscriptionStatus.SUGGESTED) {
    tone = 'agent'
    text = t('row.new')
  } else if (isEnded(x)) tone = 'neutral'
  else if (x.cancellation) {
    tone = 'neutral'
    text = x.cancellation.effective
      ? t('row.endsOn', { date: fmt.date(x.cancellation.effective) })
      : t('row.kuendigung')
  } else if (x.openEvents > 0) {
    tone = 'warn'
    text = t('row.alerts', { n: x.openEvents })
  } else if (owing) {
    tone = 'warn'
    text = t('row.owing', { name: owing })
  } else if (
    x.cancelBy &&
    !x.cancelAnytime &&
    daysUntil(x.cancelBy) >= 0 &&
    daysUntil(x.cancelBy) <= 30
  ) {
    tone = 'warn'
    text = t('row.cancelByShort', { date: fmt.date(x.cancelBy) })
  }
  return (
    <span data-testid="subs-status">
      <StatusChip tone={tone}>{text}</StatusChip>
    </span>
  )
}

// Who pays: the owner's initial, and the other member's too on a shared subscription.
export function WhoPays({ x }: { x: Subscription }) {
  const tone = useMemberTone()
  const spouse = useSpouse()
  const t = useT(messages)
  const owner = x.ownerName.trim() || '—'
  const other = isShared(x) && spouse ? (spouse.id === x.ownerId ? undefined : spouse) : undefined
  const label = other ? t('row.whoBoth', { a: owner, b: other.name }) : owner
  return (
    <span className={s.who} title={label}>
      <span className="visually-hidden">{label}</span>
      <Avatar name={owner} tone={tone(x.ownerId)} size="sm" />
      {other && <Avatar name={other.name} tone={tone(other.id)} size="sm" />}
    </span>
  )
}

// The next charge: its date and how far it is; nothing for an ended subscription.
export function NextCharge({ x }: { x: Subscription }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const next = isEnded(x) ? undefined : x.nextCharge
  if (!next) return <span className={s.muted}>—</span>
  const days = daysUntil(next)
  return (
    <span className={s.next}>
      <span className={s.mono}>{fmt.date(next)}</span>
      <span className={s.muted}>
        {days < 0
          ? t('row.overdue')
          : days === 0
            ? t('strip.today')
            : t('strip.inDays', { n: days })}
      </span>
    </span>
  )
}

export function MonthlyAmount({ x }: { x: Subscription }) {
  const m = moneyOf(x.monthly, x.currency)
  return <Amount value={m.amount} currency={m.currency} tone="none" />
}
