import { skipToken, useMutation, useQuery } from '@connectrpc/connect-query'
import type { UseQueryResult } from '@tanstack/react-query'
import { useState } from 'react'
import type {
  GetNetWorthLiabilityResponse,
  GetNetWorthResponse,
  Item,
  TermView,
} from '../../gen/lifeholder/networth/v1/networth_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ConfirmDialog } from '../../ui/kit/Dialog.tsx'
import { typographicMinus } from '../../ui/kit/money.ts'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { LiabilityForm, TermForm } from './forms.tsx'
import type { T } from './NetworthPage.tsx'
import s from './networth.module.css'
import {
  amt,
  brokerText,
  ItemKind,
  itemId,
  NetWorthService,
  num,
  rest,
  type ShareKind,
  shareKindOf,
  sharePct,
  useInvalidateNetworth,
  View,
} from './queries.ts'

type Tab = 'details' | 'schedule' | 'rate'

// One account, asset or debt (?item=<kind>:<id>): its value (and the caller's part) in the head,
// then its details — where it is, a foreign currency's rate, the shares of a shared one and the
// household opt-in of a private one — a debt's schedule, and a savings account's rate. A manual
// asset or a debt of the caller's can be deleted (after a question), a debt changed. J/K move.
export function ItemDrawer({
  t,
  o,
  id,
  onMove,
  onClose,
}: {
  t: T
  o: GetNetWorthResponse
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<Tab>('details')
  const [deleting, setDeleting] = useState(false)
  const [editing, setEditing] = useState(false)
  const invalidate = useInvalidateNetworth()
  const delAsset = useMutation(NetWorthService.method.deleteNetWorthAsset)
  const delLiability = useMutation(NetWorthService.method.deleteNetWorthLiability)
  const ids = o.items.map(itemId)
  const index = id ? ids.indexOf(id) : -1
  const i = index >= 0 ? o.items[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const liability = i?.kind === ItemKind.LIABILITY
  const detail = useQuery(
    NetWorthService.method.getNetWorthLiability,
    liability && i ? { id: i.id } : skipToken,
  )
  const common = {
    open: id !== null && i !== undefined,
    onClose,
    kind: t('drawer.kind'),
    icon: 'scale' as const,
    testId: 'networth-drawer',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!i) return <RecordDrawer {...common} />
  // Any of the caller's own bank accounts takes a rate (a Tagesgeld the bank lists as checking, a
  // Festgeld): the server allows it on every own account, as the old «Ставки» card did.
  const savings = i.kind === ItemKind.BANK && i.mine
  const term = o.terms.find((x) => x.term?.accountId === i.id)
  const deletable = i.mine && (i.kind === ItemKind.ASSET || liability)
  const tabs: RecordTab<Tab>[] = [
    { id: 'details', label: t('drawer.details'), render: () => <Details t={t} o={o} i={i} /> },
    ...(liability
      ? [
          {
            id: 'schedule' as const,
            label: t('drawer.schedule'),
            ...(i.behind ? { attn: true } : {}),
            render: () => <Schedule t={t} q={detail} />,
          },
        ]
      : []),
    ...(savings || term
      ? [
          {
            id: 'rate' as const,
            label: t('drawer.rate'),
            render: () => <Rate t={t} i={i} term={term} />,
          },
        ]
      : []),
  ]
  const shown = tabs.some((x) => x.id === tab) ? tab : 'details'
  const name = brokerText(t, i, i.name)
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={name}
        amount={<Amount value={amt(i.value)} size="lg" tone="none" />}
        meta={
          <>
            <Chip tone={i.shared ? 'info' : 'private'}>
              {i.shared ? t('items.shared') : t('items.private')}
            </Chip>
            <Chip>{t(`class.${classKey(i)}`)}</Chip>
            {i.shared && (
              <Chip>
                {t('items.yourShare', {
                  pct: `${fmt.number(Number(i.myPct), 0)} %`,
                  amount: typographicMinus(fmt.money(amt(i.myValue))),
                })}
              </Chip>
            )}
            {i.unreliable && <Chip tone="warn">{t('items.unreliable')}</Chip>}
            {i.estimated && <Chip>{t('items.estimated')}</Chip>}
          </>
        }
        tabs={tabs}
        tab={shown}
        onTabChange={setTab}
        {...(deletable || (liability && i.mine)
          ? {
              footer: (
                <div className={s.drawerFoot}>
                  {deletable && (
                    <Button
                      variant="danger-soft"
                      onPress={() => setDeleting(true)}
                      data-testid="networth-delete"
                    >
                      {t('items.delete')}
                    </Button>
                  )}
                  {liability && i.mine && detail.data && (
                    <Button
                      variant="pri"
                      onPress={() => setEditing(true)}
                      data-testid="networth-liability-edit"
                    >
                      {t('liab.edit')}
                    </Button>
                  )}
                </div>
              ),
            }
          : {})}
      />
      {liability && detail.data && (
        <LiabilityForm
          t={t}
          open={editing}
          detail={detail.data}
          onClose={() => setEditing(false)}
        />
      )}
      <ConfirmDialog
        title={
          liability
            ? t('liab.confirmDelete', { name: i.name })
            : t('items.confirmDelete', { name: i.name })
        }
        icon={<Icon name="trash" />}
        isOpen={deleting}
        onOpenChange={setDeleting}
        onConfirm={async () => {
          if (liability) await delLiability.mutateAsync({ id: i.id })
          else await delAsset.mutateAsync({ id: i.id })
          onClose()
          await invalidate()
        }}
      />
    </>
  )
}

function classKey(i: Item) {
  switch (i.kind) {
    case ItemKind.LIABILITY:
      return 'liabilities' as const
    case ItemKind.RECEIVABLE:
      return 'receivables' as const
    case ItemKind.BROKER:
      return 'broker' as const
    case ItemKind.ASSET:
      return 'assets' as const
    default:
      return i.subKind === 'savings' ? ('savings' as const) : ('cash' as const)
  }
}

// Where it is, its currency, its shares or its household opt-in.
function Details({ t, o, i }: { t: T; o: GetNetWorthResponse; i: Item }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateNetworth()
  const optIn = useMutation(NetWorthService.method.setNetWorthOptIn)
  const kind = shareKindOf(i)
  const canOptIn =
    i.mine && !i.shared && (i.kind === ItemKind.BANK || i.kind === ItemKind.BROKER) && kind
  return (
    <div className={s.col} data-testid="networth-details">
      <dl className={s.kv}>
        {i.detail && i.detail !== i.name && (
          <>
            <dt>{t('drawer.detail')}</dt>
            <dd>{brokerText(t, i, i.detail)}</dd>
          </>
        )}
        <dt>{t('drawer.value')}</dt>
        <dd>
          <Amount value={amt(i.value)} tone="none" />
        </dd>
        {i.shared && (
          <>
            <dt>{t('drawer.mine')}</dt>
            <dd>
              <Amount value={amt(i.myValue)} tone="none" />
              <span className={s.muted}> · {fmt.number(Number(i.myPct), 0)} %</span>
            </dd>
          </>
        )}
        {i.kind === ItemKind.LIABILITY && (
          <>
            <dt>{t('liab.schedule')}</dt>
            <dd>
              {t('liab.progress', { paid: i.paid ?? 0, n: i.installments ?? 0 })}
              {i.effectiveRate &&
                ` · ${t('liab.rate', { rate: fmt.number(Number(i.effectiveRate), 2) })}`}
            </dd>
          </>
        )}
      </dl>
      {i.currency && i.nativeValue && (
        <p className={s.muted} title={t('items.fxHint')} data-testid="networth-item-fx">
          {t('items.fx', {
            native: fmt.money(amt(i.nativeValue), i.currency),
            amount: fmt.money(amt(i.value)),
            date: i.fxDay ? fmt.date(i.fxDay).slice(0, 5) : '—',
          })}
        </p>
      )}
      {i.shared && kind !== undefined && i.kind !== ItemKind.RECEIVABLE && (
        <SharesForm t={t} o={o} i={i} kind={kind} />
      )}
      {canOptIn && (
        <div className={s.col}>
          <Switch
            isSelected={i.includeHousehold}
            isDisabled={optIn.isPending}
            onChange={(on) =>
              void optIn.mutateAsync({ kind, id: i.id, includeHousehold: on }).then(invalidate)
            }
            data-testid="networth-optin"
          >
            {t('items.optIn')}
          </Switch>
          <p className={s.muted}>{t('items.optInHint')}</p>
          {optIn.error && (
            <p className={s.error} role="alert">
              {t('failed', { reason: errorText(optIn.error) })}
            </p>
          )}
        </div>
      )}
      {o.view === View.HOUSEHOLD && i.mine && !i.shared && !i.includeHousehold && (
        <p className={s.muted}>{t('drawer.optInOff')}</p>
      )}
    </div>
  )
}

// The caller's percent of a shared item; the spouse gets the rest. A household of two is the only
// case the form handles (one member: nothing to split).
function SharesForm({ t, o, i, kind }: { t: T; o: GetNetWorthResponse; i: Item; kind: ShareKind }) {
  const errorText = useDescribeError()
  const invalidate = useInvalidateNetworth()
  const set = useMutation(NetWorthService.method.setNetWorthShares)
  const reset = useMutation(NetWorthService.method.resetNetWorthShares)
  const me = o.household.find((m) => m.me)
  const partner = o.household.find((m) => !m.me)
  const [mine, setMine] = useState(() => String(Number(i.myPct)))
  const valid = sharePct(mine)
  if (!me || !partner) return null
  const error = set.error ?? reset.error
  return (
    <form
      className={s.shares}
      data-testid="networth-shares"
      onSubmit={(e) => {
        e.preventDefault()
        if (valid === null) return
        void set
          .mutateAsync({
            kind,
            id: i.id,
            shares: [
              { userId: me.userId, pct: valid },
              { userId: partner.userId, pct: rest(valid) },
            ],
          })
          .then(invalidate)
      }}
    >
      <TextField
        label={t('items.sharesMine')}
        inputMode="decimal"
        value={mine}
        onChange={setMine}
        description={
          valid === null ? t('items.sharesInvalid') : t('items.sharesPartner', { pct: rest(valid) })
        }
        data-testid="networth-shares-mine"
      />
      <span className={s.actions}>
        <Button
          type="submit"
          size="sm"
          isDisabled={valid === null || set.isPending}
          data-testid="networth-shares-save"
        >
          {t('items.sharesSave')}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          isDisabled={reset.isPending}
          onPress={() => void reset.mutateAsync({ kind, id: i.id }).then(invalidate)}
        >
          {t('items.sharesReset')}
        </Button>
      </span>
      {error && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(error) })}
        </p>
      )}
    </form>
  )
}

