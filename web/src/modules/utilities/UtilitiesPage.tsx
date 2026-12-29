import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMutation as useTask } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { ApiError } from '../../api/client.ts'
import { useDensity } from '../../app/density.tsx'
import { formatOpen, OPEN_PARAM } from '../../app/links.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import {
  ContractStatus,
  type GetUtilitiesResponse,
  Kind,
  type LetterView,
} from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { ContractForm, ReadingForm } from './forms.tsx'
import { messages } from './i18n.ts'
import { UTILITIES_PLAN_KINDS } from './kinds.ts'
import { dedupeLetters } from './letterDiff.ts'
import { MeterDrawer, type MeterTab } from './MeterDrawer.tsx'
import {
  abschlag,
  currentContract,
  kindName,
  lastReading,
  type MeterRow,
  meterRows,
  num,
  openStep,
  openSwitches,
  type RowState,
  rowState,
  type ScanResult,
  scanPhoto,
  sourceName,
  todayISO,
  UtilityService,
  unitName,
  useInvalidateUtilities,
  yearUnits,
} from './queries.ts'
import { LetterForm, SwitchTimeline } from './Switch.tsx'
import s from './utilities.module.css'

export type T = TFunction<MessageKey<typeof messages>>

const SHOW = ['all', 'reading', 'mine'] as const
type Show = (typeof SHOW)[number]

// The meter open in the drawer (?meter=<id>) and its tab, the list's filter and the new-contract
// form; a contract or a switch linked from elsewhere (?open=utility_contract:<id>) opens its meter.
const schema = {
  meter: param.string({ max: 80 }),
  tab: param.optionalOneOf(['readings', 'tariff', 'switch'] as const),
  show: param.oneOf(SHOW, 'all'),
  add: param.flag(),
  open: param.open(),
}

