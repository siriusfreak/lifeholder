import { timestampDate } from '@bufbuild/protobuf/wkt'
import { skipToken, useMutation, useQuery } from '@connectrpc/connect-query'
import { useId, useMemo, useState } from 'react'
import { isErrorReason } from '../../api/rpcErrors.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { PlanHeader } from '../../components/plan/PlanHeader.tsx'
import type {
  Booking,
  Entry,
  GetSettleResponse,
  Month,
  SharedAccount,
} from '../../gen/lifeholder/settle/v1/settle_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { intlLocale } from '../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { MonthPicker } from '../../ui/kit/DatePicker.tsx'
import { ConfirmDialog } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import { AdjustmentForm, SplitForm } from './forms.tsx'
import { messages } from './i18n.ts'
import {
  type AccountModeName,
  accountModeName,
  accountModeOf,
  amt,
  currentMonth,
  EntryKind,
  EntrySource,
  monthStart,
  num,
  OVERRIDES,
  type OverrideName,
  overrideName,
  overrideOf,
  pctText,
  reasonName,
  roleName,
  SettleService,
  useCategories,
  useInvalidateSettle,
  useNames,
} from './queries.ts'
import s from './settle.module.css'

export type T = TFunction<MessageKey<typeof messages>>
export type Names = (id: string | undefined) => string

// The entry open in its drawer (?entry=<id>) and the forms (?edit=split, ?add=adjustment).
const schema = {
  entry: param.string({ max: 64 }),
  edit: param.optionalOneOf(['split'] as const),
  add: param.optionalOneOf(['adjustment'] as const),
}

// «План и капитал → Расчёты между нами» (PLAN §2.2, §3 stage 5) on lifeholder.settle.v1: who owes
// whom and the settle-up to do first, the figures (balance, shares, since when, threshold), the
// transfers and adjustments as a list whose rows open a drawer, the months, and the caller's own
// bookings of a month with how each counts; how the household splits and the shared accounts are
// beside them. The split is changed in a FormDrawer («Как делим»), an adjustment added in another.
// The other member sees per-category monthly totals only, never a booking or an income. A household
// of three or more settles N-way (ADR 0008 §5): each member's net balance, the plan of transfers
// that settles them all (the caller's due ones are the settle-up to do), a fixed split of every
// member's share. A household of one gets settle_needs_two_adults: the page then says so instead of
// the figures.
export function SettlePage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const q = useQuery(SettleService.method.getSettle, {})
  const two = (q.data?.members.length ?? 0) > 1
  const gated = q.isError && isErrorReason(q.error, 'settle_needs_two_adults')
  return (
    <div className={s.page} data-testid="settle-page">
      <PlanHeader>
        <HelpPopover title={t('page.help')} testId="settle-help">
          {t('page.lead')}
        </HelpPopover>
        {q.data && (
          <Button
            icon={<Icon name="sliders" size={16} />}
            onPress={() => set({ edit: 'split' })}
            data-testid="settle-edit-split"
          >
            {t('split.edit')}
          </Button>
        )}
        {two && (
          <Button
            variant="pri"
            icon={<Icon name="plus" size={16} />}
            onPress={() => set({ add: 'adjustment' })}
            data-testid="settle-add"
          >
            {t('entries.add')}
          </Button>
        )}
      </PlanHeader>
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : gated ? (
        <div data-testid="settle-gate">
          <EmptyState title={t('gate.title')} message={t('gate.message')} />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <Loaded
          t={t}
          o={q.data}
          openId={p.entry || null}
          onOpen={(id) => set({ entry: id })}
          onSplit={() => set({ edit: 'split' })}
        />
      )}
      {q.data && (
        <>
          <EntryDrawerHost
            t={t}
            o={q.data}
            id={p.entry || null}
            onMove={(id) => set({ entry: id })}
            onClose={() => set({ entry: '' })}
          />
          <SplitForm
            t={t}
            o={q.data}
            open={p.edit === 'split'}
            onClose={() => set({ edit: undefined })}
          />
          <AdjustmentForm
            t={t}
            o={q.data}
            open={p.add === 'adjustment'}
            onClose={() => set({ add: undefined })}
          />
        </>
      )}
    </div>
  )
}