// A debt's schedule: each instalment with its interest and the balance after it, and the day it
// was paid when the bookings show it.
function Schedule({ t, q }: { t: T; q: UseQueryResult<GetNetWorthLiabilityResponse> }) {
  const { fmt } = useLocale()
  if (q.isPending) return <Skeleton rows={3} label={t('loading')} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} inline />
  const d = q.data
  return (
    <div className={s.col} data-testid="networth-schedule">
      <table className={s.table}>
        <thead>
          <tr>
            <th scope="col">{t('liab.due')}</th>
            <th scope="col" className={s.r}>
              {t('liab.payment')}
            </th>
            <th scope="col" className={s.r}>
              {t('liab.interest')}
            </th>
            <th scope="col" className={s.r}>
              {t('liab.balance')}
            </th>
            {d.matched && <th scope="col">{t('liab.paidOn')}</th>}
          </tr>
        </thead>
        <tbody>
          {d.rows.map((r) => (
            <tr key={r.n}>
              <td>{fmt.date(r.due)}</td>
              <td className={s.r}>
                <Amount value={amt(r.payment)} tone="none" />
              </td>
              <td className={s.r}>
                <Amount value={amt(r.interest)} tone="muted" />
              </td>
              <td className={s.r}>
                <Amount value={amt(r.balance)} tone="none" />
              </td>
              {d.matched && <td>{r.paidOn ? fmt.date(r.paidOn) : '—'}</td>}
            </tr>
          ))}
        </tbody>
      </table>
      <p className={s.muted}>
        {t('liab.totalInterest', { amount: fmt.money(amt(d.totalInterest)) })}
        {d.debtFreeOn && ` · ${t('liab.debtFree', { date: fmt.date(d.debtFreeOn) })}`}
      </p>
    </div>
  )
}

