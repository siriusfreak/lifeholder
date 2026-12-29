import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import {
  type Letter,
  LetterSource,
  LetterStatus,
  StatusAction,
} from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, StatusChip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { ExternalLink } from '../../ui/kit/ExternalLink.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { CaseLinks } from '../tasks/CaseLinks.tsx'
import s from './dunning.module.css'
import { messages } from './i18n.ts'
import { LetterForm } from './LetterForm.tsx'
import { findingText, LetterStatusChip, letterName, stageLabel, type T } from './parts.tsx'
import {
  DunningService,
  deadlineName,
  findingName,
  isCourt,
  settled,
  severityName,
  sourceName,
  staleName,
  statusName,
  useInvalidateDunning,
} from './queries.ts'
import { ReplyForm } from './ReplyForm.tsx'

type Tab = 'checks' | 'payment' | 'course' | 'cases'

// One letter (?open=dunning_letter:<id>): the head (who, the total, stage and state), Проверка
// (the deadline, the amounts, what the checks found with their sources, the decisions), Платёж
// (the payment that settles it, picked by hand when the matching found none), Ход требования (the
// claim's letters from the reminder on) and Дела. The reply letter and the corrections open a
// FormDrawer above it. A letter outside the loaded list is read on its own.
export function LetterDrawer({
  id,
  items,
  ids,
  onMove,
  onClose,
}: {
  id: string | null
  items: readonly Letter[]
  ids: readonly string[]
  onMove: (id: string) => void
  onClose: () => void
}) {
  const t = useT(messages)
  const listed = id ? items.find((x) => x.id === id) : undefined
  const fetched = useQuery(
    DunningService.method.getDunning,
    { id: id ?? '' },
    { enabled: id !== null && !listed },
  )
  const l = listed ?? fetched.data?.letter
  const [tab, setTab] = useState<Tab>('checks')
  const [form, setForm] = useState<'reply' | 'edit' | null>(null)
  useEffect(() => {
    if (id !== null) setTab('checks')
  }, [id])
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('dr.kind'),
    icon: 'file' as const,
    testId: 'dun-drawer',
    closeTestId: 'dun-drawer-close',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!l) {
    return (
      <RecordDrawer
        {...common}
        status={
          fetched.isError ? (
            <p className="notice error" role="alert">
              {t('error', { reason: '' })}
            </p>
          ) : (
            <p className={s.muted}>{t('loading')}</p>
          )
        }
      />
    )
  }
  const name = letterName(t, l)
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'checks',
      label: t('dr.tab.checks'),
      ...(l.findings.length
        ? { count: l.findings.length, attn: l.status === LetterStatus.OPEN }
        : {}),
      render: () => (
        <Checks
          t={t}
          l={l}
          onReply={() => setForm('reply')}
          onEdit={() => setForm('edit')}
          onDeleted={onClose}
        />
      ),
    },
    { id: 'payment', label: t('dr.tab.payment'), render: () => <Payment t={t} l={l} /> },
    ...(l.caseSteps.length > 1
      ? [
          {
            id: 'course' as const,
            label: t('case.title'),
            count: l.caseSteps.length,
            render: () => <Course t={t} l={l} onOpen={onMove} listed={items.map((x) => x.id)} />,
          },
        ]
      : []),
    {
      id: 'cases',
      label: t('action.cases'),
      render: () => <CaseLinks kind="dunning_letter" id={l.id} title={name} />,
    },
  ]
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={name}
        amount={
          l.total ? (
            <Amount value={l.total.amount} currency={l.total.currency} size="xl" tone="none" />
          ) : undefined
        }
        meta={
          <>
            <Chip tone={isCourt(l.stage) ? 'danger' : 'neutral'}>{stageLabel(t, l)}</Chip>
            <LetterStatusChip t={t} l={l} />
            {l.statusAuto && <Chip>{t('chip.auto')}</Chip>}
            <Chip>{t(`source.${sourceName(l.source)}`)}</Chip>
            {l.factsManual && l.source !== LetterSource.MANUAL && (
              <Chip>{t('chip.manualFacts')}</Chip>
            )}
          </>
        }
        tabs={tabs}
        tab={tabs.some((x) => x.id === tab) ? tab : 'checks'}
        onTabChange={setTab}
        footer={
          l.status !== LetterStatus.DISMISSED ? (
            <>
              <span className={s.grow} />
              <Button variant="pri" data-testid="dun-reply" onPress={() => setForm('reply')}>
                {t('action.reply')}
              </Button>
            </>
          ) : undefined
        }
      />
      <ReplyForm open={form === 'reply'} l={l} onClose={() => setForm(null)} />
      <LetterForm open={form === 'edit'} initial={l} onClose={() => setForm(null)} />
    </>
  )
}

