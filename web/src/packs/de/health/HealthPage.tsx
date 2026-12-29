import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useDensity } from '../../../app/density.tsx'
import { param, useUrlState } from '../../../app/useUrlState.ts'
import { PapersHeader } from '../../../components/papers/PapersHeader.tsx'
import type { Money } from '../../../gen/lifeholder/common/v1/money_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Icon } from '../../../ui/icons.tsx'
import { Button, IconButton } from '../../../ui/kit/Button.tsx'
import { Card } from '../../../ui/kit/Card.tsx'
import { Chip, StatusChip } from '../../../ui/kit/Chip.tsx'
import { useConfirm } from '../../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordNav } from '../../../ui/kit/RecordDrawer.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../../ui/kit/RecordTracker.tsx'
import { EntryForm, ProfileForm } from './forms.tsx'
import s from './health.module.css'
import { messages } from './i18n.ts'
import {
  type Entry,
  EntrySource,
  EntryStatus,
  HealthService,
  kindName,
  type Overview,
  todayIso,
  useInvalidateHealth,
  type Zusatz,
} from './queries.ts'

type T = TFunction<MessageKey<typeof messages>>

// year 0 is «this year», read on every render: a tab left open over New Year moves on with the
// calendar instead of keeping the year the page was loaded in.
const schema = {
  year: param.int({ fallback: 0, min: 2000, max: 2100 }),
  entry: param.string({ max: 64 }),
  add: param.flag(),
  edit: param.flag(),
  settings: param.flag(),
}