// A savings account's rate: the yearly interest, an Aktionszins ending (with the reminder) or a
// Festgeld maturing; set or changed in a FormDrawer, deleted after a question.
function Rate({ t, i, term }: { t: T; i: Item; term: TermView | undefined }) {
  const { fmt } = useLocale()
  const invalidate = useInvalidateNetworth()
  const remove = useMutation(NetWorthService.method.deleteNetWorthSavingsTerm)
  const [editing, setEditing] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const x = term?.term
  const pct = (r: string) => fmt.number(Number(r), 2)
  return (
    <div className={s.col} data-testid="networth-term">
      {x ? (
        <>
          <p className={s.text}>
            {t('terms.rate', { rate: pct(x.rate), amount: fmt.money(amt(term.yearlyInterest)) })}
          </p>
          {x.promoUntil && (
            <p className={s.muted}>
              {x.followRate
                ? t('terms.promo', { date: fmt.date(x.promoUntil), rate: pct(x.followRate) })
                : t('terms.promoUnknown', { date: fmt.date(x.promoUntil) })}
              {num(term.promoDrop) !== 0 &&
                ` · ${t('terms.drop', { amount: fmt.money(amt(term.promoDrop)) })}`}
              {term.promoTaskDue && ` · ${t('terms.task', { date: fmt.date(term.promoTaskDue) })}`}
            </p>
          )}
          {x.maturesOn && (
            <p className={s.muted}>
              {t('terms.matures', { date: fmt.date(x.maturesOn) })}
              {term.matureTaskDue &&
                ` · ${t('terms.task', { date: fmt.date(term.matureTaskDue) })}`}
            </p>
          )}
        </>
      ) : (
        <p className={s.muted}>{t('terms.none')}</p>
      )}
      {i.mine && (
        <span className={s.actions}>
          <Button size="sm" onPress={() => setEditing(true)} data-testid="networth-term-edit">
            {x ? t('terms.edit') : t('terms.set')}
          </Button>
          {x && (
            <Button size="sm" variant="danger-soft" onPress={() => setDeleting(true)}>
              {t('terms.delete')}
            </Button>
          )}
        </span>
      )}
      <TermForm
        t={t}
        open={editing}
        accountId={i.id}
        name={i.name}
        term={term}
        onClose={() => setEditing(false)}
      />
      <ConfirmDialog
        title={t('terms.confirmDelete', { name: i.name })}
        message={t('terms.confirmDeleteText')}
        isOpen={deleting}
        onOpenChange={setDeleting}
        onConfirm={async () => {
          await remove.mutateAsync({ accountId: i.id })
          await invalidate()
        }}
      />
    </div>
  )
}
