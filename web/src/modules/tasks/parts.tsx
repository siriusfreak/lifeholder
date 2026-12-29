import { useMemo } from 'react'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Avatar, type AvatarTone } from '../../ui/kit/Avatar.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import type { HouseholdMembers } from './members.ts'
import { Assignee, daysUntil, type Task } from './queries.ts'
import type { T } from './rows.ts'

// shortDate is a date as the list shows it: «20 нояб.», with the year when it is not this year.
export function useShortDate(): (iso: string) => string {
  const { locale } = useLocale()
  return useMemo(() => {
    const tag = INTL_LOCALE[locale]
    const day = new Intl.DateTimeFormat(tag, { day: 'numeric', month: 'short' })
    const year = new Intl.DateTimeFormat(tag, { day: 'numeric', month: 'short', year: 'numeric' })
    const now = new Date().getFullYear()
    return (iso: string) => {
      const d = new Date(`${iso}T00:00:00`)
      return (d.getFullYear() === now ? day : year).format(d)
    }
  }, [locale])
}

// DueChip: the due date in words, red when it has passed or is today, amber within three days.
export function DueChip({ t, due, today }: { t: T; due: string | undefined; today: string }) {
  const short = useShortDate()
  if (!due) return null
  const now = new Date(`${today}T12:00:00`)
  const days = daysUntil(due, now)
  if (days < 0)
    return (
      <Chip tone="danger">
        <span data-testid="due-chip">{t('due.overdue', { date: short(due) })}</span>
      </Chip>
    )
  if (days === 0)
    return (
      <Chip tone="warn">
        <span data-testid="due-chip">{t('due.today')}</span>
      </Chip>
    )
  if (days === 1)
    return (
      <Chip tone="warn">
        <span data-testid="due-chip">{t('due.tomorrow')}</span>
      </Chip>
    )
  return (
    <Chip tone={days <= 3 ? 'warn' : 'date'}>
      <span data-testid="due-chip">{short(due)}</span>
    </Chip>
  )
}

// OwnerChip: mine and private, shared, or another member's (by name when the row knows whose).
export function OwnerChip({
  t,
  isMine,
  shared,
  owner,
}: {
  t: T
  isMine: boolean
  shared: boolean
  // The owner's name, when it is someone else's and the row knows whose.
  owner?: string | undefined
}) {
  if (!isMine) return <Chip>{owner ?? t('owner.partner')}</Chip>
  return shared ? <Chip>{t('owner.shared')}</Chip> : <Chip tone="private">{t('owner.mine')}</Chip>
}

// MemberChip: a household member by name, with their avatar in the member's tone.
export function MemberChip({
  name,
  tone,
  testId,
}: {
  name: string
  tone: AvatarTone
  testId?: string
}) {
  return (
    <Chip icon={<Avatar name={name} tone={tone} size="sm" />}>
      <span data-testid={testId}>{name}</span>
    </Chip>
  )
}

// AssigneeChip: who does a shared task, as a member chip (me as «я»); nothing when anyone may.
export function AssigneeChip({
  t,
  task,
  members,
}: {
  t: T
  task: Task
  members: HouseholdMembers
}) {
  if (task.assignee === undefined) return null
  const id = members.assigneeOf(task)
  const name = task.assignee === Assignee.ME ? t('assign.me') : (members.name(id) ?? t('partner'))
  return <MemberChip name={name} tone={members.tone(id)} testId="assignee-chip" />
}