function Loaded({
  t,
  o,
  openId,
  onOpen,
  onSplit,
}: {
  t: T
  o: GetSettleResponse
  openId: string | null
  onOpen: (id: string) => void
  onSplit: () => void
}) {
  const names = useNames(o.members, t('you'), t('partner'))
  return (
    <RecordTracker
      testId="settle-tracker"
      actions={<SettleUp t={t} o={o} names={names} onSplit={onSplit} />}
      kpis={<Kpis t={t} o={o} names={names} />}
      list={
        <>
          <Entries t={t} o={o} names={names} openId={openId} onOpen={onOpen} />
          <Months t={t} o={o} names={names} />
          <MyBookings t={t} />
        </>
      }
      aside={
        <div className={s.aside}>
          {isNway(o) && <Plan t={t} o={o} names={names} />}
          <Split t={t} o={o} names={names} onEdit={onSplit} />
          <Accounts t={t} o={o} names={names} />
        </div>
      }
    />
  )
}

// isNway: a household of three or more, which settles by the transfer plan instead of one balance.
export const isNway = (o: GetSettleResponse): boolean => o.members.length > 2

// abs drops the sign of an amount string.
const abs = (v: string): string => v.replace(/^-/, '')

// «Что сделать»: the settle-up (transfer to the creditor, or a deposit into the joint account; a
// payment outside the bank is marked here), and the split to check before reminders start. Its head
// runs the caller's check and says when it last ran.
function SettleUp({
  t,
  o,
  names,
  onSplit,
}: {
  t: T
  o: GetSettleResponse
  names: Names
  onSplit: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSettle()
  const check = useMutation(SettleService.method.checkSettle)
  const mark = useMutation(SettleService.method.createSettleEntry)
  const [note, setNote] = useState<string | null>(null)
  const me = o.members.find((m) => m.me)
  const p = o.proposal
  const items: ActionItem[] = []
  if (p) {
    const mine = p.debtorId === me?.id
    items.push({
      id: 'proposal',
      chip: { label: t('proposal.chip'), tone: mine ? 'warn' : 'info' },
      text: (
        <span data-testid="settle-proposal">
          {mine
            ? t('proposal.transfer', {
                amount: fmt.money(amt(p.amount)),
                name: names(p.creditorId),
              })
            : t('balance.owesYou', { name: names(p.debtorId), amount: fmt.money(amt(p.amount)) })}
          {mine && p.jointAmount && p.jointAccountName && (
            <span className={s.muted} data-testid="settle-joint">
              {' '}
              {t('proposal.joint', {
                amount: fmt.money(amt(p.jointAmount)),
                account: p.jointAccountName,
              })}
            </span>
          )}
        </span>
      ),
      amount: <Amount value={amt(p.amount)} tone="none" />,
      action: {
        label: t('proposal.mark'),
        isDisabled: mark.isPending,
        onPress: () =>
          mark.mutate(
            {
              kind: EntryKind.TRANSFER,
              payerId: p.debtorId,
              payeeId: p.creditorId,
              amount: amt(p.amount),
              day: todayLocalIso(),
            },
            {
              onSuccess: async () => {
                setNote(t('proposal.marked'))
                await invalidate()
              },
              onError: (e) => setNote(t('failed', { reason: errorText(e) })),
            },
          ),
      },
    })
  }
  // N-way: the plan's due transfers the caller pays or receives, each marked paid on its own.
  for (const x of isNway(o) ? o.transfers : []) {
    if (!x.due || (x.payerId !== me?.id && x.payeeId !== me?.id)) continue
    const mine = x.payerId === me?.id
    items.push({
      id: `transfer-${x.payerId}-${x.payeeId}`,
      chip: { label: t('proposal.chip'), tone: mine ? 'warn' : 'info' },
      text: (
        <span data-testid="settle-transfer">
          {mine
            ? t('proposal.transfer', { amount: fmt.money(amt(x.amount)), name: names(x.payeeId) })
            : t('balance.owesYou', { name: names(x.payerId), amount: fmt.money(amt(x.amount)) })}
        </span>
      ),
      amount: <Amount value={amt(x.amount)} tone="none" />,
      action: {
        label: t('proposal.mark'),
        isDisabled: mark.isPending,
        onPress: () =>
          mark.mutate(
            {
              kind: EntryKind.TRANSFER,
              payerId: x.payerId,
              payeeId: x.payeeId,
              amount: amt(x.amount),
              day: todayLocalIso(),
            },
            {
              onSuccess: async () => {
                setNote(t('proposal.marked'))
                await invalidate()
              },
              onError: (e) => setNote(t('failed', { reason: errorText(e) })),
            },
          ),
      },
    })
  }
  if (!o.settings?.configured && o.members.length > 1) {
    items.push({
      id: 'unconfigured',
      chip: { label: t('split.chip'), tone: 'info' },
      text: <span data-testid="settle-unconfigured">{t('split.unconfigured')}</span>,
      action: { label: t('split.edit'), onPress: onSplit },
    })
  }
  return (
    <div className={s.col}>
      <ActionStrip
        title={t('actions.title')}
        items={items}
        stamp={
          me?.checkedAt
            ? t('check.at', { date: fmt.dateTime(timestampDate(me.checkedAt)) })
            : undefined
        }
        onCheck={() =>
          check.mutate(
            {},
            {
              onSuccess: () => setNote(t('check.queued')),
              onError: (e) => setNote(t('failed', { reason: errorText(e) })),
            },
          )
        }
        checking={check.isPending}
        checkLabel={t('check.now')}
        testId="settle-actions"
      />
      {note && (
        <p className={s.muted} role="status">
          {note}
        </p>
      )}
    </div>
  )
}

// Баланс · Доли · Считаем с · Порог.
function Kpis({ t, o, names }: { t: T; o: GetSettleResponse; names: Names }) {
  const { fmt } = useLocale()
  const me = o.members.find((m) => m.me)
  const b = o.balance
  const single = reasonName(o.shareReason) === 'single'
  const nway = isNway(o)
  const myNet = num(me?.net)
  let headline: string
  if (single) headline = t('balance.single')
  else if (!b || b.settled) headline = t('balance.settled')
  else if (nway)
    headline =
      myNet < 0
        ? t('balance.youOweTotal', { amount: fmt.money(abs(amt(me?.net))) })
        : myNet > 0
          ? t('balance.owedTotal', { amount: fmt.money(amt(me?.net)) })
          : t('balance.youSquare')
  else if (b.debtorId === me?.id)
    headline = t('balance.youOwe', { name: names(b.creditorId), amount: fmt.money(amt(b.amount)) })
  else
    headline = t('balance.owesYou', { name: names(b.debtorId), amount: fmt.money(amt(b.amount)) })
  const owe = b && !b.settled && (nway ? myNet < 0 : b.debtorId === me?.id)
  const shown = nway ? abs(amt(me?.net)) : amt(b?.amount)
  const st = o.settings
  const items: Kpi[] = [
    {
      id: 'balance',
      label: t('balance.title'),
      value: <Amount value={b && !b.settled ? shown : '0'} tone="none" />,
      sub: (
        <span data-testid="settle-headline" data-settled={!b || b.settled ? '' : undefined}>
          {headline}
        </span>
      ),
      ...(owe ? { tone: 'warn' as const } : b?.settled ? { tone: 'positive' as const } : {}),
    },
    {
      id: 'shares',
      label: t('kpi.shares'),
      value: (
        <span className={s.shares} data-testid="settle-shares">
          {o.members.map((m) => (
            <span key={m.id}>
              {t('split.share', { name: names(m.id), pct: pctText(m.sharePct) })}
            </span>
          ))}
        </span>
      ),
      sub: t(`split.${modeNameOfReason(o)}`),
    },
    {
      id: 'since',
      label: t('kpi.since'),
      value: st ? fmt.date(st.effectiveStartMonth) : '—',
    },
    {
      id: 'threshold',
      label: t('kpi.threshold'),
      value: <Amount value={amt(st?.threshold)} tone="none" />,
    },
  ]
  return (
    <div data-testid="settle-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

function modeNameOfReason(o: GetSettleResponse): 'equal' | 'fixed' | 'income' {
  const r = reasonName(o.shareReason)
  return r === 'income' || r === 'income_missing' ? 'income' : r === 'fixed' ? 'fixed' : 'equal'
}

function entryTitle(t: T, e: Entry, names: Names): string {
  return e.kind === EntryKind.TRANSFER
    ? t('entries.transfer', { payer: names(e.payerId), payee: names(e.payeeId) })
    : names(e.payerId) === t('you')
      ? t('entries.adjustmentYou')
      : t('entries.adjustment', { payer: names(e.payerId) })
}

// «Переводы и поправки»: the transfers the bank feed found and the entries made by hand; one that
// does not count (the other member's copy of the same transfer, or voided) is dimmed.
function Entries({
  t,
  o,
  names,
  openId,
  onOpen,
}: {
  t: T
  o: GetSettleResponse
  names: Names
  openId: string | null
  onOpen: (id: string) => void
}) {
  const { fmt } = useLocale()
  return (
    <RecordList<Entry>
      label={t('entries.title')}
      testId="settle-entries"
      rowTestId="settle-entry"
      rows={o.entries}
      rowKey={(e) => e.id}
      rowName={(e) => entryTitle(t, e, names)}
      titleLabel={t('entries.title')}
      title={(e) => (
        <span className={s.title}>
          {entryTitle(t, e, names)}
          <Chip>{e.source === EntrySource.BANK ? t('entries.bank') : t('entries.manual')}</Chip>
          {e.voided ? (
            <Chip tone="warn">{t('entries.voidedChip')}</Chip>
          ) : (
            !e.counted && <Chip>{t('entries.duplicateChip')}</Chip>
          )}
        </span>
      )}
      sub={(e) => (
        <span>
          {fmt.date(e.day)}
          {e.note ? ` · ${e.note}` : ''}
        </span>
      )}
      columns={[
        {
          id: 'amount',
          label: t('entries.amount'),
          align: 'end',
          width: 'md',
          render: (e) => <Amount value={amt(e.amount)} tone="none" />,
        },
      ]}
      tone={(e) => (e.counted ? undefined : 'dim')}
      openId={openId}
      onOpen={onOpen}
      {...(o.entries.length === 0
        ? {
            status: <EmptyState title={t('entries.title')} message={t('entries.empty')} inline />,
          }
        : {})}
    />
  )
}

function EntryDrawerHost({
  t,
  o,
  id,
  onMove,
  onClose,
}: {
  t: T
  o: GetSettleResponse
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
}) {
  const names = useNames(o.members, t('you'), t('partner'))
  return <EntryDrawer t={t} o={o} names={names} id={id} onMove={onMove} onClose={onClose} />
}

// One transfer or adjustment (?entry=<id>): who paid whom, when, from where, whether it counts;
// an own one that still counts can be removed after a question. J/K move through the list.
function EntryDrawer({
  t,
  o,
  names,
  id,
  onMove,
  onClose,
}: {
  t: T
  o: GetSettleResponse
  names: Names
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSettle()
  const remove = useMutation(SettleService.method.deleteSettleEntry)
  const [asking, setAsking] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const ids = o.entries.map((e) => e.id)
  const index = id ? ids.indexOf(id) : -1
  const e = index >= 0 ? o.entries[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  return (
    <>
      <RecordDrawer
        open={id !== null && e !== undefined}
        onClose={onClose}
        kind={t('entries.kind')}
        icon="split"
        testId="settle-entry-drawer"
        title={e ? entryTitle(t, e, names) : undefined}
        amount={e ? <Amount value={amt(e.amount)} size="xl" tone="none" /> : undefined}
        meta={
          e ? (
            <span className={s.title}>
              {fmt.date(e.day)}
              <Chip>{e.source === EntrySource.BANK ? t('entries.bank') : t('entries.manual')}</Chip>
            </span>
          ) : undefined
        }
        nav={{
          onPrev: prev ? () => onMove(prev) : undefined,
          onNext: next ? () => onMove(next) : undefined,
          index,
          total: ids.length,
        }}
        tabs={
          e
            ? [
                {
                  id: 'details',
                  label: t('entries.details'),
                  render: () => (
                    <div className={s.col}>
                      {e.note && <p className={s.text}>{e.note}</p>}
                      <p className={s.muted}>
                        {e.voided
                          ? t('entries.voided')
                          : e.counted
                            ? t('entries.counts')
                            : t('entries.duplicate')}
                      </p>
                      {error && (
                        <p className={s.error} role="alert">
                          {error}
                        </p>
                      )}
                    </div>
                  ),
                },
              ]
            : []
        }
        footer={
          e?.mine && !e.voided ? (
            <Button
              variant="danger"
              icon={<Icon name="trash" size={16} />}
              onPress={() => setAsking(true)}
              data-testid="settle-entry-remove"
            >
              {t('remove')}
            </Button>
          ) : undefined
        }
      />
      {e && (
        <ConfirmDialog
          isOpen={asking}
          onOpenChange={setAsking}
          title={t('entries.confirmRemove', {
            amount: fmt.money(amt(e.amount)),
            date: fmt.date(e.day),
          })}
          {...(e.source === EntrySource.BANK ? { message: t('entries.confirmRemoveBank') } : {})}
          confirmLabel={t('remove')}
          icon={<Icon name="trash" />}
          onConfirm={async () => {
            try {
              await remove.mutateAsync({ id: e.id })
              await invalidate()
              setError(null)
              onClose()
            } catch (err) {
              setError(t('failed', { reason: errorText(err) }))
            }
          }}
        />
      )}
    </>
  )
}

function monthLabel(value: string, locale: string): string {
  const [y, m] = value.split('-').map(Number)
  return new Intl.DateTimeFormat(intlLocale(locale), {
    month: 'long',
    year: 'numeric',
  }).format(new Date(y ?? 2000, (m ?? 1) - 1, 1))
}

// «По месяцам»: each month's shared costs, what each member paid against their share, and (opened)
// the per-category totals — the only detail the other member ever sees.
function Months({ t, o, names }: { t: T; o: GetSettleResponse; names: Names }) {
  const { fmt, locale } = useLocale()
  const id = useId()
  const cats = useCategories()
  return (
    <section className={s.card} aria-labelledby={id} data-testid="settle-months">
      <h2 id={id} className={s.h}>
        {t('months.title')}
      </h2>
      {o.months.length === 0 ? (
        <p className={s.muted}>
          {t('months.empty', { date: fmt.date(o.settings?.effectiveStartMonth ?? '') })}
        </p>
      ) : (
        <ul className={s.rows}>
          {o.months.map((m: Month) => (
            <li key={m.month}>
              <details className={s.month} data-testid="settle-month">
                <summary className={s.monthHead}>
                  <span className={s.monthName}>{monthLabel(m.month, locale)}</span>
                  <span className={s.muted}>
                    {t('months.total', { amount: fmt.money(amt(m.total)) })}
                  </span>
                </summary>
                <ul className={s.rows}>
                  {m.members.map((x) => (
                    <li key={x.memberId} className={s.row}>
                      <span className={s.colTight}>
                        <strong>{names(x.memberId)}</strong>
                        <span className={s.muted}>
                          {t('months.paid', { amount: fmt.money(amt(x.paid)) })}
                          {num(x.deposits) !== 0 &&
                            ` (${t('months.deposits', { amount: fmt.money(amt(x.deposits)) })})`}
                          {' · '}
                          {t('months.share', { amount: fmt.money(amt(x.share)) })}
                        </span>
                      </span>
                      <Amount value={amt(x.delta)} sign="always" />
                    </li>
                  ))}
                </ul>
                {m.categories.length > 0 && (
                  <table className={s.table}>
                    <caption className={s.caption}>{t('months.categories')}</caption>
                    <tbody>
                      {m.categories.map((c) => (
                        <tr key={`${c.memberId}-${c.categoryKey}`}>
                          <td>{cats.name(c.categoryKey)}</td>
                          <td className={s.mutedCell}>{names(c.memberId)}</td>
                          <td className={s.r}>
                            <Amount value={amt(c.amount)} tone="none" />
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </details>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

// «Мои покупки за месяц»: the caller's own bookings of a month and how each counts; any one can be
// counted or left out by hand. Loaded only while open: the caller's private detail, rarely needed.
function MyBookings({ t }: { t: T }) {
  const { fmt } = useLocale()
  const id = useId()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSettle()
  const cats = useCategories()
  const [month, setMonth] = useState(currentMonth())
  const [open, setOpen] = useState(false)
  const list = useQuery(SettleService.method.listSettleBookings, open ? { month } : skipToken)
  const set = useMutation(SettleService.method.setSettleOverride)
  const [status, setStatus] = useState<string | null>(null)
  const options = useMemo(() => OVERRIDES.map((k) => ({ id: k, label: t(`mine.${k}`) })), [t])
  return (
    <details
      className={s.card}
      data-testid="settle-mine"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className={s.h} id={id}>
        {t('mine.title')}
      </summary>
      <p className={s.muted}>{t('mine.lead')}</p>
      <div className={s.picker}>
        <MonthPicker
          label={t('mine.month')}
          value={month.slice(0, 7)}
          max={currentMonth().slice(0, 7)}
          onChange={(v) => v && setMonth(monthStart(v))}
        />
      </div>
      {!open ? null : list.isPending ? (
        <Skeleton rows={3} label={t('loading')} />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : list.data.items.length === 0 ? (
        <p className={s.muted}>{t('mine.empty')}</p>
      ) : (
        <ul className={s.rows}>
          {list.data.items.map((b: Booking) => (
            <li key={b.id} className={s.booking} data-testid="settle-booking">
              <span className={s.colTight}>
                <span className={s.ellipsis}>{b.name || b.accountName}</span>
                <span className={s.muted}>
                  {fmt.date(b.day)} · {cats.name(b.categoryKey)} ·{' '}
                  <span data-role={roleName(b.role)}>{t(`role.${roleName(b.role)}`)}</span>
                  {b.counted && roleName(b.role) === 'cost'
                    ? ` · ${fmt.money(amt(b.counted))}`
                    : ''}
                </span>
              </span>
              <Amount value={amt(b.amount)} />
              <div className={s.override} data-testid="settle-override">
                <Select<OverrideName>
                  aria-label={t('mine.override')}
                  options={options}
                  value={overrideName(b.override)}
                  onChange={(v) =>
                    v &&
                    set.mutate(
                      { id: b.id, mode: overrideOf(v) },
                      {
                        onSuccess: () => void invalidate(),
                        onError: (e) => setStatus(t('failed', { reason: errorText(e) })),
                      },
                    )
                  }
                />
              </div>
            </li>
          ))}
        </ul>
      )}
      {status && (
        <p className={s.muted} role="status">
          {status}
        </p>
      )}
    </details>
  )
}

// «Кто кому переводит» (N-way): every member's net balance and the transfers that settle them all,
// at most one fewer than the members; a transfer below the threshold is listed but not yet proposed.
function Plan({ t, o, names }: { t: T; o: GetSettleResponse; names: Names }) {
  const { fmt } = useLocale()
  const id = useId()
  return (
    <section className={s.card} aria-labelledby={id} data-testid="settle-plan">
      <h2 id={id} className={s.h}>
        {t('plan.title')}
      </h2>
      <ul className={s.rows}>
        {o.members.map((m) => (
          <li key={m.id} className={s.row} data-testid="settle-net">
            <span>{names(m.id)}</span>
            <Amount value={amt(m.net)} sign="always" />
          </li>
        ))}
      </ul>
      {o.transfers.length === 0 ? (
        <p className={s.muted}>{t('balance.settled')}</p>
      ) : (
        <ul className={s.rows}>
          {o.transfers.map((x) => (
            <li
              key={`${x.payerId}-${x.payeeId}`}
              className={s.row}
              data-testid="settle-plan-transfer"
            >
              <span className={s.colTight}>
                <span>
                  {t('entries.transfer', { payer: names(x.payerId), payee: names(x.payeeId) })}
                </span>
                {!x.due && <span className={s.muted}>{t('plan.belowThreshold')}</span>}
              </span>
              <span>{fmt.money(amt(x.amount))}</span>
            </li>
          ))}
        </ul>
      )}
      <p className={s.muted}>{t('plan.lead')}</p>
    </section>
  )
}

// «Как делим»: the shares and why, the categories both chose, a start the other member has not
// agreed to yet; «Изменить» opens the split's form.
function Split({
  t,
  o,
  names,
  onEdit,
}: {
  t: T
  o: GetSettleResponse
  names: Names
  onEdit: () => void
}) {
  const { locale } = useLocale()
  const id = useId()
  const cats = useCategories()
  const st = o.settings
  const r = reasonName(o.shareReason)
  const missing = o.members.filter((m) => !m.incomeKnown).map((m) => names(m.id))
  const reason =
    r === 'income_missing'
      ? t('split.reason.income_missing', { names: missing.join(', ') })
      : r === 'single'
        ? ''
        : r === 'equal' && isNway(o)
          ? t('split.reason.equalN')
          : t(`split.reason.${r}`)
  return (
    <section className={s.card} aria-labelledby={id} data-testid="settle-split">
      <header className={s.cardHead}>
        <h2 id={id} className={s.h}>
          {t('split.title')}
        </h2>
        <Button size="sm" variant="ghost" onPress={onEdit} data-testid="settle-split-edit">
          {t('split.change')}
        </Button>
      </header>
      {reason && <p className={s.muted}>{reason}</p>}
      <p className={s.muted} data-testid="settle-counted">
        {st && st.countedCategories.length > 0
          ? t('split.counted', { list: st.countedCategories.map(cats.name).join(', ') })
          : t('split.countedNone')}
      </p>
      {st && st.effectiveStartMonth > st.startMonth && (
        <p className={s.muted} data-testid="settle-start-pending">
          {t('split.startPending', { date: monthLabel(st.effectiveStartMonth, locale) })}
        </p>
      )}
    </section>
  )
}

// «Общие счета»: how each shared account counts; only its owner changes that.
function Accounts({ t, o, names }: { t: T; o: GetSettleResponse; names: Names }) {
  const id = useId()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSettle()
  const set = useMutation(SettleService.method.setSettleAccountMode)
  const [status, setStatus] = useState<string | null>(null)
  const options = [
    { id: 'joint' as const, label: t('accounts.jointShort') },
    { id: 'payer' as const, label: t('accounts.payerShort') },
  ]
  return (
    <section className={s.card} aria-labelledby={id} data-testid="settle-accounts">
      <h2 id={id} className={s.h}>
        {t('accounts.title')}
      </h2>
      {o.accounts.length === 0 ? (
        <p className={s.muted}>{t('accounts.empty')}</p>
      ) : (
        <ul className={s.rows}>
          {o.accounts.map((a: SharedAccount) => (
            <li key={a.id} className={s.colTight} data-testid="settle-account">
              <strong>{a.name}</strong>
              {a.mine ? (
                <div data-testid="settle-account-mode">
                  <Select<AccountModeName>
                    aria-label={a.name}
                    options={options}
                    value={accountModeName(a.mode)}
                    description={t(`accounts.${accountModeName(a.mode)}`)}
                    onChange={(v) =>
                      v &&
                      set.mutate(
                        { id: a.id, mode: accountModeOf(v) },
                        {
                          onSuccess: () => void invalidate(),
                          onError: (e) => setStatus(t('failed', { reason: errorText(e) })),
                        },
                      )
                    }
                  />
                </div>
              ) : (
                <span className={s.muted}>
                  {accountModeName(a.mode) === 'joint'
                    ? t('accounts.joint')
                    : t('accounts.payerOther', { name: names(a.ownerId) })}
                  {' · '}
                  {t('accounts.owner')}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {status && (
        <p className={s.muted} role="status">
          {status}
        </p>
      )}
    </section>
  )
}