// «Коммуналка» (obligations-utilities.html, PLAN §3 stage 4) on lifeholder.utilities.v1: what
// needs doing on top (a short Abschlag, a reading due, a supplier's letter, a switch step), the
// Abschläge and the forecast, one row per meter with its last reading, its year and the Abschlag,
// and a drawer per meter with its readings, the tariff and the switch. Readings, contracts and
// prices are added in FormDrawers; a photo of the meter fills the reading form.
export function UtilitiesPage() {
  const t = useT(messages)
  const errorText = useDescribeError()
  const [p, set] = useUrlState(schema)
  const q = useQuery(UtilityService.method.getUtilities, {})
  const check = useMutation(UtilityService.method.checkUtilities)
  const [reading, setReading] = useState<{
    meterId?: string
    day?: string
    scan?: ScanResult
  } | null>(null)
  const [letter, setLetter] = useState<{ lv: LetterView; copies: string[] } | null>(null)
  const scan = useTask({ mutationFn: scanPhoto })
  const fileRef = useRef<HTMLInputElement>(null)
  const data = q.data
  const rows = useMemo(() => (data ? meterRows(data) : []), [data])
  // The server's record links (search, a task's source, MCP) still end in #contract-<id> or
  // #switch-<id>, the anchors of the old page: they become ?open= in place.
  const { hash, search } = useLocation()
  const navigate = useNavigate()
  useEffect(() => {
    const m = /^#(contract|switch)-([0-9A-Za-z-]{1,64})$/.exec(hash)
    if (!m) return
    const kind = m[1] === 'contract' ? 'utility_contract' : 'utility_switch'
    const q = new URLSearchParams(search)
    q.set(OPEN_PARAM, formatOpen({ kind, id: m[2] as string }))
    navigate({ search: `?${q}`, hash: '' }, { replace: true })
  }, [hash, search, navigate])
  // ?open=utility_contract:<id> or utility_switch:<id> (links.ts): the meter that holds it.
  useEffect(() => {
    if (!p.open || !data) return
    const ref = p.open
    if (ref.kind === 'utility_contract') {
      const row = rows.find((r) => r.contracts.some((c) => c.contract?.id === ref.id))
      if (row) set({ open: null, meter: row.id, tab: 'tariff' }, { replace: true })
    } else if (ref.kind === 'utility_switch') {
      const sw = data.switches.find((x) => x.switch?.id === ref.id)
      if (sw?.switch)
        set({ open: null, meter: sw.switch.meterId, tab: 'switch' }, { replace: true })
    }
  }, [p.open, data, rows, set])

  const onPhoto = (f: File) =>
    scan.mutate(f, {
      onSuccess: (r) => setReading({ scan: r, ...(r.meter_id ? { meterId: r.meter_id } : {}) }),
      // The digits could not be read (422 unreadable): the reading form opens empty with «введите
      // показание вручную», not a raw HTTP error.
      onError: (err) => {
        if (unreadable(err)) setReading({ scan: { readable: false, meter_number: '' } })
      },
    })

  return (
    <div className={s.page} data-testid="utilities-page">
      <ObligationsHeader>
        {data?.scanReady && data.meters.length > 0 && (
          <label className={s.photo} data-pending={scan.isPending ? '' : undefined}>
            <Icon name="camera" size={16} />
            <span>{scan.isPending ? t('scan.reading') : t('scan.button')}</span>
            <input
              ref={fileRef}
              type="file"
              accept="image/*"
              capture="environment"
              className={s.file}
              aria-label={t('scan.button')}
              disabled={scan.isPending}
              data-testid="utl-photo"
              onChange={(e) => {
                const f = e.target.files?.[0]
                if (f) onPhoto(f)
                e.target.value = ''
              }}
            />
          </label>
        )}
        <Button data-testid="utl-add" onPress={() => set({ add: true })}>
          <Icon name="plus" size={16} />
          {t('add.contract')}
        </Button>
      </ObligationsHeader>
      {scan.isError && !unreadable(scan.error) && (
        <div className="notice error" role="alert">
          {scan.error instanceof ApiError && scan.error.status === 429
            ? t('scan.limit')
            : t('failed', { reason: errorText(scan.error) })}
        </div>
      )}
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <Tracker
          t={t}
          data={q.data}
          rows={rows}
          show={p.show}
          onShow={(show) => set({ show })}
          openId={p.meter || null}
          onOpen={(id, tab) => set({ meter: id ?? '', tab })}
          checking={check.isPending}
          checked={check.isSuccess}
          onCheck={() => check.mutate({})}
          onReading={(meterId, day) => setReading({ meterId, ...(day ? { day } : {}) })}
          onLetter={setLetter}
        />
      )}
      {data && (
        <>
          <MeterDrawer
            data={data}
            rows={rows}
            id={p.meter || null}
            tab={p.tab ?? 'readings'}
            onTab={(tab) => set({ tab }, { replace: true })}
            onMove={(id) => set({ meter: id })}
            onClose={() => set({ meter: '', tab: undefined })}
            onReading={(meterId, day) => setReading({ meterId, ...(day ? { day } : {}) })}
          />
          <ReadingForm
            open={reading !== null}
            data={data}
            meterId={reading?.meterId}
            scan={reading?.scan}
            initialDay={reading?.day}
            onClose={() => setReading(null)}
          />
          <ContractForm key="new" open={p.add} data={data} onClose={() => set({ add: false })} />
          <LetterForm item={letter} o={data} onClose={() => setLetter(null)} />
        </>
      )}
    </div>
  )
}

// The photo was read, but no digits came out of it (the server's 422 «unreadable»).
function unreadable(err: unknown): boolean {
  return err instanceof ApiError && err.status === 422 && err.problem.code === 'unreadable'
}