// «Бумаги и дела → Здоровье» (§9.27) on lifeholder.health.v1, as the hubs' record tracker: the
// caller's Krankenkasse, private to them (the header says «Только мои»). On top what needs a hand —
// a calendar visit to confirm, the bonus booklet to hand in, the dentist for the Bonusheft, the
// Sonderkündigungsrecht after a rise — and the figures; then the year's bonus programme activities by
// month, each in a drawer (?entry=<id>); beside them the Zusatzbeitrag the payslips imply with its
// months, the bonus year's hand-in and payout, and the parameters by year.
export function HealthPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const now = new Date().getFullYear()
  const year = p.year || now
  const goYear = (y: number) => set({ year: y === now ? 0 : y })
  const q = useQuery(HealthService.method.getHealthOverview, { year })
  const check = useMutation(HealthService.method.checkHealth)
  const invalidate = useInvalidateHealth()
  const update = useMutation(HealthService.method.updateHealthEntry, {
    onSettled: () => void invalidate(),
  })
  const o = q.data?.overview
  const entries = (o?.entries ?? [])
    .filter((e) => e.status !== EntryStatus.DISMISSED)
    .sort((a, b) => b.doneOn.localeCompare(a.doneOn))
  const ids = entries.map((e) => e.id)
  const at = p.entry ? ids.indexOf(p.entry) : -1
  const nav = {
    onPrev: at > 0 ? () => set({ entry: ids[at - 1] ?? '' }) : undefined,
    onNext: at >= 0 && at < ids.length - 1 ? () => set({ entry: ids[at + 1] ?? '' }) : undefined,
    ...(at >= 0 ? { index: at, total: ids.length } : {}),
  }
  const open = p.entry ? entries.find((e) => e.id === p.entry) : undefined
  const decide = (e: Entry, status: EntryStatus) => update.mutate({ id: e.id, status })

  const status = q.isPending ? (
    <Skeleton rows={4} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : entries.length === 0 ? (
    <p className={s.empty}>
      {o?.profile?.bonusProgramme ? t('bonus.empty', { year }) : t('bonus.off')}
    </p>
  ) : undefined
  // With the programme off the activities already recorded (or proposed from the calendar) stay in
  // the list to confirm, dismiss or delete; only adding new ones waits for the programme.
  const off = !!o && !o.profile?.bonusProgramme

  return (
    <div className={s.page} data-testid="health-page">
      <PapersHeader>
        <span className={s.year}>
          <IconButton
            label={t('year.prev')}
            icon={<Icon name="chevronLeft" size={16} />}
            onPress={() => goYear(year - 1)}
          />
          <strong data-testid="health-year">{year}</strong>
          <IconButton
            label={t('year.next')}
            icon={<Icon name="chevron" size={16} />}
            onPress={() => goYear(year + 1)}
          />
        </span>
        <Button
          variant="ghost"
          onPress={() => set({ settings: true })}
          data-testid="health-settings-open"
        >
          {t('act.settings')}
        </Button>
        <Button
          variant="pri"
          isDisabled={!o?.profile?.bonusProgramme}
          onPress={() => set({ add: true })}
          data-testid="health-add"
        >
          <Icon name="plus" size={16} />
          {t('act.add')}
        </Button>
      </PapersHeader>
      <p className={s.lead}>{t('page.lead')}</p>
      <RecordTracker
        testId="health-tracker"
        actions={
          <ActionStrip
            items={o ? actionItems(t, o, fmt.date, set, decide, update.isPending) : []}
            onCheck={() => check.mutate({})}
            checking={check.isPending}
            checkLabel={check.isSuccess ? t('check.queued') : t('check.now')}
            testId="health-actions"
          />
        }
        kpis={o && <Kpis t={t} o={o} />}
        list={
          <RecordList<Entry>
            label={t('list.label')}
            testId="health-entries"
            rowTestId="health-entry"
            rows={entries}
            rowKey={(e) => e.id}
            rowName={(e) => t(`kind.${kindName(e.kind)}`)}
            titleLabel={t('col.what')}
            title={(e) => t(`kind.${kindName(e.kind)}`)}
            sub={(e) => e.title}
            lead={() => <Icon name="heart" size={16} />}
            groupBy={{ date: (e) => e.doneOn, unit: 'month' }}
            columns={[
              {
                id: 'date',
                label: t('dr.date'),
                width: 'md',
                render: (e) => <span className={s.num}>{fmt.date(e.doneOn)}</span>,
              },
              {
                id: 'source',
                label: t('col.source'),
                width: 'md',
                priority: 'low',
                render: (e) =>
                  e.status === EntryStatus.PROPOSED ? (
                    <Chip tone="agent">{t('bonus.proposed')}</Chip>
                  ) : (
                    <span className={s.muted}>
                      {e.source === EntrySource.CALENDAR
                        ? t('source.calendar')
                        : t('source.manual')}
                    </span>
                  ),
              },
            ]}
            openId={p.entry || null}
            onOpen={(id) => set({ entry: id })}
            decisions={(e) =>
              e.status === EntryStatus.PROPOSED
                ? [
                    {
                      label: t('bonus.confirm'),
                      primary: true,
                      isDisabled: update.isPending,
                      testId: 'health-entry-confirm',
                      onPress: () => decide(e, EntryStatus.CONFIRMED),
                    },
                    {
                      label: t('bonus.dismiss'),
                      isDisabled: update.isPending,
                      testId: 'health-entry-dismiss',
                      onPress: () => decide(e, EntryStatus.DISMISSED),
                    },
                  ]
                : undefined
            }
            tone={(e) => (e.status === EntryStatus.PROPOSED ? 'agent' : undefined)}
            density={{ value: density, onChange: setDensity }}
            {...(status ? { status } : {})}
            foot={
              off && entries.length > 0
                ? `${t('list.foot', { n: entries.length })} · ${t('bonus.off')}`
                : t('list.foot', { n: entries.length })
            }
          />
        }
        aside={o && <Aside t={t} o={o} />}
      />
      {p.entry && o && !p.edit && (
        <EntryDrawer
          t={t}
          entry={open}
          nav={nav}
          onEdit={() => set({ edit: true })}
          onClose={() => set({ entry: '' })}
        />
      )}
      <EntryForm
        open={p.add || (p.edit && !!open)}
        entry={p.add ? null : (open ?? null)}
        year={year}
        onClose={() => set({ add: false, edit: false })}
      />
      <ProfileForm open={p.settings} o={o} onClose={() => set({ settings: false })} />
    </div>
  )
}

function money(fmt: { money: (a: string, c?: string) => string }, m: Money | undefined): string {
  return fmt.money(m?.amount ?? '0', m?.currency || 'EUR')
}

function usePct() {
  const { fmt } = useLocale()
  return (v: string) => `${fmt.number(Number(v), 2)} %`
}

