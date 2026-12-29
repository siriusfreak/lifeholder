import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import {
  type Pool,
  type PoolCandidate,
  PoolDirection,
  type PoolEntry,
  PoolEntryKind,
  PoolEntrySource,
  type PoolMember,
  PoolShareKind,
} from '../../../gen/lifeholder/subscriptions/v1/pools_pb.ts'
import type { Subscription } from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Avatar } from '../../../ui/kit/Avatar.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { StatusChip, type StatusTone } from '../../../ui/kit/Chip.tsx'
import { useConfirm } from '../../../ui/kit/Dialog.tsx'
import { Select } from '../../../ui/kit/Select.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { PoolMembersForm } from '../forms/PoolMembersForm.tsx'
import { PoolPaymentForm } from '../forms/PoolPaymentForm.tsx'
import { messages } from '../i18n.ts'
import type { T } from '../parts.tsx'
import { moneyOf, num, PoolService, useInvalidateSubs } from '../queries.ts'
import s from './drawer.module.css'

// «Участники» (складчина): the owner shares a subscription with people outside the app. The server
// splits each charge between the owner and the participants active that day, matches their
// transfers to the owner's accounts and sums up who owes what; here the owner sets the
// participants up, records cash and assigns transfers by hand.
export function PoolTab({ t, s: x }: { t: T; s: Subscription }) {
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const q = useQuery(PoolService.method.getSubscriptionPool, { id: x.id, lang: locale })
  const [form, setForm] = useState<'members' | 'payment' | null>(null)
  const [finding, setFinding] = useState(false)
  if (q.isPending) return <p className={s.muted}>{t('dr.loading')}</p>
  const pool = q.data?.pool
  const members = pool?.members ?? []
  return (
    <div className={s.tab} data-testid="subs-pool">
      {q.isError && (
        <div className="notice error" role="alert">
          {errorText(q.error)}
        </div>
      )}
      {pool && members.length === 0 && (
        <>
          <p className={s.muted}>{t('pool.none')}</p>
          {x.editable && (
            <Button
              size="sm"
              icon={<Icon name="plus" size={16} />}
              data-testid="subs-pool-setup"
              onPress={() => setForm('members')}
            >
              {t('pool.setup')}
            </Button>
          )}
        </>
      )}
      {pool && members.length > 0 && <PoolSummary t={t} pool={pool} />}
      {pool?.editable && members.length > 0 && (
        <div className={s.actions}>
          <Button size="sm" data-testid="subs-pool-edit" onPress={() => setForm('members')}>
            {t('pool.edit')}
          </Button>
          <Button
            size="sm"
            icon={<Icon name="plus" size={16} />}
            data-testid="subs-pool-pay"
            onPress={() => setForm('payment')}
          >
            {t('pool.pay')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            data-testid="subs-pool-find"
            onPress={() => setFinding((v) => !v)}
          >
            {t('pool.find')}
          </Button>
        </div>
      )}
      {pool && finding && <Candidates t={t} pool={pool} onDone={() => setFinding(false)} />}
      {pool && members.length > 0 && <PoolHistory t={t} pool={pool} />}
      {pool && (
        <>
          <PoolMembersForm open={form === 'members'} pool={pool} onClose={() => setForm(null)} />
          <PoolPaymentForm open={form === 'payment'} pool={pool} onClose={() => setForm(null)} />
        </>
      )}
    </div>
  )
}

export function memberName(t: T, pool: Pool, m: PoolMember): string {
  if (m.isOwner) return pool.isMine ? t('pool.me') : m.name.trim() || t('pool.owner')
  return m.name
}

function nameOf(t: T, pool: Pool, id: string | undefined): string {
  const m = pool.members.find((x) => (id ? x.id === id : x.isOwner))
  return m ? memberName(t, pool, m) : '—'
}

function shareLabel(t: T, m: PoolMember, money: (a: string) => string): string {
  if (m.shareKind === PoolShareKind.PERCENT)
    return t('pool.share.percent', { pct: Number(m.shareValue) })
  if (m.shareKind === PoolShareKind.FIXED)
    return t('pool.share.fixed', { amount: money(m.shareValue ?? '0') })
  return t('pool.share.equal')
}

// A member's state: owes, paid ahead, settled; the owner pays the provider.
export function memberState(
  t: T,
  m: PoolMember,
  money: (a: string) => string,
): { text: string; tone: StatusTone } {
  const owes = num(m.owes)
  if (m.isOwner) return { text: t('pool.ownerPays'), tone: 'neutral' }
  if (owes >= 0.01)
    return { text: t('pool.owes', { amount: money(m.owes?.amount ?? '0') }), tone: 'warn' }
  if (owes <= -0.01) {
    return {
      text:
        m.periodsAhead > 0
          ? t('pool.ahead', { amount: money(String(-owes)), n: m.periodsAhead })
          : t('pool.over', { amount: money(String(-owes)) }),
      tone: 'ok',
    }
  }
  return { text: t('pool.settled'), tone: 'ok' }
}

function PoolSummary({ t, pool }: { t: T; pool: Pool }) {
  const { fmt } = useLocale()
  const money = (a: string) => fmt.money(a, pool.currency)
  const owed = num(pool.owedToMe)
  return (
    <div data-testid="subs-pool-summary">
      <p className={s.poolTotal}>
        {t('pool.myCost', {
          mine: money(pool.myMonthly?.amount ?? '0'),
          total: money(pool.monthly?.amount ?? '0'),
        })}
        {owed > 0 && (
          <>
            {' · '}
            <strong data-testid="subs-pool-owed">
              {pool.isMine
                ? t('pool.owedToMe', { amount: money(pool.owedToMe?.amount ?? '0') })
                : t('pool.owedToOwner', { amount: money(pool.owedToMe?.amount ?? '0') })}
            </strong>
          </>
        )}
      </p>
      <ul className={s.shares}>
        {pool.members.map((m) => {
          const st = memberState(t, m, money)
          const lines = [
            t('pool.perPeriod', { amount: money(m.sharePerPeriod?.amount ?? '0') }),
            m.isOwner ? '' : shareLabel(t, m, money),
            m.isOwner
              ? ''
              : t('pool.duePaid', {
                  due: money(m.due?.amount ?? '0'),
                  paid: money(m.paid?.amount ?? '0'),
                }),
            m.paidUntil ? t('pool.paidUntil', { date: fmt.date(m.paidUntil) }) : '',
            m.lastPaidOn ? t('pool.lastPaid', { date: fmt.date(m.lastPaidOn) }) : '',
            m.leftOn ? t('pool.left', { date: fmt.date(m.leftOn) }) : '',
          ].filter(Boolean)
          return (
            <li key={m.id ?? 'owner'} className={s.share} data-testid="subs-pool-member">
              <Avatar name={memberName(t, pool, m)} tone={m.isOwner ? 'a' : 'b'} size="sm" />
              <span className={s.shareName}>
                <strong>{memberName(t, pool, m)}</strong>
                <small>{lines.join(' · ')}</small>
              </span>
              <StatusChip tone={st.tone}>{st.text}</StatusChip>
            </li>
          )
        })}
      </ul>
    </div>
  )
}

// The shares of a pooled subscription under its row in the list (obligations-subscriptions.html
// .shares): each member's share and state; the drawer's «Участники» has the rest.
export function PoolShares({ id }: { id: string }) {
  const t = useT(messages)
  const { fmt, locale } = useLocale()
  const q = useQuery(PoolService.method.getSubscriptionPool, { id, lang: locale })
  const pool = q.data?.pool
  if (!pool) return <p className={s.muted}>{t('dr.loading')}</p>
  const money = (a: string) => fmt.money(a, pool.currency)
  return (
    <div data-testid="subs-pool-shares">
      <ul className={s.sharesGrid}>
        {pool.members.map((m) => {
          const st = memberState(t, m, money)
          const share = moneyOf(m.sharePerPeriod, pool.currency)
          return (
            <li key={m.id ?? 'owner'} className={s.share}>
              <Avatar name={memberName(t, pool, m)} tone={m.isOwner ? 'a' : 'b'} size="sm" />
              <span className={s.shareName}>
                <strong>{memberName(t, pool, m)}</strong>
                <small>{st.text}</small>
              </span>
              <Amount value={share.amount} currency={share.currency} tone="none" />
            </li>
          )
        })}
      </ul>
      {num(pool.owedToMe) > 0 && (
        <p className={s.muted}>
          {t('pool.owedToMe', { amount: money(pool.owedToMe?.amount ?? '0') })}
        </p>
      )}
    </div>
  )
}

function PoolHistory({ t, pool }: { t: T; pool: Pool }) {
  const { confirm, dialog } = useConfirm()
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const [all, setAll] = useState(false)
  const remove = useMutation(PoolService.method.deleteSubscriptionPoolPayment, {
    onSettled: () => void invalidate(),
  })
  const money = (a: string) => fmt.money(a, pool.currency)
  const shown = all ? pool.history : pool.history.slice(0, 12)
  const text = (e: PoolEntry): string => {
    const amount = money(e.amount?.amount ?? '0')
    if (e.kind === PoolEntryKind.CHARGE) {
      const parts = e.parts
        .map((p) => `${nameOf(t, pool, p.memberId)} ${money(p.amount?.amount ?? '0')}`)
        .join(', ')
      return t('pool.h.charge', { amount, who: nameOf(t, pool, e.memberId), parts })
    }
    const who = nameOf(t, pool, e.memberId)
    if (e.source === PoolEntrySource.CASH) {
      return e.direction === PoolDirection.OUT
        ? t('pool.h.cashOut', { who, amount })
        : t('pool.h.cashIn', { who, amount })
    }
    return t('pool.h.bank', {
      who,
      amount,
      from: e.bookingName ?? '—',
      how: e.manual ? t('pool.h.manual') : t('pool.h.auto'),
    })
  }
  return (
    <section className={s.sec} aria-label={t('pool.history')}>
      <h3 className={s.secTitle}>{t('pool.history')}</h3>
      {pool.history.length === 0 ? (
        <p className={s.muted}>{t('pool.historyNone')}</p>
      ) : (
        <ul className={s.plainList}>
          {shown.map((e) => (
            <li
              key={`${e.kind}-${e.id}`}
              className={s.line}
              data-testid="subs-pool-entry"
              data-kind={e.kind === PoolEntryKind.CHARGE ? 'charge' : 'payment'}
            >
              <span className={s.mono}>{fmt.date(e.date)}</span>
              <span className={s.grow}>
                {text(e)}
                {e.note ? <span className={s.muted}> · {e.note}</span> : null}
              </span>
              {pool.editable && e.paymentId && (
                <Button
                  size="sm"
                  variant="ghost"
                  data-testid="subs-pool-entry-remove"
                  isDisabled={remove.isPending}
                  onPress={() => {
                    const paymentId = e.paymentId
                    if (!paymentId) return
                    const req = { id: pool.subscriptionId, paymentId }
                    // A bank booking is only unassigned (it can be assigned again); a cash entry is
                    // gone once deleted.
                    if (e.source === PoolEntrySource.BANK) {
                      remove.mutate(req)
                      return
                    }
                    void confirm({
                      title: t('pool.confirmRemove', {
                        amount: money(e.amount?.amount ?? '0'),
                        date: fmt.date(e.date),
                      }),
                      confirmLabel: t('pool.remove'),
                      icon: <Icon name="trash" />,
                      onConfirm: () => remove.mutateAsync(req),
                    })
                  }}
                >
                  {e.source === PoolEntrySource.BANK ? t('pool.unassign') : t('pool.remove')}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {dialog}
      {pool.history.length > shown.length && (
        <Button size="sm" variant="ghost" onPress={() => setAll(true)}>
          {t('pool.historyMore', { n: pool.history.length - shown.length })}
        </Button>
      )}
      {remove.isError && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(remove.error) })}
        </div>
      )}
    </section>
  )
}

function Candidates({ t, pool, onDone }: { t: T; pool: Pool; onDone: () => void }) {
  const errorText = useDescribeError()
  const [all, setAll] = useState(false)
  const q = useQuery(PoolService.method.listSubscriptionPoolCandidates, {
    id: pool.subscriptionId,
    all,
  })
  const items = q.data?.items ?? []
  return (
    <section className={s.sec} aria-label={t('pool.find')} data-testid="subs-pool-candidates">
      <p className={s.muted}>{t('pool.c.hint')}</p>
      <Checkbox isSelected={all} onChange={setAll} data-testid="subs-pool-c-all">
        {t('pool.c.all')}
      </Checkbox>
      {q.isPending ? (
        <p className={s.muted}>{t('dr.loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {errorText(q.error)}
        </div>
      ) : items.length === 0 ? (
        <p className={s.muted}>{t('pool.c.none')}</p>
      ) : (
        <ul className={s.plainList}>
          {items.map((c) => (
            <CandidateRow key={c.transactionId} t={t} pool={pool} c={c} />
          ))}
        </ul>
      )}
      <Button size="sm" variant="ghost" onPress={onDone}>
        {t('pool.c.close')}
      </Button>
    </section>
  )
}

function CandidateRow({ t, pool, c }: { t: T; pool: Pool; c: PoolCandidate }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const others = pool.members.filter((m) => !m.isOwner && m.id)
  const [member, setMember] = useState<string | null>(c.memberId ?? others[0]?.id ?? null)
  const assign = useMutation(PoolService.method.assignSubscriptionPoolCredit, {
    onSettled: () => void invalidate(),
  })
  const amount = moneyOf(c.amount, c.currency)
  return (
    <li className={s.candidate} data-testid="subs-pool-candidate">
      <div className={s.line}>
        <strong className={s.grow}>{c.name || '—'}</strong>
        <Amount value={amount.amount} currency={amount.currency} tone="none" />
        {c.ambiguous && <StatusChip tone="warn">{t('pool.c.ambiguous')}</StatusChip>}
        {c.rejected && <StatusChip tone="neutral">{t('pool.c.rejected')}</StatusChip>}
      </div>
      <div className={s.muted}>
        {fmt.date(c.date)}
        {c.purpose ? ` · ${c.purpose}` : ''}
        {c.accountName ? ` · ${c.accountName}` : ''}
      </div>
      <div className={s.actions}>
        <Select
          aria-label={t('pool.p.member')}
          value={member}
          onChange={setMember}
          options={others.map((m) => ({ id: m.id ?? '', label: m.name }))}
        />
        <Button
          size="sm"
          data-testid="subs-pool-assign"
          isDisabled={assign.isPending || !member}
          onPress={() =>
            member &&
            assign.mutate({
              id: pool.subscriptionId,
              transactionId: c.transactionId,
              memberId: member,
            })
          }
        >
          {t('pool.c.assign')}
        </Button>
        {!c.rejected && (c.ambiguous || c.memberId) && (
          <Button
            size="sm"
            variant="ghost"
            data-testid="subs-pool-reject"
            isDisabled={assign.isPending}
            onPress={() =>
              assign.mutate({ id: pool.subscriptionId, transactionId: c.transactionId })
            }
          >
            {t('pool.c.reject')}
          </Button>
        )}
      </div>
      {assign.isError && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(assign.error) })}
        </div>
      )}
    </li>
  )
}
