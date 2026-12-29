import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import {
  LinkRole,
  type Receivable,
  ReceivableKind,
  ReceivableStatus,
  StatusAction,
} from '../../gen/lifeholder/receivables/v1/receivables_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { messages } from './i18n.ts'
import {
  isExpected,
  kindName,
  ReceivableService,
  receivableName,
  useInvalidateReceivables,
} from './queries.ts'
import { ReceivableForm } from './ReceivableForm.tsx'
import { ReceivableStatusChip, type T } from './ReceivablesPage.tsx'
import s from './receivables.module.css'

type Tab = 'main' | 'settle'

const HINTS: Partial<Record<ReceivableKind, MessageKey<typeof messages>>> = {
  [ReceivableKind.DEPOSIT]: 'hint.deposit',
  [ReceivableKind.RAIL_COMP]: 'hint.rail_comp',
  [ReceivableKind.FLIGHT_COMP]: 'hint.flight_comp',
  [ReceivableKind.LOAN_TO_PERSON]: 'hint.loan_to_person',
}

// One receivable (?item=<id>): the head (name, amount, state), Основное (the dates, the law's
// hint, the bookings that paid it and the decisions) and Поступление (which credit settles it).
// The list holds every field; there is no separate read of one receivable.
export function ReceivableDrawer({
  id,
  items,
  ids,
  onMove,
  onClose,
}: {
  id: string | null
  items: readonly Receivable[]
  ids: readonly string[]
  onMove: (id: string) => void
  onClose: () => void
}) {
  const t = useT(messages)
  const r = id ? items.find((x) => x.id === id) : undefined
  const [tab, setTab] = useState<Tab>('main')
  const [editing, setEditing] = useState(false)
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  // A debt still expected opens on its booking tab (the «Выбрать поступление» of its row).
  const expected = r ? isExpected(r) : false
  // biome-ignore lint/correctness/useExhaustiveDependencies: only when another receivable opens.
  useEffect(() => {
    if (id !== null) setTab(expected ? 'settle' : 'main')
  }, [id])
  const common = {
    open: id !== null,
    onClose,
    kind: t('dr.kind'),
    icon: 'receipt' as const,
    testId: 'rcv-drawer',
    closeTestId: 'rcv-drawer-close',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!r) return <RecordDrawer {...common} status={<p className={s.muted}>{t('loading')}</p>} />
  const name = receivableName(r, t(`kind.${kindName(r.kind)}`))
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'main',
      label: t('dr.tab.main'),
      render: () => <Main t={t} r={r} onEdit={() => setEditing(true)} onDeleted={onClose} />,
    },
    ...(isExpected(r) && r.isMine
      ? [
          {
            id: 'settle' as const,
            label: t('dr.tab.settle'),
            render: () => <Settle t={t} r={r} />,
          },
        ]
      : []),
  ]
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={name}
        amount={
          r.amount ? (
            <Amount value={r.amount.amount} currency={r.amount.currency} size="xl" tone="none" />
          ) : (
            <span className={s.muted}>{t('row.unknownAmount')}</span>
          )
        }
        meta={
          <>
            <Chip>{t(`kind.${kindName(r.kind)}`)}</Chip>
            <ReceivableStatusChip t={t} r={r} />
            <Chip tone={!r.isMine ? 'neutral' : r.isShared ? 'neutral' : 'private'}>
              {!r.isMine ? t('chip.partner') : r.isShared ? t('chip.shared') : t('chip.private')}
            </Chip>
          </>
        }
        tabs={tabs}
        tab={tabs.some((x) => x.id === tab) ? tab : 'main'}
        onTabChange={setTab}
      />
      <ReceivableForm open={editing} initial={r} onClose={() => setEditing(false)} />
    </>
  )
}