function actionItems(
  t: T,
  o: Overview,
  date: (v: string) => string,
  set: (p: { add?: boolean; settings?: boolean }) => void,
  decide: (e: Entry, s: EntryStatus) => void,
  busy: boolean,
): ActionItem[] {
  const out: ActionItem[] = []
  const today = todayIso()
  for (const e of o.entries) {
    if (e.status !== EntryStatus.PROPOSED) continue
    out.push({
      id: `p-${e.id}`,
      chip: { label: t('due.proposed'), tone: 'agent' },
      text: `${t(`kind.${kindName(e.kind)}`)} · ${date(e.doneOn)}${e.title ? ` · ${e.title}` : ''}`,
      action: {
        label: t('bonus.confirm'),
        isDisabled: busy,
        onPress: () => decide(e, EntryStatus.CONFIRMED),
      },
      dismiss: {
        label: t('bonus.dismiss'),
        isDisabled: busy,
        onPress: () => decide(e, EntryStatus.DISMISSED),
      },
    })
  }
  // A finished programme year waits to be handed in.
  if (
    o.profile?.bonusProgramme &&
    !o.bonus?.submittedOn &&
    o.deadline &&
    o.year < new Date().getFullYear()
  ) {
    out.push({
      id: 'bonus',
      chip: {
        label: t('due.bonus', { date: date(o.deadline) }),
        tone: o.deadline < today ? 'danger' : 'warn',
      },
      text: t('bonus.title', { year: o.year }),
      action: {
        label: t('due.open'),
        onPress: () => document.getElementById('health-bonus')?.scrollIntoView(),
      },
    })
  }
  if (o.profile?.bonusheft && !o.dentistOn) {
    out.push({
      id: 'heft',
      chip: { label: t('due.heft'), tone: 'warn' },
      text: t('heft.missing', { year: o.year }),
      // Activities are recorded only while the programme is on.
      action: o.profile.bonusProgramme
        ? { label: t('act.add'), onPress: () => set({ add: true }) }
        : { label: t('act.settings'), onPress: () => set({ settings: true }) },
    })
  }
  const z = o.zusatz
  if (z?.rose && z.specialRightUntil && z.specialRightUntil >= today) {
    out.push({
      id: 'special',
      urgent: true,
      chip: { label: t('due.special', { date: date(z.specialRightUntil) }), tone: 'danger' },
      text: t('zusatz.title'),
      action: {
        label: t('due.open'),
        onPress: () => document.getElementById('health-zusatz')?.scrollIntoView(),
      },
    })
  }
  return out
}

