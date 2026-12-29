import './stories.css'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { Amount } from '../shared.tsx'
import { useTxParams } from '../useTxParams.ts'
import { storyMessages } from './i18n.ts'
import { StoryTimeline } from './StoryTimeline.tsx'
import { type StoryMember, storyKeys, useStoriesApi } from './storiesApi.ts'

// «История» in the transaction drawer: the chain this booking belongs to (purchase → resale to
// …0042 → sent back → refund pending), its net, and — for the booking's owner — what may join it
// and the decisions: «мероприятие отменено, жду возврат», «мне должны X», close, remove, name a
// person. Nothing shows for a booking without a story or candidates.
export function TxStorySection({ txId, debit }: { txId: string; debit: boolean }) {
  const t = useT(storyMessages)
  const api = useStoriesApi()
  const queryClient = useQueryClient()
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const tp = useTxParams()
  const [owedOpen, setOwedOpen] = useState(false)
  const [owedAmount, setOwedAmount] = useState('')
  const [owedWho, setOwedWho] = useState('')
  const [naming, setNaming] = useState<string | null>(null)
  // Without a story the marks stay folded behind one button (a phone's drawer is short).
  const [marksOpen, setMarksOpen] = useState(false)
  const [name, setName] = useState('')
  const q = useQuery({ queryKey: storyKeys.tx(txId), queryFn: () => api.tx(txId) })
  const act = useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSuccess: () => {
      setOwedOpen(false)
      setNaming(null)
    },
    onSettled: () => invalidateFinance(queryClient),
  })
  const data = q.data
  if (!data) return null
  const { story, candidates, can_edit: canEdit } = data
  const startable = canEdit && debit && !story
  if (!story && candidates.length === 0 && !startable) return null
  const open = story?.status === 'open'
  const hasKind = (k: string) => !!story?.expectations.some((e) => e.kind === k && e.manual)
  const memberActions = (m: StoryMember) => {
    if (!canEdit || !m.is_mine) return null
    return (
      <div className="money-actions xsmall">
        {m.person && naming !== m.id && (
          <button
            type="button"
            className="btn ghost"
            data-testid="story-name"
            onClick={() => {
              setNaming(m.id)
              setName(m.person_named ? m.name : '')
            }}
          >
            {t('story.action.name')}
          </button>
        )}
        {story && story.members.length > 1 && (
          <button
            type="button"
            className="btn ghost"
            data-testid="story-remove"
            disabled={act.isPending}
            onClick={() => act.mutate(() => api.remove(m.id))}
          >
            {t('story.action.remove')}
          </button>
        )}
        {naming === m.id && (
          <form
            className="story-form"
            onSubmit={(e) => {
              e.preventDefault()
              act.mutate(() => api.namePerson(m.id, name))
            }}
          >
            <label className="xsmall">
              {t('story.action.nameLabel', { who: m.person ?? m.name })}
              <input
                className="fld"
                value={name}
                maxLength={80}
                data-testid="story-name-input"
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <button type="submit" className="btn pri" disabled={act.isPending}>
              {t('story.action.nameSave')}
            </button>
            <button type="button" className="btn" onClick={() => setNaming(null)}>
              {t('story.action.cancel')}
            </button>
          </form>
        )}
      </div>
    )
  }
  return (
    <section data-testid="tx-story" aria-labelledby="tx-story-title">
      <h3 className="drawer-sec" id="tx-story-title">
        {t('story.title')}
        {story ? (
          <span className={`chip story-chip-gap ${open ? 'amber' : 'teal'}`}>
            {t(`story.status.${story.status}`)}
          </span>
        ) : null}
        {story && !story.shared ? (
          <span className="chip priv story-private-chip">{t('story.private')}</span>
        ) : null}
      </h3>
      {startable && candidates.length === 0 && (
        <p className="muted xsmall story-start">{t('story.start')}</p>
      )}
      {story && (
        <StoryTimeline
          story={story}
          current={txId}
          onOpen={tp.openTx}
          renderActions={memberActions}
        />
      )}
      {canEdit && !story && !marksOpen && (
        <div className="money-actions story-actions">
          <button
            type="button"
            className="btn ghost"
            data-testid="story-marks"
            onClick={() => setMarksOpen(true)}
          >
            {t('story.action.more')}
          </button>
        </div>
      )}
      {canEdit && (story || marksOpen) && (
        <div className="money-actions story-actions">
          {!hasKind('refund') && debit && !story?.expectations.some((e) => e.kind === 'refund') && (
            <button
              type="button"
              className="btn"
              data-testid="story-cancelled"
              disabled={act.isPending}
              onClick={() => act.mutate(() => api.expect(txId, { kind: 'refund' }))}
            >
              {t('story.action.cancelled')}
            </button>
          )}
          {hasKind('refund') && (
            <button
              type="button"
              className="btn ghost"
              disabled={act.isPending}
              onClick={() => act.mutate(() => api.clearExpectation(txId, 'refund'))}
            >
              {t('story.action.clearRefund')}
            </button>
          )}
          {!hasKind('owed') && !owedOpen && (
            <button
              type="button"
              className="btn"
              data-testid="story-owed"
              onClick={() => setOwedOpen(true)}
            >
              {t('story.action.owed')}
            </button>
          )}
          {hasKind('owed') && (
            <button
              type="button"
              className="btn ghost"
              disabled={act.isPending}
              onClick={() => act.mutate(() => api.clearExpectation(txId, 'owed'))}
            >
              {t('story.action.clearOwed')}
            </button>
          )}
          {/* A story that closed by itself has nothing to close; one closed by hand can reopen. */}
          {story && (open || story.closed_by_hand) && (
            <button
              type="button"
              className="btn ghost"
              data-testid="story-close"
              disabled={act.isPending}
              onClick={() => act.mutate(() => api.close(txId, !story.closed_by_hand))}
            >
              {story.closed_by_hand ? t('story.action.reopen') : t('story.action.close')}
            </button>
          )}
        </div>
      )}
      {owedOpen && (
        <form
          className="story-form"
          data-testid="story-owed-form"
          onSubmit={(e) => {
            e.preventDefault()
            act.mutate(() =>
              api.expect(txId, {
                kind: 'owed',
                amount: owedAmount.trim(),
                counterparty: owedWho.trim(),
              }),
            )
          }}
        >
          <label className="xsmall">
            {t('story.action.owedAmount')}
            <input
              className="fld num"
              inputMode="decimal"
              required
              pattern="[0-9]{1,10}([.,][0-9]{1,2})?"
              value={owedAmount}
              data-testid="story-owed-amount"
              onChange={(e) => setOwedAmount(e.target.value)}
            />
          </label>
          <label className="xsmall">
            {t('story.action.owedWho')}
            <input
              className="fld"
              maxLength={200}
              value={owedWho}
              data-testid="story-owed-who"
              onChange={(e) => setOwedWho(e.target.value)}
            />
          </label>
          <button type="submit" className="btn pri" disabled={act.isPending}>
            {t('story.action.owedSave')}
          </button>
          <button type="button" className="btn" onClick={() => setOwedOpen(false)}>
            {t('story.action.cancel')}
          </button>
        </form>
      )}
      {canEdit && candidates.length > 0 && (
        <>
          <div className="muted xsmall story-candidates-title">{t('story.candidates')}</div>
          <ul className="money-rows" data-testid="story-candidates">
            {candidates.map((c) => (
              <li key={c.tx.id} data-testid="story-candidate">
                <div className="grow">
                  <div className="small">{c.tx.name || c.tx.account_name}</div>
                  <div className="muted xsmall num">
                    {fmt.date(c.tx.booking_date)} · {t(`story.candidate.${c.role}`)}
                  </div>
                </div>
                <Amount amount={c.tx.amount.amount} currency={c.tx.amount.currency} />
                <button
                  type="button"
                  className="btn"
                  data-testid="story-add"
                  disabled={act.isPending}
                  onClick={() => act.mutate(() => api.link(c.from_id, c.to_id, c.role))}
                >
                  {t('story.add')}
                </button>
              </li>
            ))}
          </ul>
        </>
      )}
      {act.isError && (
        <div className="notice error" role="alert">
          {t('story.failed', { reason: errorText(act.error) })}
        </div>
      )}
    </section>
  )
}
