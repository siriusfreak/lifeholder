import './stories.css'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Amount } from '../shared.tsx'
import { storyMessages } from './i18n.ts'
import type { Story, StoryExpectation, StoryMember } from './storiesApi.ts'

export type ST = TFunction<MessageKey<typeof storyMessages>>

// What a story still waits for, in words: «ждём возврат 49,90 € от WWW.MUSTER-TICKETS».
export function expectationText(
  t: ST,
  e: StoryExpectation,
  fmtMoney: (a: string, c: string) => string,
) {
  const amount = fmtMoney(e.amount.amount, e.amount.currency)
  const who = e.counterparty || t('story.someone')
  return t(`story.expect.${e.kind}`, { amount, who })
}

// Bookings that answer another one come after it on the same day: a refund or a payback after
// the purchase, money sent back after the payback it returns. The server orders by date and then
// id, which put a refund above the purchase it refunds. (Links cannot order them: «returned_to»
// points from the later booking to the earlier one.)
const ROLE_RANK: Record<StoryMember['role'], number> = {
  purchase: 0,
  p2p: 0,
  other: 0,
  refund: 1,
  reimbursement: 1,
  returned: 2,
}

// orderMembers sorts by date, then by role, then keeps the server's order.
export function orderMembers(members: readonly StoryMember[]): StoryMember[] {
  return members
    .map((m, i) => ({ m, i }))
    .sort(
      (a, b) =>
        a.m.booking_date.localeCompare(b.m.booking_date) ||
        ROLE_RANK[a.m.role] - ROLE_RANK[b.m.role] ||
        a.i - b.i,
    )
    .map((x) => x.m)
}

// The bookings of a story in date order (see orderMembers), then the money still expected as a dashed step, then
// the net (own share).
export function StoryTimeline({
  story,
  current,
  onOpen,
  renderActions,
}: {
  story: Story
  current?: string | undefined
  onOpen?: ((id: string) => void) | undefined
  renderActions?: ((m: StoryMember) => React.ReactNode) | undefined
}) {
  const t = useT(storyMessages)
  const { fmt } = useLocale()
  const reversed = new Set(story.links.filter((l) => l.role === 'returned_to').map((l) => l.to_id))
  return (
    <>
      <ol className="story-timeline" data-testid="story-timeline">
        {orderMembers(story.members).map((m) => (
          <li
            key={m.id}
            className={m.id === current ? 'current' : undefined}
            data-testid="story-member"
            data-role={m.role}
          >
            <div className="grow">
              <div className="small">
                <strong>{t(`story.role.${m.role}`)}</strong>
                {m.role === 'reimbursement' && reversed.has(m.id) ? (
                  <span className="muted"> · {t('story.reversed')}</span>
                ) : null}{' '}
                {onOpen && m.id !== current ? (
                  <button
                    type="button"
                    className="tx-pick story-open"
                    data-testid="story-open"
                    onClick={() => onOpen(m.id)}
                  >
                    {m.name}
                  </button>
                ) : (
                  <span>{m.name}</span>
                )}
                {m.id === current ? <span className="muted"> · {t('story.this')}</span> : null}
              </div>
              <div className="muted xsmall num">
                {fmt.date(m.booking_date)} · {m.account_name}
              </div>
              {renderActions?.(m)}
            </div>
            <Amount amount={m.amount.amount} currency={m.amount.currency} />
          </li>
        ))}
        {story.status === 'open' &&
          story.expectations.map((e) => (
            <li key={e.kind} className="pending" data-testid="story-expectation" data-kind={e.kind}>
              <div className="grow">
                <div className="small">{expectationText(t, e, fmt.money)}</div>
                <div className="xsmall">
                  {e.since ? t('story.expect.since', { date: fmt.date(e.since) }) : ''}
                  {e.overdue ? ` · ${t('story.expect.overdue')}` : ''}
                </div>
              </div>
            </li>
          ))}
      </ol>
      <div className="story-net small" data-testid="story-net">
        <span className="muted">{t('story.net')}</span>
        <Amount amount={story.net.amount} currency={story.net.currency} />
      </div>
    </>
  )
}