function Kpis({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const pct = usePct()
  const z = o.zusatz
  const cur = z?.current
  const count = o.entries.filter((e) => e.status === EntryStatus.CONFIRMED).length
  const items: Kpi[] = [
    {
      id: 'zusatz',
      label: t('kpi.zusatz'),
      value: <span data-testid="health-zusatz-current">{cur ? pct(cur.zusatz) : '—'}</span>,
      ...(cur && z
        ? {
            sub: z.aboveAverage ? t('zusatz.above') : t('zusatz.atOrBelow'),
            ...(z.aboveAverage ? { tone: 'warn' as const } : {}),
          }
        : {}),
    },
    {
      id: 'change',
      label: t('kpi.change'),
      value: z?.previous ? money(fmt, z.perYearChange) : '—',
      ...(z?.previous
        ? {
            sub: z.rose
              ? t('zusatz.rose', { prev: pct(z.previous) })
              : t('zusatz.fell', { prev: pct(z.previous) }),
            ...(z.rose ? { tone: 'danger' as const } : {}),
          }
        : {}),
    },
    {
      id: 'entries',
      label: `${t('kpi.entries')} ${o.year}`,
      value: o.profile?.bonusProgramme || count > 0 ? String(count) : t('kpi.off'),
      ...(!o.profile?.bonusProgramme && count > 0 ? { sub: t('kpi.off') } : {}),
    },
    {
      id: 'heft',
      label: t('kpi.heft'),
      value: o.dentistOn
        ? t('kpi.heftDone')
        : o.profile?.bonusheft
          ? t('kpi.heftMissing')
          : t('kpi.off'),
      ...(o.dentistOn ? { sub: fmt.date(o.dentistOn) } : {}),
    },
  ]
  return <KpiStrip label={t('kpi.label')} items={items} columns={4} />
}

function Aside({ t, o }: { t: T; o: Overview }) {
  return (
    <div className={s.aside}>
      {o.zusatz && <ZusatzCard t={t} z={o.zusatz} />}
      {o.profile?.bonusProgramme && <BonusCard t={t} o={o} />}
      <ParamsCard t={t} o={o} />
    </div>
  )
}

// monthLabel shows «MM.YYYY» from an ISO date using the locale's date format minus the day.
function monthLabel(iso: string, date: (v: string) => string): string {
  return date(iso).replace(/^\d{2}[./]/, '')
}

function ZusatzCard({ t, z }: { t: T; z: Zusatz }) {
  const { fmt } = useLocale()
  const pct = usePct()
  const today = todayIso()
  const cur = z.current
  return (
    <section id="health-zusatz" data-testid="health-zusatz">
      <Card title={t('zusatz.title')} level={2}>
        {!cur ? (
          <p className={s.muted}>{t('zusatz.none')}</p>
        ) : (
          <div className={s.stack}>
            <p className={s.rate}>
              <span className={s.big}>{pct(cur.zusatz)}</span>
              {z.since && (
                <span className={s.muted}>
                  {t('zusatz.since', { month: monthLabel(z.since, fmt.date) })}
                </span>
              )}
            </p>
            <p className={s.chips}>
              <StatusChip tone={z.aboveAverage ? 'warn' : 'ok'}>
                {z.aboveAverage ? t('zusatz.above') : t('zusatz.atOrBelow')}
              </StatusChip>
              {z.previous && (
                <span data-testid="health-zusatz-change">
                  <Chip tone={z.rose ? 'danger' : 'neutral'}>
                    {z.rose
                      ? t('zusatz.rose', { prev: pct(z.previous) })
                      : t('zusatz.fell', { prev: pct(z.previous) })}
                  </Chip>
                </span>
              )}
            </p>
            <dl className={s.kv}>
              <div>
                <dt>
                  {z.averageKnown
                    ? t('zusatz.average', { year: z.averageYear })
                    : t('zusatz.averageEstimated', { year: z.averageYear })}
                </dt>
                <dd className={s.num}>{pct(z.average)}</dd>
              </div>
              <div>
                <dt>{t('zusatz.vsAverage')}</dt>
                <dd className={s.num}>
                  {t('zusatz.perYear', { amount: money(fmt, z.perYearVsAverage) })}
                </dd>
              </div>
              {z.previous && (
                <div>
                  <dt>{t('zusatz.change')}</dt>
                  <dd className={s.num} data-testid="health-zusatz-peryear">
                    {t('zusatz.perYear', { amount: money(fmt, z.perYearChange) })}
                  </dd>
                </div>
              )}
            </dl>
            <p className={s.muted}>
              {t('zusatz.employeeRate', {
                rate: `${fmt.number(Number(cur.employeeRate), 3)} %`,
                base: money(fmt, cur.base),
              })}
              {cur.capped ? ` ${t('zusatz.capped')}` : ''}
            </p>
            {z.rose && z.specialRightUntil && z.membershipEnds && (
              <p className={s.notice} data-testid="health-zusatz-special">
                {z.specialRightUntil >= today
                  ? t('zusatz.special', {
                      until: fmt.date(z.specialRightUntil),
                      ends: fmt.date(z.membershipEnds),
                    })
                  : t('zusatz.specialOver', { until: fmt.date(z.specialRightUntil) })}
              </p>
            )}
            <p className={s.muted}>{t('zusatz.neutral')}</p>
            <details className={s.details}>
              <summary>{t('zusatz.history')}</summary>
              <table className={s.table}>
                <thead>
                  <tr>
                    <th>{t('zusatz.month')}</th>
                    <th className={s.r}>{t('zusatz.rate')}</th>
                    <th className={s.r}>{t('zusatz.kv')}</th>
                  </tr>
                </thead>
                <tbody>
                  {[...z.months].reverse().map((m) => (
                    <tr key={m.period}>
                      <td>{monthLabel(m.period, fmt.date)}</td>
                      <td className={s.r}>{pct(m.zusatz)}</td>
                      <td className={s.r}>{money(fmt, m.kv)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {z.skipped > 0 && <p className={s.muted}>{t('zusatz.skipped', { n: z.skipped })}</p>}
            </details>
          </div>
        )}
      </Card>
    </section>
  )
}

// The bonus year: handed in or by when, «сдано сегодня» and the payout found in the statements.
function BonusCard({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateHealth()
  const save = useMutation(HealthService.method.saveHealthBonusYear, {
    onSettled: () => void invalidate(),
  })
  const bonus = o.bonus
  return (
    <section id="health-bonus" data-testid="health-bonus">
      <Card title={t('bonus.title', { year: o.year })} level={2}>
        <div className={s.stack}>
          <p className={s.line}>
            {bonus?.submittedOn ? (
              <StatusChip tone="ok">
                {t('bonus.submitted', { date: fmt.date(bonus.submittedOn) })}
              </StatusChip>
            ) : (
              <StatusChip tone="neutral">
                {t('bonus.deadline', { date: fmt.date(o.deadline) })}
              </StatusChip>
            )}
          </p>
          <div>
            <Button
              size="sm"
              variant="ghost"
              isDisabled={save.isPending}
              onPress={() =>
                save.mutate({
                  year: o.year,
                  ...(bonus?.submittedOn ? {} : { submittedOn: todayIso() }),
                })
              }
              data-testid="health-bonus-submit"
            >
              {bonus?.submittedOn ? t('bonus.unmarkSubmitted') : t('bonus.markSubmitted')}
            </Button>
          </div>
          <p className={s.muted} data-testid="health-bonus-payout">
            {bonus?.payoutAmount && bonus.paidOn
              ? `${t('bonus.paid', { amount: money(fmt, bonus.payoutAmount), date: fmt.date(bonus.paidOn) })}${
                  bonus.payoutManual ? ` ${t('bonus.paidManual')}` : ''
                }`
              : t('bonus.notPaid')}
          </p>
          {save.isError && (
            <p className={s.error} role="alert">
              {t('failed', { reason: errorText(save.error) })}
            </p>
          )}
        </div>
      </Card>
    </section>
  )
}

function ParamsCard({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const pct = usePct()
  return (
    <details className={s.params}>
      <summary>{t('params.title')}</summary>
      <table className={s.table}>
        <thead>
          <tr>
            <th>{t('params.year')}</th>
            <th className={s.r}>{t('params.average')}</th>
            <th className={s.r}>{t('params.bbg')}</th>
          </tr>
        </thead>
        <tbody>
          {o.params.map((x) => (
            <tr key={x.year} title={x.source}>
              <td>{x.year}</td>
              <td className={s.r}>{pct(x.averageZusatz)}</td>
              <td className={s.r}>{money(fmt, x.kvBbgMonth)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </details>
  )
}

function EntryDrawer({
  t,
  entry,
  nav,
  onEdit,
  onClose,
}: {
  t: T
  entry: Entry | undefined
  nav: RecordNav
  onEdit: () => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateHealth()
  const { confirm, dialog } = useConfirm()
  const remove = useMutation(HealthService.method.deleteHealthEntry, {
    onSettled: () => void invalidate(),
  })
  const common = {
    open: true,
    onClose,
    kind: t('dr.kind'),
    icon: 'heart' as const,
    nav,
    testId: 'health-drawer',
    closeTestId: 'health-drawer-close',
  }
  if (!entry) return <RecordDrawer {...common} status={<p className={s.muted}>{t('dr.gone')}</p>} />
  const name = t(`kind.${kindName(entry.kind)}`)
  return (
    <RecordDrawer
      {...common}
      title={name}
      meta={
        entry.status === EntryStatus.PROPOSED ? (
          <Chip tone="agent">{t('bonus.proposed')}</Chip>
        ) : undefined
      }
      status={
        <div className={s.stack}>
          <dl className={s.kv}>
            <div>
              <dt>{t('dr.date')}</dt>
              <dd>{fmt.date(entry.doneOn)}</dd>
            </div>
            <div>
              <dt>{t('dr.note')}</dt>
              <dd>{entry.title || '—'}</dd>
            </div>
            <div>
              <dt>{t('dr.source')}</dt>
              <dd>
                {entry.source === EntrySource.CALENDAR ? t('source.calendar') : t('source.manual')}
              </dd>
            </div>
          </dl>
          {remove.isError && (
            <p className={s.error} role="alert">
              {t('failed', { reason: errorText(remove.error) })}
            </p>
          )}
        </div>
      }
      footer={
        <div className={s.footRow}>
          <Button
            variant="ghost"
            isDisabled={remove.isPending}
            onPress={() =>
              void confirm({
                title: t('bonus.confirmDelete', {
                  name: entry.title || name,
                  date: fmt.date(entry.doneOn),
                }),
                tone: 'danger',
                confirmLabel: t('bonus.delete'),
                onConfirm: async () => {
                  await remove.mutateAsync({ id: entry.id })
                  onClose()
                },
              })
            }
            data-testid="health-entry-delete"
          >
            {t('bonus.delete')}
          </Button>
          <span className={s.grow} />
          <Button variant="pri" onPress={onEdit} data-testid="health-entry-edit">
            {t('dr.edit')}
          </Button>
          {dialog}
        </div>
      }
    />
  )
}
