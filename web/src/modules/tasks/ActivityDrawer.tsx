import { useQuery } from '@connectrpc/connect-query'
import { useId, useState } from 'react'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Drawer, useViewportWidth } from '../../ui/Drawer.tsx'
import { Icon } from '../../ui/icons.tsx'
import { IconButton } from '../../ui/kit/Button.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { messages } from './i18n.ts'
import type { HouseholdMembers } from './members.ts'
import { MemberChip } from './parts.tsx'
import { instant, TaskService } from './queries.ts'
import { monthOf, shiftMonth } from './recurrence.ts'
import s from './tasks.module.css'

// «Кто что сделал» (?view=activity): the shared tasks each member ticked off in a month and how
// many were assigned to them; private tasks never count.
export function ActivityDrawer({
  open,
  onClose,
  members,
}: {
  open: boolean
  onClose: () => void
  members: HouseholdMembers
}) {
  const t = useT(messages)
  const { locale, fmt } = useLocale()
  const id = useId()
  const phone = useViewportWidth() <= 760
  const current = monthOf(new Date())
  const [month, setMonth] = useState(current)
  const q = useQuery(TaskService.method.getActivity, { month }, { enabled: open })
  const [y, m] = month.split('-').map(Number)
  const label = new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric' }).format(
    new Date(y ?? 2026, (m ?? 1) - 1, 1),
  )
  const data = q.data
  const max = Math.max(1, ...(data?.members.map((x) => x.done) ?? [1]))
  // Who ticked an item off, by the names «who did what» lists.
  const byName = new Map(
    (data?.members ?? []).filter((x) => x.name).map((x) => [x.memberId, x.name]),
  )
  return (
    <Drawer
      open={open}
      onClose={onClose}
      labelledBy={id}
      side={phone ? 'bottom' : 'right'}
      mode="overlay"
      width={440}
      testId="activity"
      header={
        <h2 id={id} className={s.drawerTitle}>
          {t('activity.title')}
        </h2>
      }
    >
      <div className={s.tab}>
        <p className={s.muted}>{t('activity.lead')}</p>
        <div className={s.monthNav}>
          <IconButton
            label={t('activity.prev')}
            icon={<Icon name="chevronLeft" size={16} />}
            onPress={() => setMonth(shiftMonth(month, -1))}
            data-testid="activity-prev"
          />
          <span className={s.month} data-testid="activity-month">
            {label}
          </span>
          <IconButton
            label={t('activity.next')}
            icon={<Icon name="chevron" size={16} />}
            isDisabled={month >= current}
            onPress={() => setMonth(shiftMonth(month, 1))}
            data-testid="activity-next"
          />
        </div>
        {q.isPending ? (
          <Skeleton rows={3} label={t('loading')} />
        ) : q.isError || !data ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <>
            <ul className={s.plain}>
              {data.members.map((x) => (
                <li
                  key={x.memberId || (x.isMe ? 'me' : x.name)}
                  className={s.member}
                  data-testid="activity-member"
                >
                  <span className={s.memberName}>
                    {x.isMe ? t('assign.me') : x.name || members.name(x.memberId) || t('partner')}
                  </span>
                  <span className={s.bar} aria-hidden="true">
                    <span style={{ inlineSize: `${(x.done / max) * 100}%` }} />
                  </span>
                  <span className={s.muted}>
                    {t('activity.done', { n: x.done })}
                    {x.assigned > 0 ? ` · ${t('activity.assigned', { n: x.assigned })}` : ''}
                  </span>
                </li>
              ))}
            </ul>
            {data.items.length === 0 ? (
              <p className={s.muted} data-testid="activity-empty">
                {t('activity.empty')}
              </p>
            ) : (
              <ul className={s.plain}>
                {data.items.map((it) => (
                  <li key={it.taskId} className={s.step} data-testid="activity-item">
                    <span className={s.itemDate}>{fmt.date(instant(it.completedAt) ?? '')}</span>
                    <span className={s.grow}>{it.title}</span>
                    <MemberChip
                      name={
                        it.byMe
                          ? t('assign.me')
                          : (byName.get(it.byMemberId) ??
                            members.name(it.byMemberId) ??
                            t('partner'))
                      }
                      tone={members.tone(it.byMemberId)}
                    />
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </div>
    </Drawer>
  )
}
