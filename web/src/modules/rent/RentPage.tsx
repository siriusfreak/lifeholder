import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { type Letter, LetterSheet } from '../../components/obligations/LetterSheet.tsx'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import {
  type GetRentResponse,
  type Lease,
  LeaseAction,
  LeaseStatus,
  type Step,
} from '../../gen/lifeholder/rent/v1/rent_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { type ActionItem, ActionStrip } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { ContractView } from './ContractView.tsx'
import { LeaseForm, type LeaseSeed, StepForm } from './forms.tsx'
import { IncreasesView } from './IncreasesView.tsx'
import { messages } from './i18n.ts'
import { NkView } from './NkView.tsx'
import {
  isOpenRequest,
  leaseName,
  num,
  objectable,
  pickLease,
  proposedSteps,
  RentService,
  todayISO,
  useInvalidateRent,
} from './queries.ts'
import s from './rent.module.css'

export type T = TFunction<MessageKey<typeof messages>>

const VIEWS = ['contract', 'increases', 'nk'] as const
export type View = (typeof VIEWS)[number]

// The tab (?view=), the tenancy shown (?lease=, when there are several), the Nebenkosten
// statement open in its drawer (?st=) and the new-tenancy form (?add=1).
const schema = {
  view: param.oneOf(VIEWS, 'contract'),
  lease: param.string({ max: 64 }),
  st: param.string({ max: 64 }),
  add: param.flag(),
}

// «Аренда» (obligations-rent.html, PLAN §3 stage 4) on lifeholder.rent.v1: what needs doing on top
// (an answer to the landlord, a step the bank showed, an objection to Nebenkosten, a Rüge), then
// three tabs: Договор (the tenancy, its payments, the Mietpreisbremse), Повышения (the landlord's
// letters with the checks and the Kaltmiete history) and Nebenkosten (the statements, each in a
// drawer). Adding and changing happen in FormDrawers; the letters to send open in a drawer too.
export function RentPage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const q = useQuery(RentService.method.getRent, {})
  const check = useMutation(RentService.method.checkRent)
  const [seed, setSeed] = useState<LeaseSeed | undefined>(undefined)
  const [naming, setNaming] = useState<Step | null>(null)
  const [letter, setLetter] = useState<Letter | null>(null)
  const leases = (q.data?.leases ?? []).filter((l) => l.status !== LeaseStatus.DISMISSED)
  const lease = pickLease(leases, p.lease)
  const view = (v: View) => set({ view: v })

  return (
    <div className={s.page} data-testid="rent-page">
      <ObligationsHeader>
        <Button data-testid="rent-add" onPress={() => set({ add: true })}>
          <Icon name="plus" size={16} />
          {t('add')}
        </Button>
      </ObligationsHeader>
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <>
          <Actions
            t={t}
            data={q.data}
            checking={check.isPending}
            checked={check.isSuccess}
            onCheck={() => check.mutate({})}
            onView={view}
            onStatement={(id) => set({ view: 'nk', st: id })}
            onName={setNaming}
            onSeed={(x) => {
              setSeed(x)
              set({ add: true })
            }}
            onLetter={setLetter}
          />
          <div className={s.bar}>
            <SegmentedControl<View>
              label={t('view.label')}
              value={p.view}
              onChange={view}
              options={[
                { value: 'contract', label: t('view.contract') },
                {
                  value: 'increases',
                  label: t('view.increases'),
                  count: lease
                    ? lease.requests.filter(isOpenRequest).length + proposedSteps(lease).length
                    : 0,
                },
                {
                  value: 'nk',
                  label: t('view.nk'),
                  count: q.data.statements.filter((x) => objectable(x, todayISO())).length,
                },
              ]}
            />
            {leases.length > 1 && lease && (
              // A list, not segments: tenancy names are long, and two of them did not fit a phone.
              <span className={s.leasePick}>
                <Select<string>
                  aria-label={t('view.lease')}
                  value={lease.id}
                  onChange={(id) => id !== null && set({ lease: id })}
                  options={leases.map((l) => ({ id: l.id, label: leaseName(l, t('page.title')) }))}
                  data-testid="rent-lease-pick"
                />
              </span>
            )}
          </div>
          {p.view === 'contract' &&
            (lease ? (
              <ContractView t={t} lease={lease} onLetter={setLetter} />
            ) : (
              <p className={s.empty} data-testid="rent-empty">
                {t('empty')}
              </p>
            ))}
          {p.view === 'increases' &&
            (lease ? (
              <IncreasesView t={t} lease={lease} onLetter={setLetter} onName={setNaming} />
            ) : (
              <p className={s.empty}>{t('empty')}</p>
            ))}
          {p.view === 'nk' && (
            <NkView
              t={t}
              statements={q.data.statements}
              leases={leases}
              openId={p.st || null}
              onOpen={(id) => set({ st: id ?? '' })}
              onLetter={setLetter}
            />
          )}
        </>
      )}
      <LeaseForm
        key={seed ? 'seed' : 'new'}
        open={p.add}
        seed={seed}
        onClose={() => {
          setSeed(undefined)
          set({ add: false })
        }}
      />
      {lease && (
        <StepForm
          open={naming !== null}
          leaseId={naming?.leaseId ?? lease.id}
          step={naming ?? undefined}
          onClose={() => setNaming(null)}
        />
      )}
      <LetterSheet letter={letter} onClose={() => setLetter(null)} testId="rent-letter" />
    </div>
  )
}

