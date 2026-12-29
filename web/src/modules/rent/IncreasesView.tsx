import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import type { Letter } from '../../components/obligations/LetterSheet.tsx'
import {
  Decision,
  type IncreaseRequest,
  type Lease,
  LetterKind,
  type RequestFieldsSchema,
  type Step,
  StepSource,
  StepStatus,
} from '../../gen/lifeholder/rent/v1/rent_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { StatusChip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { MenuButton, MenuItem } from '../../ui/kit/Menu.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { RequestForm, StepForm } from './forms.tsx'
import { isOpenRequest, num, RentKind, RentService, useInvalidateRent } from './queries.ts'
import type { T } from './RentPage.tsx'
import s from './rent.module.css'

const LETTER: Record<'reject' | 'partial' | 'agree' | 'index', LetterKind> = {
  reject: LetterKind.REJECT,
  partial: LetterKind.PARTIAL,
  agree: LetterKind.AGREE,
  index: LetterKind.INDEX,
}

// «Повышения»: the Kaltmiete now and what the open letter asks, the landlord's letters with what
// the law allows and the answer to send, and the Kaltmiete history (the bank's unnamed steps to
// name first).
export function IncreasesView({
  t,
  lease: l,
  onLetter,
  onName,
}: {
  t: T
  lease: Lease
  onLetter: (l: Letter) => void
  onName: (s: Step) => void
}) {
  const [adding, setAdding] = useState<'step' | 'request' | null>(null)
  const open = l.requests.filter(isOpenRequest)
  const requests = [...open, ...l.requests.filter((r) => !isOpenRequest(r))]
  return (
    <>
      <RecordTracker
        testId="rent-increases"
        kpis={<IncreaseKpis t={t} l={l} request={open[0]} />}
        proposals={
          <div className={s.col} data-testid="rent-requests">
            {requests.map((r) => (
              <RequestCard key={r.id} t={t} r={r} onLetter={onLetter} />
            ))}
          </div>
        }
        list={
          <Steps
            t={t}
            l={l}
            onName={onName}
            onAddStep={() => setAdding('step')}
            onAddRequest={() => setAdding('request')}
          />
        }
      />
      <StepForm open={adding === 'step'} leaseId={l.id} onClose={() => setAdding(null)} />
      <RequestForm open={adding === 'request'} lease={l} onClose={() => setAdding(null)} />
    </>
  )
}

function IncreaseKpis({
  t,
  l,
  request,
}: {
  t: T
  l: Lease
  request?: IncreaseRequest | undefined
}) {
  const { fmt } = useLocale()
  const c = request?.check
  const current = l.outlook?.current
  const items: Kpi[] = [
    {
      id: 'now',
      label: t('lease.current'),
      value: current ? <Amount value={current.amount} currency="EUR" tone="none" /> : '—',
      ...(l.steps.length > 0
        ? {
            sub: t('lease.since', {
              date: fmt.date(
                [...l.steps]
                  .filter((x) => x.status === StepStatus.CONFIRMED)
                  .sort((a, b) => b.from.localeCompare(a.from))[0]?.from ??
                  l.startOn ??
                  '',
              ),
            }),
          }
        : {}),
    },
    {
      id: 'asked',
      label: t('kpi.asked'),
      value: request?.requestedRent ? (
        <Amount value={request.requestedRent.amount} currency="EUR" tone="none" />
      ) : (
        '—'
      ),
      ...(c?.increase && c.increasePct
        ? {
            sub: t('req.increase', {
              amount: fmt.money(c.increase.amount),
              pct: fmt.number(Number(c.increasePct)),
            }),
          }
        : {}),
    },
    {
      id: 'allowed',
      label: t('kpi.allowed'),
      value: c ? (
        c.void ? (
          t('req.void')
        ) : (
          <Amount value={c.allowed?.amount ?? '0'} currency="EUR" tone="none" />
        )
      ) : (
        '—'
      ),
      ...(c?.replyBy ? { sub: t('req.replyBy', { date: fmt.date(c.replyBy) }) } : {}),
      ...(c && !c.void && num(c.allowed) < num(request?.requestedRent)
        ? { tone: 'warn' as const }
        : {}),
    },
    {
      id: 'next',
      label: t('kpi.next'),
      value: l.outlook?.earliestEffective ? fmt.date(l.outlook.earliestEffective) : '—',
      ...(l.outlook?.capLimit
        ? {
            sub: t('outlook.cap', {
              pct: fmt.number(Number(l.outlook.capPct)),
              amount: fmt.money(l.outlook.capLimit.amount),
            }),
          }
        : {}),
    },
  ]
  return <KpiStrip label={t('kpi.label')} items={items} />
}