function Tracker({
  t,
  data,
  rows,
  show,
  onShow,
  openId,
  onOpen,
  checking,
  checked,
  onCheck,
  onReading,
  onLetter,
}: {
  t: T
  data: GetUtilitiesResponse
  rows: MeterRow[]
  show: Show
  onShow: (s: Show) => void
  openId: string | null
  onOpen: (id: string | null, tab?: MeterTab) => void
  checking: boolean
  checked: boolean
  onCheck: () => void
  onReading: (meterId: string, day?: string) => void
  onLetter: (l: { lv: LetterView; copies: string[] }) => void
}) {
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const today = data.today || todayISO()
  const shown = rows.filter((r) =>
    show === 'reading'
      ? rowState(r, today) === 'reading'
      : show === 'mine'
        ? (r.meter?.meter?.mine ?? r.contracts[0]?.contract?.mine) === true
        : true,
  )
  const waiting = rows.filter((r) => rowState(r, today) === 'reading').length

  const actions: ActionItem[] = []
  for (const r of rows) {
    const c = currentContract(r)
    const p = c?.projection
    const name = `${t(`kind.${kindName(r.kind)}`)}${c?.contract?.provider ? ` · ${c.contract.provider}` : ''}`
    if (p?.overThreshold && num(p.balance) < 0) {
      actions.push({
        id: `abschlag-${r.id}`,
        urgent: true,
        chip: { label: t(`kind.${kindName(r.kind)}`), tone: 'danger' },
        text: t('act.abschlag', { name, amount: fmt.money(p.suggestedAbschlag?.amount ?? '0') }),
        amount: <Amount value={p.balance?.amount ?? '0'} currency="EUR" sign="always" />,
        action: { label: t('act.solve'), onPress: () => onOpen(r.id, 'tariff') },
      })
    }
    const guarantee = c?.contract?.priceGuaranteeUntil
    if (guarantee && guarantee >= today && guarantee <= addDays(today, 60)) {
      actions.push({
        id: `guarantee-${r.id}`,
        chip: { label: t('act.until', { date: fmt.date(guarantee) }), tone: 'warn' },
        text: t('act.guarantee', { name }),
        action: { label: t('act.open'), onPress: () => onOpen(r.id, 'tariff') },
      })
    }
  }
  for (const a of data.alerts.filter(openStep)) {
    actions.push({
      id: `alert-${a.taskKey ?? a.name}`,
      urgent: a.state === 'overdue',
      chip: a.due
        ? {
            label: t('act.until', { date: fmt.date(a.due) }),
            tone: a.state === 'overdue' ? 'danger' : 'warn',
          }
        : { label: t('act.alert'), tone: 'warn' },
      text: a.title,
      action: {
        label: t('act.open'),
        onPress: () => {
          const row = rows.find((r) => r.contracts.some((c) => c.contract?.id === a.contractId))
          if (row) onOpen(row.id, 'tariff')
        },
      },
    })
  }
  for (const sv of openSwitches(data)) {
    const sw = sv.switch
    const next = sv.nextStep
    if (!sw || (!next && !sw.suggested)) continue
    actions.push({
      id: `switch-${sw.id}`,
      urgent: next?.state === 'overdue',
      chip: sw.suggested
        ? { label: t('act.switchFound'), tone: 'agent' }
        : next?.due
          ? {
              label: t('act.until', { date: fmt.date(next.due) }),
              tone: next.state === 'overdue' ? 'danger' : 'warn',
            }
          : { label: t('switch.title'), tone: 'info' },
      text: sw.suggested ? t('switch.suggested') : t('switch.next', { title: next?.title ?? '' }),
      action: { label: t('act.open'), onPress: () => onOpen(sw.meterId, 'switch') },
    })
  }
  for (const g of dedupeLetters(data.letters)) {
    const l = g.lv.letter
    if (!l) continue
    actions.push({
      id: `letter-${l.id}`,
      chip: { label: t('act.letter'), tone: 'agent' },
      text: t('act.letterText', {
        supplier: l.supplier || l.title || t('letters.document'),
        n: g.lv.diffs.length,
      }),
      action: { label: t('act.review'), onPress: () => onLetter(g) },
    })
  }

  const listStatus =
    data.contracts.length === 0 && rows.length === 0 ? (
      <p className={s.empty} data-testid="utl-empty">
        {t('empty')}
      </p>
    ) : shown.length === 0 ? (
      <p className={s.empty}>{t('list.none')}</p>
    ) : undefined

  return (
    <RecordTracker
      testId="utl-tracker"
      actions={
        <ActionStrip
          items={actions}
          onCheck={onCheck}
          checking={checking}
          checkLabel={checked ? t('check.queued') : t('check.now')}
          testId="utl-actions"
        />
      }
      kpis={<Kpis t={t} rows={rows} />}
      proposals={<HubProposals kinds={UTILITIES_PLAN_KINDS} testId="utl-proposals" />}
      list={
        <RecordList<MeterRow>
          label={t('list.title')}
          testId="utl-list"
          rowTestId="utl-row"
          rows={shown}
          rowKey={(r) => r.id}
          rowName={(r) => `${t(`kind.${kindName(r.kind)}`)} ${r.number}`}
          titleLabel={t('col.meter')}
          title={(r) => t(`kind.${kindName(r.kind)}`)}
          sub={(r) =>
            [r.number, currentContract(r)?.contract?.provider, r.meter?.meter?.label]
              .filter(Boolean)
              .join(' · ')
          }
          lead={(r) => (
            <span className={s.badge} data-kind={kindName(r.kind)}>
              {BADGE[r.kind] ?? '•'}
            </span>
          )}
          columns={[
            {
              id: 'last',
              label: t('col.last'),
              width: 'md',
              render: (r) => <LastCell t={t} r={r} />,
            },
            {
              id: 'year',
              label: t('col.year'),
              width: 'md',
              align: 'end',
              priority: 'low',
              render: (r) => <YearCell t={t} r={r} />,
            },
            {
              id: 'abschlag',
              label: t('col.abschlag'),
              width: 'sm',
              align: 'end',
              priority: 'low',
              render: (r) =>
                abschlag(r) > 0 ? (
                  <Amount value={abschlag(r)} currency="EUR" tone="none" />
                ) : (
                  <span className={s.muted}>{t('col.inNk')}</span>
                ),
            },
            {
              id: 'forecast',
              label: t('col.forecast'),
              width: 'md',
              align: 'end',
              render: (r) => <ForecastCell t={t} r={r} />,
            },
            {
              id: 'state',
              label: t('col.state'),
              width: 'lg',
              render: (r) => <StateChip t={t} state={rowState(r, today)} />,
            },
          ]}
          openId={openId}
          onOpen={(id) => onOpen(id)}
          tone={(r) => (rowState(r, today) === 'abschlag' ? 'attn' : undefined)}
          decisions={(r) =>
            r.meter && rowState(r, today) === 'reading'
              ? [
                  {
                    label: t('act.enter'),
                    primary: true,
                    testId: 'utl-row-reading',
                    onPress: () => onReading(r.id),
                  },
                ]
              : undefined
          }
          toolbar={
            <SegmentedControl<Show>
              label={t('list.filter')}
              size="sm"
              value={show}
              onChange={onShow}
              options={[
                { value: 'all', label: t('list.all'), count: rows.length },
                { value: 'reading', label: t('list.reading'), count: waiting },
                { value: 'mine', label: t('list.mine') },
              ]}
            />
          }
          density={{ value: density, onChange: setDensity }}
          {...(listStatus ? { status: listStatus } : {})}
          foot={<Foot t={t} rows={rows} />}
        />
      }
      aside={<Aside t={t} data={data} rows={rows} onOpen={onOpen} onReading={onReading} />}
    />
  )
}