// «Требует действия» over all tabs: a tenancy found to confirm, rent payments without a tenancy,
// a landlord's letter to answer, a bank step to name, a statement to object to, and a Rüge.
function Actions({
  t,
  data,
  checking,
  checked,
  onCheck,
  onView,
  onStatement,
  onName,
  onSeed,
  onLetter,
}: {
  t: T
  data: GetRentResponse
  checking: boolean
  checked: boolean
  onCheck: () => void
  onView: (v: View) => void
  onStatement: (id: string) => void
  onName: (s: Step) => void
  onSeed: (s: LeaseSeed) => void
  onLetter: (l: Letter) => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateRent()
  const status = useMutation(RentService.method.setLeaseStatus, { onSettled: () => invalidate() })
  const ruege = useMutation(RentService.method.buildRuegeLetter, {
    onSuccess: (r) => r.letter && onLetter(r.letter),
  })
  const today = todayISO()
  const soon = (d: string) => d <= addDays(today, 30)
  const items: ActionItem[] = []
  const money = (v: string | number, sign?: boolean) => (
    <Amount value={v} currency="EUR" tone="none" {...(sign ? { sign: 'always' as const } : {})} />
  )
  for (const l of data.leases) {
    const name = leaseName(l, t('page.title'))
    if (l.status === LeaseStatus.PROPOSED) {
      items.push({
        id: `lease-${l.id}`,
        chip: { label: t('status.proposed'), tone: 'agent' },
        text: `${name}${l.landlord && l.landlord !== name ? ` · ${l.landlord}` : ''}`,
        ...(l.outlook?.current ? { amount: money(l.outlook.current.amount) } : {}),
        action: {
          label: t('form.confirm'),
          isDisabled: status.isPending,
          onPress: () => status.mutate({ id: l.id, action: LeaseAction.CONFIRM }),
        },
        dismiss: {
          label: t('form.dismiss'),
          isDisabled: status.isPending,
          onPress: () => status.mutate({ id: l.id, action: LeaseAction.DISMISS }),
        },
      })
      continue
    }
    if (l.status !== LeaseStatus.ACTIVE) continue
    for (const r of l.requests.filter(isOpenRequest)) {
      const by = r.check?.replyBy
      items.push({
        id: `req-${r.id}`,
        urgent: by ? soon(by) : false,
        chip: by
          ? { label: t('act.until', { date: fmt.date(by) }), tone: soon(by) ? 'danger' : 'warn' }
          : { label: t('act.decision'), tone: 'info' },
        text: t('act.request', {
          kind: t(`req.kind.${r.kind === '557b' ? '557b' : '558'}`),
          to: fmt.money(r.requestedRent?.amount ?? '0'),
        }),
        ...(r.check?.increase ? { amount: money(r.check.increase.amount, true) } : {}),
        action: { label: t('act.open'), onPress: () => onView('increases') },
      })
    }
    for (const st of proposedSteps(l)) {
      items.push({
        id: `step-${st.id}`,
        chip: { label: t('act.bank'), tone: 'info' },
        text: t('act.step', { date: fmt.date(st.from) }),
        ...(st.gross ? { amount: money(st.gross.amount) } : {}),
        action: { label: t('act.name'), onPress: () => onName(st) },
      })
    }
    const m = l.mpb
    if (m?.over && !m.issues.includes('ruege_late')) {
      items.push({
        id: `mpb-${l.id}`,
        chip: { label: t('act.mpb'), tone: 'warn' },
        text: m.ruegeBy ? t('mpb.ruegeBy', { date: fmt.date(m.ruegeBy) }) : t('mpb.title'),
        ...(m.excess ? { amount: money(m.excess.amount) } : {}),
        action: {
          label: t('mpb.letter'),
          isDisabled: ruege.isPending,
          onPress: () => ruege.mutate({ id: l.id }),
        },
      })
    }
  }
  for (const st of data.statements) {
    if (!objectable(st, today) || !st.check?.objectionBy) continue
    items.push({
      id: `st-${st.id}`,
      urgent: soon(st.check.objectionBy),
      chip: {
        label: t('act.until', { date: fmt.date(st.check.objectionBy) }),
        tone: soon(st.check.objectionBy) ? 'danger' : 'warn',
      },
      text: t('act.statement', { title: st.title || t('st.title') }),
      ...(st.balance ? { amount: money(-num(st.balance), true) } : {}),
      action: { label: t('act.check'), onPress: () => onStatement(st.id) },
    })
  }
  for (const series of data.unmatched) {
    items.push({
      id: `series-${series.iban}`,
      chip: { label: t('act.payments'), tone: 'info' },
      text: t('act.unmatched', { name: series.name }),
      action: {
        label: t('unmatched.create'),
        onPress: () =>
          onSeed({
            title: series.name,
            landlord: series.name,
            landlordIban: series.iban,
            isShared: series.shared,
          }),
      },
    })
  }
  const failed = status.error ?? ruege.error
  return (
    <>
      {failed && (
        <div className="notice error" role="alert">
          {t('failed', { reason: errorText(failed) })}
        </div>
      )}
      <ActionStrip
        items={items}
        onCheck={onCheck}
        checking={checking}
        checkLabel={checked ? t('check.queued') : t('check.now')}
        testId="rent-actions"
      />
    </>
  )
}

export function addDays(iso: string, days: number): string {
  const d = new Date(`${iso}T12:00:00`)
  d.setDate(d.getDate() + days)
  return todayISO(d)
}

export type { Lease }