function Checks({
  t,
  l,
  onEdit,
  onDeleted,
}: {
  t: T
  l: Letter
  onReply: () => void
  onEdit: () => void
  onDeleted: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateDunning()
  const { confirm, dialog } = useConfirm()
  const done = { onSettled: () => void invalidate() }
  const status = useMutation(DunningService.method.setDunningStatus, done)
  const remove = useMutation(DunningService.method.deleteDunning, {
    onSuccess: () => {
      void invalidate()
      onDeleted()
    },
  })
  const busy = status.isPending || remove.isPending
  const open = l.status === LetterStatus.OPEN
  const act = (action: StatusAction, label: string, testId: string) => (
    <Button
      size="sm"
      isDisabled={busy}
      data-testid={testId}
      onPress={() => status.mutate({ id: l.id, action })}
    >
      {label}
    </Button>
  )
  const money = (m: { amount: string; currency: string } | undefined) =>
    m ? fmt.money(m.amount, m.currency || l.currency) : ''
  const amounts: [string, string][] = [
    [t('row.principal'), money(l.principal)],
    [t('row.dunningFees'), money(l.dunningFees)],
    [t('row.collectionFees'), money(l.collectionFees)],
    [t('row.interest'), money(l.interest)],
    [t('row.otherFees'), money(l.otherFees)],
  ].filter(([, v]) => v) as [string, string][]
  const facts: [string, string][] = []
  if (l.collector && l.creditor) facts.push([t('dr.creditor'), l.creditor])
  if (l.letterDate) facts.push([t('form.letterDate'), fmt.date(l.letterDate)])
  if (l.claimDate) facts.push([t('form.claimDate'), fmt.date(l.claimDate)])
  if (l.reference) facts.push([t('form.reference'), l.reference])
  if (l.invoiceRefs.length > 0) facts.push([t('form.invoiceRefs'), l.invoiceRefs.join(', ')])
  if (l.limitationEnd) facts.push([t('dr.limitation'), fmt.date(l.limitationEnd)])
  return (
    <div className={s.tab}>
      {open && l.deadline && l.deadlineKind !== undefined && (
        <p className={isCourt(l.stage) ? s.courtDeadline : s.deadline} data-testid="dun-deadline">
          {t(`deadline.${deadlineName(l.deadlineKind)}`, { date: fmt.date(l.deadline) })}
        </p>
      )}
      {l.status === LetterStatus.STALE && l.staleReason !== undefined && (
        <p className={s.muted} data-testid="dun-stale-reason">
          {t(`stale.${staleName(l.staleReason)}`)}
        </p>
      )}
      {open && l.keepOpen && <p className={s.muted}>{t('row.keepOpen')}</p>}
      <div className={s.actions} data-testid="dun-status-actions">
        {open ? (
          <>
            {act(StatusAction.PAID, t('action.paid'), 'dun-paid')}
            {act(StatusAction.DISPUTE, t('action.dispute'), 'dun-dispute')}
            {act(StatusAction.RESOLVE, t('action.resolve'), 'dun-resolve')}
            {act(StatusAction.ARCHIVE, t('action.archive'), 'dun-archive')}
            {l.source !== LetterSource.MANUAL &&
              act(StatusAction.DISMISS, t('action.dismiss'), 'dun-dismiss')}
          </>
        ) : (
          act(StatusAction.REOPEN, t('action.reopen'), 'dun-reopen')
        )}
      </div>
      {l.findings.length > 0 && (
        <ul className={s.findings} data-testid="dun-findings">
          {l.findings.map((f) => {
            const code = findingName(f.code)
            const sev = severityName(f.severity)
            return (
              <li
                key={`${code}-${f.params.kind ?? ''}`}
                className={s.finding}
                data-severity={sev}
                data-testid={`dun-f-${code}`}
              >
                <StatusChip tone={sev === 'critical' ? 'danger' : sev === 'warn' ? 'warn' : 'info'}>
                  {t(`sev.${sev}`)}
                </StatusChip>
                <span>{findingText(t, fmt, f, settled(l.status))}</span>
                {f.sources.length > 0 && (
                  <span className={s.muted}>
                    {t('sources')}{' '}
                    {f.sources.map((src, i) => (
                      <span key={src.url}>
                        {i > 0 && ', '}
                        <ExternalLink href={src.url}>{src.label}</ExternalLink>
                      </span>
                    ))}
                  </span>
                )}
              </li>
            )
          })}
        </ul>
      )}
      {amounts.length > 0 && (
        <dl className={s.kv}>
          {amounts.map(([k, v]) => (
            <div key={k}>
              <dt>{k}</dt>
              <dd className={s.mono}>{v}</dd>
            </div>
          ))}
        </dl>
      )}
      <dl className={s.kv}>
        {facts.map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
      {l.invoice && (
        <p data-testid="dun-invoice">
          {t('row.invoice', { title: l.invoice.title || '—' })}
          {l.invoice.date ? ` ${t('row.invoiceDate', { date: fmt.date(l.invoice.date) })}` : ''}
          {l.invoice.total ? ` · ${money(l.invoice.total)}` : ''}
        </p>
      )}
      {l.contract && <p>{t('row.contract', { name: l.contract.name })}</p>}
      {l.note && <p className={s.pre}>{l.note}</p>}
      {(status.error ?? remove.error) && (
        <p className="notice error" role="alert">
          {t('failed', { reason: errorText(status.error ?? remove.error) })}
        </p>
      )}
      <div className={s.actions}>
        <Button size="sm" data-testid="dun-edit" onPress={onEdit}>
          {t('action.edit')}
        </Button>
        {l.source === LetterSource.MANUAL && (
          <Button
            size="sm"
            variant="ghost"
            isDisabled={busy}
            data-testid="dun-delete"
            onPress={() =>
              void confirm({
                title: t('action.confirmDelete', { name: letterName(t, l) }),
                message: t('action.confirmDeleteText'),
                icon: <Icon name="trash" />,
                onConfirm: () => remove.mutateAsync({ id: l.id }),
              })
            }
          >
            {t('action.delete')}
          </Button>
        )}
        {dialog}
      </div>
    </div>
  )
}

// The payment: the one the matching found (and on what basis), or one picked by hand.
function Payment({ t, l }: { t: T; l: Letter }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateDunning()
  const [picking, setPicking] = useState(false)
  const done = { onSettled: () => void invalidate() }
  const clear = useMutation(DunningService.method.clearDunningPayment, done)
  const pay = l.payment
  return (
    <div className={s.tab}>
      {pay ? (
        <p data-testid="dun-payment">
          {t('row.payment', {
            date: fmt.date(pay.date),
            amount: pay.amount ? fmt.money(pay.amount.amount, pay.amount.currency) : '—',
            name: pay.name,
          })}
          {pay.accountName ? ` · ${pay.accountName}` : ''}{' '}
          <StatusChip tone={pay.beforeLetter ? 'ok' : 'neutral'}>
            {pay.beforeLetter ? t('row.paymentBefore') : t('row.paymentAfter')}
          </StatusChip>
          {pay.manual ? (
            <span className={s.muted}> · {t('row.paymentManual')}</span>
          ) : (
            pay.basis !== undefined && (
              <span className={s.muted} data-testid="dun-payment-basis">
                {' · '}
                {t(`basis.${basisName(pay.basis)}`, { n: pay.count ?? 0 })}
              </span>
            )
          )}
        </p>
      ) : (
        <p className={s.muted}>{t('row.noPayment')}</p>
      )}
      <div className={s.actions}>
        {pay?.manual ? (
          <Button
            size="sm"
            data-testid="dun-clear-payment"
            isDisabled={clear.isPending}
            onPress={() => clear.mutate({ id: l.id })}
          >
            {t('action.clearPayment')}
          </Button>
        ) : (
          l.status !== LetterStatus.DISMISSED && (
            <Button size="sm" data-testid="dun-pick" onPress={() => setPicking((v) => !v)}>
              {t('action.pickPayment')}
            </Button>
          )
        )}
      </div>
      {picking && <PaymentPicker t={t} l={l} onDone={() => setPicking(false)} />}
      {clear.error && (
        <p className="notice error" role="alert">
          {t('failed', { reason: errorText(clear.error) })}
        </p>
      )}
    </div>
  )
}

const BASES = [
  '',
  'receipt',
  'reference',
  'iban',
  'name',
  'reminder_debit',
  'instalments',
  'manual',
] as const
function basisName(b: number): Exclude<(typeof BASES)[number], ''> {
  return (BASES[b] || 'manual') as Exclude<(typeof BASES)[number], ''>
}

function PaymentPicker({ t, l, onDone }: { t: T; l: Letter; onDone: () => void }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateDunning()
  const q = useQuery(DunningService.method.listDunningPaymentCandidates, { id: l.id })
  const pick = useMutation(DunningService.method.setDunningPayment, {
    onSuccess: onDone,
    onSettled: () => void invalidate(),
  })
  const items = q.data?.items ?? []
  return (
    <section className={s.sec} aria-label={t('candidates.title')} data-testid="dun-picker">
      <h3 className={s.secTitle}>{t('candidates.title')}</h3>
      {q.isPending ? (
        <p className={s.muted}>{t('loading')}</p>
      ) : q.isError ? (
        <p className="notice error">{t('error', { reason: errorText(q.error) })}</p>
      ) : items.length === 0 ? (
        <p className={s.muted}>{t('candidates.none')}</p>
      ) : (
        <ul className={s.plain}>
          {items.map((b) => (
            <li key={b.id} className={s.candidate} data-testid="dun-candidate">
              <span className={s.grow}>
                {fmt.date(b.date)} ·{' '}
                {b.amount ? fmt.money(b.amount.amount, b.amount.currency || b.currency) : ''} ·{' '}
                {b.name}
                {b.accountName ? ` · ${b.accountName}` : ''}
              </span>
              <Button
                size="sm"
                isDisabled={pick.isPending}
                data-testid="dun-link"
                onPress={() => pick.mutate({ id: l.id, transactionId: b.id })}
              >
                {t('action.link')}
              </Button>
            </li>
          ))}
        </ul>
      )}
      {pick.error && (
        <p className="notice error" role="alert">
          {t('failed', { reason: errorText(pick.error) })}
        </p>
      )}
    </section>
  )
}

// The claim's letters, reminder to court; a letter in the list opens in the drawer.
function Course({
  t,
  l,
  onOpen,
  listed,
}: {
  t: T
  l: Letter
  onOpen: (id: string) => void
  listed: readonly string[]
}) {
  const { fmt } = useLocale()
  return (
    <ol className={s.timeline} aria-label={t('case.title')} data-testid="dun-timeline">
      {l.caseSteps.map((step) => {
        const body = (
          <>
            <span className={s.mono}>{fmt.date(step.date)}</span> ·{' '}
            <strong>{stageLabel(t, step)}</strong>
            {step.sender ? ` · ${step.sender}` : ''}
            {step.total ? ` · ${fmt.money(step.total.amount, step.total.currency)}` : ''}{' '}
            <StatusChip tone={step.status === LetterStatus.OPEN ? 'warn' : 'neutral'}>
              {t(`status.${statusName(step.status)}`)}
            </StatusChip>
          </>
        )
        return (
          <li
            key={step.id}
            className={s.step}
            data-current={step.id === l.id ? '' : undefined}
            data-testid="dun-step"
          >
            {step.id !== l.id && listed.includes(step.id) ? (
              <button
                type="button"
                className={s.stepButton}
                onClick={() => onOpen(step.id)}
                aria-label={t('case.show', { date: fmt.date(step.date) })}
              >
                {body}
              </button>
            ) : (
              <span aria-current={step.id === l.id ? 'step' : undefined}>{body}</span>
            )}
          </li>
        )
      })}
    </ol>
  )
}