const BADGE: Partial<Record<Kind, string>> = {
  [Kind.ELECTRICITY]: 'S',
  [Kind.GAS]: 'G',
  [Kind.WATER]: 'W',
  [Kind.HEAT]: 'H',
}

function addDays(iso: string, days: number): string {
  const d = new Date(`${iso}T12:00:00`)
  d.setDate(d.getDate() + days)
  return todayISO(d)
}

function Kpis({ t, rows }: { t: T; rows: MeterRow[] }) {
  const { fmt } = useLocale()
  const perMonth = rows.reduce((sum, r) => sum + abschlag(r), 0)
  const parts = rows
    .filter((r) => abschlag(r) > 0)
    .map((r) => `${t(`kind.${kindName(r.kind)}`)} ${fmt.number(abschlag(r), 0)}`)
  const forecasts = rows
    .map((r) => ({ r, p: currentContract(r)?.projection }))
    .filter((x) => x.p?.balance)
  const forecast = forecasts.reduce((sum, x) => sum + num(x.p?.balance), 0)
  const items: Kpi[] = [
    {
      id: 'abschlag',
      label: t('kpi.abschlag'),
      value: <Amount value={perMonth} currency="EUR" tone="none" />,
      ...(parts.length > 0 ? { sub: parts.join(' · ') } : {}),
    },
    {
      id: 'forecast',
      label: t('kpi.forecast'),
      value:
        forecasts.length > 0 ? (
          <span data-testid="utl-forecast">
            <Amount value={forecast} currency="EUR" sign="always" />
          </span>
        ) : (
          '—'
        ),
      ...(forecasts.length > 0
        ? {
            sub: forecasts
              .map((x) => `${t(`kind.${kindName(x.r.kind)}`)} ${fmt.number(num(x.p?.balance), 0)}`)
              .join(' · '),
          }
        : {}),
      ...(forecast < 0 ? { tone: 'danger' as const } : {}),
    },
  ]
  for (const kind of [Kind.GAS, Kind.ELECTRICITY]) {
    const r = rows.find((x) => x.kind === kind && yearUnits(x))
    const y = r && yearUnits(r)
    if (!r || !y) continue
    const unit = t(`unit.${unitName(r.unit)}`)
    items.push({
      id: `year-${kindName(kind)}`,
      label: t('kpi.year', { kind: t(`kind.${kindName(kind)}`) }),
      value: `${fmt.number(y.units, 0)} ${unit}`,
      ...(y.before
        ? {
            sub: t('kpi.vsYear', {
              pct: `${y.units >= y.before ? '+' : ''}${fmt.number(((y.units - y.before) / y.before) * 100, 0)}`,
            }),
          }
        : {}),
    })
  }
  return (
    <div data-testid="utl-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

function LastCell({ t, r }: { t: T; r: MeterRow }) {
  const { fmt } = useLocale()
  const last = lastReading(r)
  if (!last) return <span className={s.muted}>{t('readings.empty')}</span>
  return (
    <span className={s.cell}>
      <span className={s.mono}>
        {fmt.number(Number(last.value))} {t(`unit.${unitName(r.unit)}`)}
      </span>
      <span className={s.muted}>
        {fmt.date(last.readOn).slice(0, 5)} · {t(`readings.src.${sourceName(last.source)}`)}
        {!last.byMe && ` · ${t('readings.byPartner')}`}
      </span>
    </span>
  )
}

function YearCell({ t, r }: { t: T; r: MeterRow }) {
  const { fmt } = useLocale()
  const y = yearUnits(r)
  if (!y) return <span className={s.muted}>—</span>
  return (
    <span className={s.cell} data-align="end">
      <span className={s.mono}>
        {y.estimated ? '≈ ' : ''}
        {fmt.number(y.units, 0)} {t(`unit.${unitName(r.unit)}`)}
      </span>
      {y.before ? (
        <span className={s.muted}>
          {t('kpi.vsYear', {
            pct: `${y.units >= y.before ? '+' : ''}${fmt.number(((y.units - y.before) / y.before) * 100, 0)}`,
          })}
        </span>
      ) : null}
    </span>
  )
}

function ForecastCell({ t, r }: { t: T; r: MeterRow }) {
  const { fmt } = useLocale()
  const p = currentContract(r)?.projection
  if (!p?.balance) return <span className={s.muted}>{abschlag(r) > 0 ? '—' : t('col.inNk')}</span>
  const b = num(p.balance)
  const amount = fmt.money(Math.abs(b))
  // The amount over one word: the whole sentence does not fit the column (it is the title's).
  const long = b < 0 ? t('proj.nachzahlung', { amount }) : t('proj.guthaben', { amount })
  return (
    <span className={s.cell} data-align="end" title={long}>
      <Amount value={b} currency="EUR" sign="always" />
      <span className={s.muted}>
        {b < 0 ? t('proj.short.nachzahlung') : t('proj.short.guthaben')}
      </span>
    </span>
  )
}

const STATE_TONE: Record<RowState, StatusTone> = {
  abschlag: 'danger',
  reading: 'warn',
  basic: 'warn',
  ok: 'ok',
}

function StateChip({ t, state }: { t: T; state: RowState }) {
  return <StatusChip tone={STATE_TONE[state]}>{t(`state.${state}`)}</StatusChip>
}

function Foot({ t, rows }: { t: T; rows: MeterRow[] }) {
  const { fmt } = useLocale()
  const perMonth = rows.reduce((sum, r) => sum + abschlag(r), 0)
  return <>{t('list.foot', { n: rows.length, amount: fmt.money(perMonth) })}</>
}

// Beside the list: the readings to take next, the current tariffs and the switches under way.
function Aside({
  t,
  data,
  rows,
  onOpen,
  onReading,
}: {
  t: T
  data: GetUtilitiesResponse
  rows: MeterRow[]
  onOpen: (id: string | null, tab?: MeterTab) => void
  onReading: (meterId: string, day?: string) => void
}) {
  const { fmt } = useLocale()
  const tariffs = rows.flatMap((r) => {
    const c = currentContract(r)
    return c?.contract && c.contract.status === ContractStatus.ACTIVE ? [{ r, c }] : []
  })
  const today = data.today || todayISO()
  const due = rows.filter((r) => r.meter && rowState(r, today) === 'reading')
  return (
    <div className={s.col}>
      {due.length > 0 && (
        <Card title={t('aside.readings')} count={due.length}>
          <ul className={s.plain}>
            {due.map((r) => (
              <li key={r.id} className={s.asideRow}>
                <span className={s.grow}>
                  <strong>{t(`kind.${kindName(r.kind)}`)}</strong>
                  <span className={s.muted}>
                    {lastReading(r)
                      ? t('aside.since', { date: fmt.date(lastReading(r)?.readOn ?? '') })
                      : t('readings.empty')}
                  </span>
                </span>
                <Button size="sm" onPress={() => onReading(r.id)}>
                  {t('act.enter')}
                </Button>
              </li>
            ))}
          </ul>
        </Card>
      )}
      {tariffs.length > 0 && (
        <Card title={t('aside.tariffs')}>
          <ul className={s.plain} data-testid="utl-tariffs">
            {tariffs.map(({ r, c }) => {
              const price = c.currentPrice
              const ct = price?.unitPriceCt ?? c.contract?.unitPriceCt
              return (
                <li key={r.id} className={s.asideRow}>
                  <button
                    type="button"
                    className={s.linkish}
                    onClick={() => onOpen(r.id, 'tariff')}
                  >
                    <strong>{t(`kind.${kindName(r.kind)}`)}</strong>
                    <span className={s.muted}>{c.contract?.provider}</span>
                  </button>
                  <span className={s.cell} data-align="end">
                    <span className={s.mono}>
                      {ct
                        ? `${fmt.number(Number(ct), 2)} ct/${t(`unit.${unitName(r.unit)}`)}`
                        : '—'}
                    </span>
                    {c.contract?.priceGuaranteeUntil && (
                      <span className={s.muted}>
                        {t('card.guarantee', { date: fmt.date(c.contract.priceGuaranteeUntil) })}
                      </span>
                    )}
                  </span>
                </li>
              )
            })}
          </ul>
        </Card>
      )}
      {openSwitches(data).length > 0 && (
        <Card title={t('switch.title')}>
          {openSwitches(data).map((sv) => (
            <SwitchTimeline key={sv.switch?.id} sv={sv} o={data} onReading={onReading} />
          ))}
        </Card>
      )}
      {data.lettersReady && <LettersCard t={t} waiting={dedupeLetters(data.letters).length} />}
    </div>
  )
}

// «Из писем»: the supplier letters already in the mail are read on request (mail connected after
// they arrived); what they say then comes up in «Требует действия».
function LettersCard({ t, waiting }: { t: T; waiting: number }) {
  const invalidate = useInvalidateUtilities()
  const backfill = useMutation(UtilityService.method.backfillUtilityLetters, {
    onSuccess: () => invalidate(),
  })
  return (
    <Card
      title={t('letters.title')}
      actions={
        <Button
          size="sm"
          variant="ghost"
          isDisabled={backfill.isPending || backfill.isSuccess}
          onPress={() => backfill.mutate({})}
          data-testid="utl-letters-backfill"
        >
          {backfill.isSuccess ? t('letters.queued') : t('letters.read')}
        </Button>
      }
    >
      <p className={s.muted} data-testid="utl-letters">
        {waiting > 0 ? t('letters.waiting', { n: waiting }) : t('letters.empty')}
      </p>
    </Card>
  )
}