function Main({
  t,
  r,
  onEdit,
  onDeleted,
}: {
  t: T
  r: Receivable
  onEdit: () => void
  onDeleted: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateReceivables()
  const { confirm, dialog } = useConfirm()
  const done = { onSettled: () => void invalidate() }
  const status = useMutation(ReceivableService.method.setReceivableStatus, done)
  const unsettle = useMutation(ReceivableService.method.unsettleReceivable, done)
  const remove = useMutation(ReceivableService.method.deleteReceivable, {
    onSuccess: () => {
      void invalidate()
      onDeleted()
    },
  })
  const busy = status.isPending || unsettle.isPending || remove.isPending
  const err = status.error ?? unsettle.error ?? remove.error
  const act = (action: StatusAction, label: string, testId: string, primary = false) => (
    <Button
      size="sm"
      variant={primary ? 'pri' : 'default'}
      isDisabled={busy}
      data-testid={testId}
      onPress={() => status.mutate({ id: r.id, action })}
    >
      {label}
    </Button>
  )
  const comp = r.kind === ReceivableKind.RAIL_COMP || r.kind === ReceivableKind.FLIGHT_COMP
  const expected = isExpected(r)
  const settling = r.links.filter((l) => l.role === LinkRole.SETTLES)
  const hint = HINTS[r.kind]
  const facts: [string, string][] = []
  if (r.counterparty) facts.push([t('form.counterparty'), r.counterparty])
  if (r.originOn) facts.push([t('dr.originOn'), fmt.date(r.originOn)])
  if (r.eventOn)
    facts.push([
      t('form.eventOn'),
      r.eventEstimated ? `≈ ${fmt.date(r.eventOn)}` : fmt.date(r.eventOn),
    ])
  if (r.expectedBy) facts.push([t('form.expectedBy'), fmt.date(r.expectedBy)])
  if (r.claimDeadline)
    facts.push([comp ? t('form.claimDeadline') : t('dr.limitation'), fmt.date(r.claimDeadline)])
  if (r.claimedOn) facts.push([t('dr.claimedOn'), fmt.date(r.claimedOn)])
  if (r.paidOn) facts.push([t('dr.paidOn'), fmt.date(r.paidOn)])
  if (Number(r.received?.amount ?? 0) > 0 && r.received)
    facts.push([t('dr.received'), fmt.money(r.received.amount, r.received.currency)])
  if (r.reference) facts.push([t('dr.reference'), r.reference])
  if (r.counterpartyIban) facts.push([t('dr.iban'), r.counterpartyIban])
  return (
    <div className={s.tab}>
      {r.isMine && (
        <div className={s.actions} data-testid="rcv-actions-row">
          {r.status === ReceivableStatus.PROPOSED && (
            <>
              {act(StatusAction.CONFIRM, t('action.confirm'), 'rcv-confirm', true)}
              {act(StatusAction.DISMISS, t('action.dismiss'), 'rcv-dismiss')}
            </>
          )}
          {r.status === ReceivableStatus.OPEN &&
            act(StatusAction.CLAIM, t('action.claim'), 'rcv-claim')}
          {r.status === ReceivableStatus.CLAIMED &&
            act(StatusAction.UNCLAIM, t('action.unclaim'), 'rcv-unclaim')}
          {expected && act(StatusAction.WRITE_OFF, t('action.writeOff'), 'rcv-writeoff')}
          {r.status === ReceivableStatus.PAID && settling.length > 0 && (
            <Button
              size="sm"
              isDisabled={busy}
              data-testid="rcv-unsettle"
              onPress={() => unsettle.mutate({ id: r.id })}
            >
              {t('action.unsettle')}
            </Button>
          )}
          {(r.status === ReceivableStatus.PAID || r.status === ReceivableStatus.WRITTEN_OFF) &&
            act(StatusAction.REOPEN, t('action.reopen'), 'rcv-reopen')}
        </div>
      )}
      {err && (
        <p className="notice error" role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
      <dl className={s.kv}>
        {facts.map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
      {r.note && <p className={s.pre}>{r.note}</p>}
      {settling.length > 0 && (
        <section className={s.sec} aria-label={t('row.settledBy')}>
          <h3 className={s.secTitle}>{t('row.settledBy')}</h3>
          <ul className={s.plain}>
            {settling.map((l) => (
              <li key={l.transactionId}>
                {l.seen && l.date && l.amount ? (
                  <>
                    {fmt.date(l.date)} · {fmt.money(l.amount.amount, l.amount.currency)} · {l.name}
                    {l.accountName ? ` · ${l.accountName}` : ''}
                  </>
                ) : (
                  <span className={s.muted}>{t('row.hiddenBooking')}</span>
                )}
                {l.manual && <span className={s.muted}> · {t('row.manual')}</span>}
              </li>
            ))}
          </ul>
        </section>
      )}
      {hint && (r.status === ReceivableStatus.PROPOSED || expected) && (
        <p className={s.muted} data-testid="rcv-hint">
          {t(hint)}
        </p>
      )}
      {r.isMine && r.status !== ReceivableStatus.PROPOSED && (
        <div className={s.actions}>
          <Button size="sm" data-testid="rcv-edit" onPress={onEdit}>
            {t('action.edit')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            isDisabled={busy}
            data-testid="rcv-delete"
            onPress={() =>
              void confirm({
                title: t('action.confirmDelete', {
                  name: receivableName(r, t(`kind.${kindName(r.kind)}`)),
                }),
                message: t('action.confirmDeleteText'),
                icon: <Icon name="trash" />,
                onConfirm: () => remove.mutateAsync({ id: r.id }),
              })
            }
          >
            {t('action.delete')}
          </Button>
          {dialog}
        </div>
      )}
    </div>
  )
}

// Which credit settles the debt: the bookings that fit (the same IBAN, number or history first),
// or «пришли мимо подключённых счетов».
function Settle({ t, r }: { t: T; r: Receivable }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateReceivables()
  const q = useQuery(ReceivableService.method.listReceivableCandidates, { id: r.id })
  const done = { onSettled: () => void invalidate() }
  const settle = useMutation(ReceivableService.method.settleReceivable, done)
  const paid = useMutation(ReceivableService.method.setReceivableStatus, done)
  const items = q.data?.items ?? []
  return (
    <div className={s.tab} data-testid="rcv-picker">
      <h3 className={s.secTitle}>{t('candidates.title')}</h3>
      {q.isPending ? (
        <p className={s.muted}>{t('loading')}</p>
      ) : q.isError ? (
        <p className="notice error">{t('error', { reason: errorText(q.error) })}</p>
      ) : items.length === 0 ? (
        <p className={s.muted}>{t('candidates.none')}</p>
      ) : (
        <ul className={s.plain}>
          {items.map((c) => {
            const b = c.booking
            if (!b) return null
            const evidence = Math.min(3, Math.max(0, c.evidence)) as 0 | 1 | 2 | 3
            return (
              <li key={b.id} className={s.candidate} data-testid="rcv-candidate">
                <span className={s.grow}>
                  {fmt.date(b.date)} ·{' '}
                  <Amount
                    value={b.amount?.amount ?? '0'}
                    currency={b.currency || 'EUR'}
                    tone="none"
                  />{' '}
                  · {b.name}
                  <span className={s.muted}>
                    {' '}
                    · {t(`candidates.evidence${evidence}`)}
                    {!c.fits && ` · ${t('candidates.differs')}`}
                  </span>
                </span>
                <Button
                  size="sm"
                  isDisabled={settle.isPending}
                  data-testid="rcv-settle"
                  onPress={() => settle.mutate({ id: r.id, transactionIds: [b.id] })}
                >
                  {t('action.settle')}
                </Button>
              </li>
            )
          })}
        </ul>
      )}
      <Button
        size="sm"
        variant="ghost"
        data-testid="rcv-paid-outside"
        isDisabled={paid.isPending}
        onPress={() => paid.mutate({ id: r.id, action: StatusAction.PAID })}
      >
        {t('action.paidOutside')}
      </Button>
      {(settle.error ?? paid.error) && (
        <p className="notice error" role="alert">
          {t('failed', { reason: errorText(settle.error ?? paid.error) })}
        </p>
      )}
    </div>
  )
}