// One letter of the landlord: what it asks, the checks, the decision and the letters to answer.
function RequestCard({
  t,
  r,
  onLetter,
}: {
  t: T
  r: IncreaseRequest
  onLetter: (l: Letter) => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateRent()
  const decide = useMutation(RentService.method.updateIncreaseRequest, {
    onSettled: () => invalidate(),
  })
  const remove = useMutation(RentService.method.deleteIncreaseRequest, {
    onSettled: () => invalidate(),
  })
  const letter = useMutation(RentService.method.buildIncreaseRequestLetter, {
    onSuccess: (x) => x.letter && onLetter(x.letter),
  })
  const c = r.check
  const requested = r.requestedRent?.amount ?? '0'
  const allowed = c?.allowed?.amount ?? '0'
  const cut = !!c && !c.void && Number(allowed) < Number(requested)
  const letters: (keyof typeof LETTER)[] =
    r.kind === '557b'
      ? ['index']
      : cut
        ? ['partial', 'reject', 'agree']
        : c?.void
          ? ['reject']
          : ['agree', 'reject']
  // The request as it is (the server replaces its fields with the request's).
  const base = (): MessageInitShape<typeof RequestFieldsSchema> => ({
    kind: r.kind,
    receivedOn: r.receivedOn,
    letterDate: r.letterDate,
    requestedRent: requested,
    requestedFrom: r.requestedFrom,
    basis: r.basis || undefined,
    landlordRef: r.landlordRef,
    indexOld: r.indexOld,
    indexNew: r.indexNew,
    note: r.note,
  })
  const set = (decision: Decision, agreed?: string) =>
    decide.mutate({
      id: r.id,
      request: { ...base(), decision, ...(agreed ? { agreedRent: agreed } : {}) },
    })
  const open = isOpenRequest(r)
  const failed = decide.error ?? remove.error ?? letter.error
  return (
    <div data-testid="rent-request">
      <Card
        title={`${t(`req.kind.${r.kind === '557b' ? '557b' : '558'}`)} · ${t('req.received', { date: fmt.date(r.receivedOn) })}`}
        level={3}
        actions={
          <StatusChip tone={open ? 'warn' : r.decision === Decision.REJECTED ? 'neutral' : 'ok'}>
            {t(`decision.${decisionName(r.decision)}`)}
          </StatusChip>
        }
      >
        <div className={s.request}>
          <div className={s.requestHead}>
            <strong>
              {t('req.asks', {
                from: c?.current ? fmt.money(c.current.amount) : '—',
                to: fmt.money(requested),
              })}
            </strong>
            {c?.increase && c.increasePct && (
              <span className={s.muted}>
                {t('req.increase', {
                  amount: fmt.money(c.increase.amount),
                  pct: fmt.number(Number(c.increasePct)),
                })}
              </span>
            )}
          </div>
          {c && (
            <ul className={s.facts}>
              {c.replyBy && open && (
                <li data-testid="rent-reply-by">
                  <strong>{t('req.replyBy', { date: fmt.date(c.replyBy) })}</strong>
                  {c.sueBy && (
                    <span className={s.muted}>
                      {' '}
                      · {t('req.sueBy', { date: fmt.date(c.sueBy) })}
                    </span>
                  )}
                </li>
              )}
              {c.owedFrom && <li>{t('req.owedFrom', { date: fmt.date(c.owedFrom) })}</li>}
              {c.capLimit && c.capBase && (
                <li>
                  {t('req.cap', {
                    pct: fmt.number(Number(c.capPct)),
                    base: fmt.money(c.capBase.amount),
                    date: fmt.date(c.capBaseDate),
                    limit: fmt.money(c.capLimit.amount),
                  })}
                </li>
              )}
              {c.refLimit && c.refPerM2 && c.requestedPerM2 && (
                <li>
                  {t('req.ref', {
                    per: fmt.number(Number(c.refPerM2), 2),
                    src: c.refSource === 'own' ? t('req.ref.own') : t('req.ref.mid'),
                    limit: fmt.money(c.refLimit.amount),
                    asked: fmt.amount(Number(c.requestedPerM2), 2),
                  })}
                </li>
              )}
              {c.upperLimit && <li>{t('req.upper', { limit: fmt.money(c.upperLimit.amount) })}</li>}
              {c.indexLimit && <li>{t('req.index', { limit: fmt.money(c.indexLimit.amount) })}</li>}
              {c.issues.map((x) => (
                <li key={x} className={s.warn} data-testid="rent-issue">
                  {issueText(t, x)}
                </li>
              ))}
              <li>
                <strong data-testid="rent-allowed">
                  {c.void ? t('req.void') : t('req.allowed', { amount: fmt.money(allowed) })}
                </strong>
              </li>
            </ul>
          )}
          <div className={s.actions}>
            {open ? (
              <>
                {cut && (
                  <Button
                    variant="pri"
                    isDisabled={decide.isPending}
                    onPress={() => set(Decision.PARTIAL, allowed)}
                    data-testid="rent-req-partial"
                  >
                    {t('req.partial', { amount: fmt.money(allowed) })}
                  </Button>
                )}
                {!c?.void && (
                  <Button
                    variant={cut ? 'default' : 'pri'}
                    isDisabled={decide.isPending}
                    onPress={() => set(Decision.AGREED)}
                    data-testid="rent-req-agree"
                  >
                    {t('req.agree')}
                  </Button>
                )}
                <Button
                  isDisabled={decide.isPending}
                  onPress={() => set(Decision.REJECTED)}
                  data-testid="rent-req-reject"
                >
                  {t('req.reject')}
                </Button>
              </>
            ) : (
              <Button
                variant="ghost"
                isDisabled={decide.isPending}
                onPress={() => set(Decision.OPEN)}
              >
                {t('req.reopen')}
              </Button>
            )}
            {r.isMine && (
              <Button
                variant="ghost"
                isDisabled={remove.isPending}
                onPress={() =>
                  confirm({
                    title: t('confirm.request', { date: fmt.date(r.receivedOn) }),
                    icon: <Icon name="trash" />,
                    onConfirm: () => remove.mutateAsync({ id: r.id }),
                  })
                }
              >
                {t('form.delete')}
              </Button>
            )}
          </div>
          <div className={s.letters}>
            <span className={s.muted}>{t('req.letters')}</span>
            {letters.map((k) => (
              <Button
                key={k}
                size="sm"
                variant="ghost"
                icon={<Icon name="mail" size={14} />}
                isDisabled={letter.isPending}
                onPress={() => letter.mutate({ id: r.id, kind: LETTER[k] })}
                data-testid={`rent-letter-${k}`}
              >
                {t(`letter.${k}`)}
              </Button>
            ))}
          </div>
          {failed && (
            <div className="notice error" role="alert">
              {t('failed', { reason: errorText(failed) })}
            </div>
          )}
        </div>
      </Card>
      {dialog}
    </div>
  )
}

// The Kaltmiete history, newest first: a step the bank showed waits to be named (what it was and
// the Kaltmiete then); steps added by hand can be deleted.
function Steps({
  t,
  l,
  onName,
  onAddStep,
  onAddRequest,
}: {
  t: T
  l: Lease
  onName: (s: Step) => void
  onAddStep: () => void
  onAddRequest: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateRent()
  const remove = useMutation(RentService.method.deleteStep, { onSettled: () => invalidate() })
  const steps = [...l.steps].sort((a, b) => b.from.localeCompare(a.from))
  const prevNet = (i: number) => steps.slice(i + 1).find((x) => x.net)?.net
  const del = (x: Step, title: string) =>
    confirm({
      title,
      icon: <Icon name="trash" />,
      onConfirm: () => remove.mutateAsync({ id: x.id }),
    })
  return (
    <>
      <RecordList<Step>
        label={t('steps.title')}
        testId="rent-steps"
        rowTestId="rent-step"
        rows={steps}
        rowKey={(x) => x.id}
        rowName={(x) => fmt.date(x.from)}
        titleLabel={t('stepform.from')}
        title={(x) => fmt.date(x.from)}
        sub={(x) =>
          x.status === StepStatus.PROPOSED
            ? t('steps.proposed')
            : `${t(`step.${stepKind(x.kind)}`)}${x.source === StepSource.REQUEST ? ` · ${t('source.request')}` : ''}`
        }
        columns={[
          {
            id: 'net',
            label: t('stepform.net'),
            width: 'md',
            align: 'end',
            render: (x) =>
              x.net ? (
                <Amount value={x.net.amount} currency="EUR" tone="none" />
              ) : x.gross ? (
                <span className={s.muted}>
                  {t('steps.gross', { amount: fmt.money(x.gross.amount) })}
                </span>
              ) : (
                '—'
              ),
          },
          {
            id: 'growth',
            label: t('steps.growth'),
            width: 'sm',
            align: 'end',
            priority: 'low',
            render: (x) => {
              const i = steps.indexOf(x)
              const before = prevNet(i)
              if (!x.net || !before || num(before) === 0) return '—'
              const pct = ((num(x.net) - num(before)) / num(before)) * 100
              return `${pct >= 0 ? '+' : ''}${fmt.number(pct, 1)} %`
            },
          },
        ]}
        onOpen={(id) => {
          const x = steps.find((y) => y.id === id)
          if (x?.status === StepStatus.PROPOSED) onName(x)
        }}
        tone={(x) => (x.status === StepStatus.PROPOSED ? 'agent' : undefined)}
        decisions={(x) =>
          x.status === StepStatus.PROPOSED
            ? [
                {
                  label: t('act.name'),
                  primary: true,
                  testId: 'rent-step-name',
                  onPress: () => onName(x),
                },
                {
                  label: t('steps.dismiss'),
                  isDisabled: remove.isPending,
                  onPress: () => remove.mutate({ id: x.id }),
                },
              ]
            : undefined
        }
        menu={(x) =>
          x.status !== StepStatus.PROPOSED && x.source !== StepSource.REQUEST && x.isMine ? (
            <MenuButton label={t('row.actions')} iconOnly size="sm">
              <MenuItem
                tone="danger"
                onAction={() => del(x, t('confirm.step', { date: fmt.date(x.from) }))}
              >
                {t('form.delete')}
              </MenuItem>
            </MenuButton>
          ) : null
        }
        toolbar={
          <div className={s.actions}>
            <Button
              size="sm"
              icon={<Icon name="mail" size={16} />}
              onPress={onAddRequest}
              data-testid="rent-req-add"
            >
              {t('req.add')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              icon={<Icon name="plus" size={16} />}
              onPress={onAddStep}
              data-testid="rent-step-add"
            >
              {t('steps.add')}
            </Button>
          </div>
        }
        {...(steps.length === 0 ? { status: <p className={s.empty}>{t('steps.empty')}</p> } : {})}
        foot={
          l.rentKind === RentKind.INDEX
            ? t('steps.footIndex')
            : t('steps.foot', { n: steps.length })
        }
      />
      {remove.error && (
        <div className="notice error" role="alert">
          {t('failed', { reason: errorText(remove.error) })}
        </div>
      )}
      {dialog}
    </>
  )
}

function stepKind(k: string) {
  return (
    ['start', '558', '557a', '557b', '559', '560', 'agreement', 'other'].includes(k) ? k : 'unknown'
  ) as 'start' | '558' | '557a' | '557b' | '559' | '560' | 'agreement' | 'other' | 'unknown'
}

function decisionName(d: Decision): 'open' | 'agreed' | 'partial' | 'rejected' {
  switch (d) {
    case Decision.AGREED:
      return 'agreed'
    case Decision.PARTIAL:
      return 'partial'
    case Decision.REJECTED:
      return 'rejected'
    default:
      return 'open'
  }
}

const ISSUES = [
  'excluded_index',
  'excluded_staffel',
  'sperrfrist',
  'early_after_start',
  'wait_15',
  'early_effective',
  'over_cap',
  'over_ref',
  'over_upper',
  'no_area',
  'no_ref',
  'no_history',
  'not_index',
  'index_too_soon',
  'over_index',
  'no_index',
  'staffel_gap',
  'mpb_over',
  'ruege_late',
] as const

function issueText(t: T, x: string): string {
  return (ISSUES as readonly string[]).includes(x) ? t(`issue.${x as (typeof ISSUES)[number]}`) : x
}
