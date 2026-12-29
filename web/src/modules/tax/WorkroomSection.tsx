import type { MessageInitShape } from '@bufbuild/protobuf'
import { useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { useFieldArray } from 'react-hook-form'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import {
  amountOf,
  CheckCtl,
  DateCtl,
  MoneyCtl,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  type ArbeitszimmerCost,
  ArbeitszimmerCostKind,
  ArbeitszimmerCostKindSchema,
  type ArbeitszimmerLine,
  ArbeitszimmerLineReasonSchema,
  ArbeitszimmerLineSource,
  ArbeitszimmerService,
  type ArbeitszimmerSetup,
  type ArbeitszimmerStatus,
  ArbeitszimmerStatusBlockersSchema,
  ArbeitszimmerStatusChosen,
  ArbeitszimmerVariantKey,
  ArbeitszimmerVariantKeySchema,
  PutTaxArbeitszimmerRequestSchema,
} from '../../gen/lifeholder/taxworkroom/v1/taxworkroom_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { azMessages } from './azI18n.ts'
import css from './expenses.module.css'
import {
  decimalOf,
  editText,
  intOf,
  MutationError,
  PrivateNote,
  SectionHead,
  useTaxMutation,
} from './expenses.tsx'
import { EvidenceLink } from './parts.tsx'
import { amt, nameOf, num } from './rpc.ts'

type AT = TFunction<MessageKey<typeof azMessages>>

// The forms (?setup=1 the answers and the room, ?cost=1 a cost by hand) and the line whose
// sources are unfolded (?line=<key>).
const schema = {
  setup: param.flag(),
  cost: param.flag(),
  line: param.string({ max: 60 }),
}

const COST_KINDS = [
  'rent',
  'nebenkosten',
  'energy',
  'hausrat',
  'cleaning',
  'renovation',
  'furnishing',
  'other',
] as const
type CostKind = (typeof COST_KINDS)[number]
const COST_KIND: Record<CostKind, ArbeitszimmerCostKind> = {
  rent: ArbeitszimmerCostKind.RENT,
  nebenkosten: ArbeitszimmerCostKind.NEBENKOSTEN,
  energy: ArbeitszimmerCostKind.ENERGY,
  hausrat: ArbeitszimmerCostKind.HAUSRAT,
  cleaning: ArbeitszimmerCostKind.CLEANING,
  renovation: ArbeitszimmerCostKind.RENOVATION,
  furnishing: ArbeitszimmerCostKind.FURNISHING,
  other: ArbeitszimmerCostKind.OTHER,
}

const kindName = (k: ArbeitszimmerCostKind) =>
  (nameOf(ArbeitszimmerCostKindSchema, k) || 'other') as CostKind

// The request that stores a setup: what the form changed over the stored one.
function putRequest(
  year: number,
  s: ArbeitszimmerSetup | undefined,
  over: Partial<MessageInitShape<typeof PutTaxArbeitszimmerRequestSchema>> = {},
): MessageInitShape<typeof PutTaxArbeitszimmerRequestSchema> {
  return {
    year,
    periods: s?.periods ?? [],
    ...(s?.exclusiveUse !== undefined ? { exclusiveUse: s.exclusiveUse } : {}),
    ...(s?.notPassage !== undefined ? { notPassage: s.notPassage } : {}),
    ...(s?.sameWork !== undefined ? { sameWork: s.sameWork } : {}),
    mittelpunkt: s?.mittelpunkt ?? '',
    sharedPct: s?.sharedPct ?? 50,
    costs: s?.costs ?? [],
    overrides: s?.overrides ?? [],
    ...over,
  }
}

function lineIncluded(s: ArbeitszimmerSetup | undefined, l: ArbeitszimmerLine): boolean {
  const o = s?.overrides.find((x) => x.key === l.key)
  return o ? o.include : l.default
}

// «Налоги → Расходы → Кабинет» (§9.74): the comparison of the actual costs, the pro-rata
// Jahrespauschale and the Tagespauschale, the answers and the room, the costs found in the
// caller's bookings and tenancies (each counted or not), and the costs added by hand. The answers
// and the room are one form drawer; every other change saves the setup at once.
export default function WorkroomSection({ year }: { year: number }) {
  const t = useT(azMessages)
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const { confirm, dialog } = useConfirm()
  const [p, set] = useUrlState(schema)
  const q = useQuery(ArbeitszimmerService.method.getTaxArbeitszimmer, { year })
  const put = useTaxMutation(ArbeitszimmerService.method.putTaxArbeitszimmer)
  const remove = useTaxMutation(ArbeitszimmerService.method.deleteTaxArbeitszimmer)
  const st = q.data?.status
  const setup = st?.setup
  const busy = put.isPending || remove.isPending
  const chosen = st?.variants.find(
    (v) =>
      nameOf(ArbeitszimmerVariantKeySchema, v.key) ===
      (st.chosen === ArbeitszimmerStatusChosen.ACTUAL
        ? 'actual'
        : st.chosen === ArbeitszimmerStatusChosen.PAUSCHALE
          ? 'pauschale'
          : 'tagespauschale'),
  )
  const found = (st?.lines ?? []).filter((l) => l.source !== ArbeitszimmerLineSource.MANUAL)
  const save = (over: Partial<MessageInitShape<typeof PutTaxArbeitszimmerRequestSchema>>) =>
    put.mutate(putRequest(year, setup, over))

  return (
    <section className={css.section} data-testid="tax-az" aria-label={t('az.title')}>
      <SectionHead
        title={t('az.title')}
        lead={
          st &&
          t('az.intro', {
            pauschale: fmt.money(amt(st.jahrespauschale)),
            perDay: fmt.money(amt(st.tagesPerDay)),
            maxDays: st.tagesMaxDays,
          })
        }
        actions={
          st && (
            <>
              {setup && (
                <Button
                  variant="ghost"
                  isDisabled={busy}
                  data-testid="tax-az-delete"
                  onPress={() =>
                    void confirm({
                      title: t('az.confirmDelete', { year }),
                      message: t('az.confirmDeleteText'),
                      tone: 'danger',
                      icon: <Icon name="trash" />,
                      onConfirm: () => remove.mutateAsync({ year }),
                    })
                  }
                >
                  {t('az.delete')}
                </Button>
              )}
              <Button
                variant={setup ? 'default' : 'pri'}
                data-testid={setup ? 'tax-az-edit' : 'tax-az-start'}
                onPress={() => set({ setup: true })}
              >
                {setup ? t('az.edit') : t('az.start')}
              </Button>
            </>
          )
        }
      />
      <PrivateNote>{t('az.private')}</PrivateNote>
      <MutationError
        errors={[put.error, remove.error]}
        text={(reason) => t('az.saveError', { reason })}
        testId="tax-az-save-error"
      />
      {q.isPending ? (
        <Skeleton rows={6} label={t('az.loading')} />
      ) : q.isError || !st ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="tax-az-tracker"
          kpis={
            <KpiStrip
              label={t('az.title')}
              items={[
                {
                  id: 'chosen',
                  label: t('az.kpi.chosen'),
                  // Words, not a figure: the strip's mono figure size would cut them.
                  value: (
                    <span className={css.kpiWord}>
                      {t(
                        `az.variant.${nameOf(ArbeitszimmerVariantKeySchema, chosen?.key ?? ArbeitszimmerVariantKey.TAGESPAUSCHALE) || 'tagespauschale'}` as never,
                      )}
                    </span>
                  ),
                },
                {
                  id: 'total',
                  label: t('az.col.total'),
                  value: <Amount value={amt(chosen?.total)} />,
                },
                {
                  id: 'effect',
                  label: t('az.kpi.effect'),
                  value: (
                    <Amount
                      value={num(st.effectEur) > 0 ? amt(st.effectEur) : amt(st.potentialEur)}
                    />
                  ),
                  ...(num(st.effectEur) <= 0 && num(st.potentialEur) > 0
                    ? { sub: t('az.kpi.potential'), tone: 'warn' as const }
                    : {}),
                },
                { id: 'kz', label: t('az.kpi.kz'), value: st.kz || '—' },
              ]}
            />
          }
          actions={<CompareCard t={t} st={st} />}
          list={
            <RecordList<ArbeitszimmerLine>
              label={t('az.lines')}
              testId="tax-az-lines"
              rowTestId="tax-az-line"
              rows={found}
              rowKey={(l) => l.key}
              rowName={(l) => l.description}
              titleLabel={t('az.l.what')}
              title={(l) => l.description}
              sub={(l) =>
                [
                  l.date ? fmt.date(l.date) : t('az.l.yearly'),
                  t(`az.kind.${kindName(l.kind)}`),
                  l.shared ? t('az.l.shared', { share: fmt.number(Number(l.share), 2) }) : '',
                ]
                  .filter(Boolean)
                  .join(' · ')
              }
              lead={() => <Icon name="home" size={16} />}
              columns={[
                {
                  id: 'reason',
                  label: t('az.l.note'),
                  width: 'md',
                  priority: 'low',
                  render: (l) =>
                    l.reason ? (
                      <span data-testid="tax-az-line-reason">
                        <Chip tone="warn">
                          {t(
                            `az.reason.${nameOf(ArbeitszimmerLineReasonSchema, l.reason)}` as never,
                          )}
                        </Chip>
                      </span>
                    ) : null,
                },
                {
                  id: 'amount',
                  label: t('az.l.amount'),
                  align: 'end',
                  width: 'sm',
                  priority: 'low',
                  render: (l) => <Amount value={amt(l.amount)} />,
                },
                {
                  id: 'counted',
                  label: t('az.l.counted'),
                  align: 'end',
                  width: 'sm',
                  render: (l) =>
                    l.include && l.period >= 0 ? <Amount value={amt(l.deductible)} /> : '—',
                },
              ]}
              openId={p.line || null}
              onOpen={(key) => set({ line: p.line === key ? '' : key })}
              expand={(l) => (p.line === l.key ? <LineSources t={t} l={l} year={year} /> : null)}
              decisions={(l) =>
                setup
                  ? [
                      lineIncluded(setup, l)
                        ? {
                            label: t('az.l.exclude'),
                            isDisabled: busy,
                            testId: 'tax-az-line-exclude',
                            onPress: () => save(withOverride(setup, l.key, false)),
                          }
                        : {
                            label: t('az.l.include'),
                            primary: true,
                            isDisabled: busy,
                            testId: 'tax-az-line-include',
                            onPress: () => save(withOverride(setup, l.key, true)),
                          },
                    ]
                  : undefined
              }
              tone={(l) => (lineIncluded(setup, l) ? undefined : 'dim')}
              density={{ value: density, onChange: setDensity }}
              {...(found.length === 0
                ? { status: <p className={css.empty}>{t('az.lines.empty')}</p> }
                : {})}
              foot={t('az.lines.hint')}
            />
          }
          aside={
            <>
              <Answers t={t} st={st} />
              {setup && (
                <Costs
                  t={t}
                  costs={setup.costs}
                  busy={busy}
                  onAdd={() => set({ cost: true })}
                  onRemove={(id) => save({ costs: setup.costs.filter((c) => c.id !== id) })}
                />
              )}
            </>
          }
        />
      )}
      {dialog}
      {st && (
        <>
          <SetupForm
            t={t}
            year={year}
            st={st}
            open={p.setup}
            onClose={() => set({ setup: false })}
          />
          <CostForm t={t} year={year} st={st} open={p.cost} onClose={() => set({ cost: false })} />
        </>
      )}
    </section>
  )
}

function withOverride(
  s: ArbeitszimmerSetup,
  key: string,
  include: boolean,
): Partial<MessageInitShape<typeof PutTaxArbeitszimmerRequestSchema>> {
  return { overrides: [...s.overrides.filter((o) => o.key !== key), { key, include }] }
}

function LineSources({ t, l, year }: { t: AT; l: ArbeitszimmerLine; year: number }) {
  if (l.evidence.length === 0) return <p className={css.muted}>{t('az.l.noSource')}</p>
  return (
    <span className={css.claim}>
      {l.evidence.map((ev) =>
        ev.kind === 'transaction' ? (
          <EvidenceLink key={ev.id} kind="transaction" id={ev.id} year={year}>
            {t('az.l.evidence')}
          </EvidenceLink>
        ) : (
          <a key={ev.id} href="/obligations/rent">
            {t('az.l.statement')}
          </a>
        ),
      )}
    </span>
  )
}

function CompareCard({ t, st }: { t: AT; st: ArbeitszimmerStatus }) {
  const chosenKey =
    st.chosen === ArbeitszimmerStatusChosen.ACTUAL
      ? ArbeitszimmerVariantKey.ACTUAL
      : st.chosen === ArbeitszimmerStatusChosen.PAUSCHALE
        ? ArbeitszimmerVariantKey.PAUSCHALE
        : ArbeitszimmerVariantKey.TAGESPAUSCHALE
  const chosen = st.variants.find((v) => v.key === chosenKey)
  return (
    <section className={css.card} data-testid="tax-az-compare" aria-labelledby="tax-az-cmp">
      <div className={css.cardHead}>
        <h3 id="tax-az-cmp" className={css.cardTitle}>
          {t('az.compare')}
        </h3>
      </div>
      <ul className={css.list}>
        {st.variants.map((v) => {
          const name = nameOf(ArbeitszimmerVariantKeySchema, v.key) || 'tagespauschale'
          return (
            <li key={name} className={css.item} data-testid={`tax-az-variant-${name}`}>
              <span className={css.itemMain}>
                <p className={css.itemTitle}>{t(`az.variant.${name}` as never)}</p>
                <p className={css.itemSub}>
                  {v.key !== ArbeitszimmerVariantKey.TAGESPAUSCHALE && (
                    <>
                      {t('az.col.room')} <Amount value={amt(v.arbeitszimmer)} /> ·{' '}
                    </>
                  )}
                  {t('az.col.tages')} <Amount value={amt(v.tages)} /> ·{' '}
                  {t('az.tagesDays', { n: v.tagesDays })}
                </p>
              </span>
              {v.key === chosenKey ? (
                <Chip tone="ok">{t('az.chosen')}</Chip>
              ) : !v.allowed ? (
                <Chip>{t('az.notAllowed')}</Chip>
              ) : null}
              <span className={css.itemAmt}>
                <Amount value={amt(v.total)} />
              </span>
            </li>
          )
        })}
      </ul>
      {st.setup && !st.ready && st.blockers.length > 0 && (
        <p className={css.warn} data-testid="tax-az-blockers">
          {t('az.blockers', {
            list: st.blockers
              .map((b) => t(`az.blocker.${nameOf(ArbeitszimmerStatusBlockersSchema, b)}` as never))
              .join('; '),
          })}
        </p>
      )}
      {chosenKey !== ArbeitszimmerVariantKey.TAGESPAUSCHALE && chosen && (
        <p className={css.muted} data-testid="tax-az-kz">
          {t('az.kzL', { kz: st.kz })} <Amount value={amt(chosen.arbeitszimmer)} />
          {!st.kzVerified && ` ${t('az.kzUnverified')}`}
        </p>
      )}
      {num(st.effectEur) > 0 ? (
        <p className={css.muted} data-testid="tax-az-effect">
          {t('az.effectL')} <Amount value={amt(st.effectEur)} />
        </p>
      ) : num(st.potentialEur) > 0 ? (
        <p className={css.muted} data-testid="tax-az-potential">
          {t('az.potentialL')} <Amount value={amt(st.potentialEur)} />
        </p>
      ) : null}
      {st.lumpSum && <p className={css.muted}>{t('az.lumpSum')}</p>}
      {st.sourcesFailed.length > 0 && (
        <p className={css.warn}>{t('az.failed', { list: st.sourcesFailed.join(', ') })}</p>
      )}
    </section>
  )
}

const answer = (v: boolean | undefined, t: AT) =>
  v === undefined ? t('az.q.unsure') : v ? t('az.q.yes') : t('az.q.no')

function Answers({ t, st }: { t: AT; st: ArbeitszimmerStatus }) {
  const s = st.setup
  const ev = st.evidence
  const mp = s?.mittelpunkt === 'yes' ? true : s?.mittelpunkt === 'no' ? false : undefined
  return (
    <section className={css.card} data-testid="tax-az-questions" aria-labelledby="tax-az-q">
      <div className={css.cardHead}>
        <h3 id="tax-az-q" className={css.cardTitle}>
          {t('az.q.title')}
        </h3>
      </div>
      {s ? (
        <dl className={css.facts}>
          <div>
            <dt>{t('az.q.exclusive')}</dt>
            <dd>{answer(s.exclusiveUse, t)}</dd>
          </div>
          <div>
            <dt>{t('az.q.passage')}</dt>
            <dd>{answer(s.notPassage, t)}</dd>
          </div>
          <div>
            <dt>{t('az.q.same')}</dt>
            <dd>{answer(s.sameWork, t)}</dd>
          </div>
          <div>
            <dt>{t('az.q.mittelpunkt')}</dt>
            <dd>{answer(mp, t)}</dd>
          </div>
          {s.periods.map((x, i) => (
            <div
              // biome-ignore lint/suspicious/noArrayIndexKey: periods have no id; order is their identity
              key={i}
              data-testid="tax-az-period"
            >
              <dt>{t('az.p.months', { from: x.fromMonth, to: x.toMonth })}</dt>
              <dd>{t('az.p.areas', { room: x.roomM2, flat: x.flatM2 })}</dd>
            </div>
          ))}
          <div>
            <dt>{t('az.shared')}</dt>
            <dd>{s.sharedPct} %</dd>
          </div>
        </dl>
      ) : (
        <p className={css.muted}>{t('az.notSet')}</p>
      )}
      <p className={css.muted} data-testid="tax-az-evidence">
        {ev?.known
          ? t('az.evidence', {
              home: ev.homeDays,
              office: ev.officeDays,
              trip: ev.tripDays,
              share: Math.round(Number(ev.homeShare) * 100),
            })
          : t('az.evidence.none')}
      </p>
    </section>
  )
}

function Costs({
  t,
  costs,
  busy,
  onAdd,
  onRemove,
}: {
  t: AT
  costs: readonly ArbeitszimmerCost[]
  busy: boolean
  onAdd: () => void
  onRemove: (id: string) => void
}) {
  const { fmt } = useLocale()
  return (
    <section className={css.card} data-testid="tax-az-costs" aria-labelledby="tax-az-c">
      <div className={css.cardHead}>
        <h3 id="tax-az-c" className={css.cardTitle}>
          {t('az.c.list')}
        </h3>
        <Button size="sm" data-testid="tax-az-cost-add" onPress={onAdd}>
          <Icon name="plus" size={14} />
          {t('az.c.add')}
        </Button>
      </div>
      {costs.length === 0 ? (
        <p className={css.muted}>{t('az.c.none')}</p>
      ) : (
        <ul className={css.list}>
          {costs.map((c) => (
            <li key={c.id} className={css.item} data-testid="tax-az-cost">
              <span className={css.itemMain}>
                <p className={css.itemTitle}>{c.description}</p>
                <p className={css.itemSub}>
                  {[
                    t(`az.kind.${kindName(c.kind)}`),
                    c.paidOn ? fmt.date(c.paidOn) : '',
                    c.room ? t('az.l.room') : '',
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                </p>
              </span>
              <span className={css.itemAmt}>
                <Amount value={amt(c.amount)} />
              </span>
              <Button size="sm" variant="ghost" isDisabled={busy} onPress={() => onRemove(c.id)}>
                {t('az.c.remove')}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

type Tri = 'yes' | 'no' | 'unsure'

interface PeriodValues {
  fromMonth: string
  toMonth: string
  roomM2: string
  flatM2: string
  leaseId: string
}

interface SetupValues {
  exclusiveUse: Tri
  notPassage: Tri
  sameWork: Tri
  mittelpunkt: Tri
  periods: PeriodValues[]
  sharedPct: string
}

const tri = (v: boolean | undefined): Tri => (v === undefined ? 'unsure' : v ? 'yes' : 'no')
const fromTri = (v: Tri): boolean | undefined => (v === 'unsure' ? undefined : v === 'yes')
const NO_LEASE = '-'
const MONTHS = Array.from({ length: 12 }, (_, i) => String(i + 1))

// The answers and the room: the four questions, up to four periods with the areas (and the
// tenancy they belong to), and the caller's share of shared bookings. The costs and the lines'
// decisions stay as stored.
function SetupForm({
  t,
  year,
  st,
  open,
  onClose,
}: {
  t: AT
  year: number
  st: ArbeitszimmerStatus
  open: boolean
  onClose: () => void
}) {
  const { locale } = useLocale()
  const put = useTaxMutation(ArbeitszimmerService.method.putTaxArbeitszimmer)
  const s = st.setup
  const f = useObligationForm({
    open,
    deps: [s?.periods.length],
    initial: (): SetupValues => ({
      exclusiveUse: tri(s?.exclusiveUse),
      notPassage: tri(s?.notPassage),
      sameWork: tri(s?.sameWork),
      mittelpunkt: s?.mittelpunkt === 'yes' ? 'yes' : s?.mittelpunkt === 'no' ? 'no' : 'unsure',
      periods: (s ? s.periods : st.suggested).map((x) => ({
        fromMonth: String(x.fromMonth),
        toMonth: String(x.toMonth),
        roomM2: s ? editText(x.roomM2, locale, true) : '',
        flatM2: editText(x.flatM2, locale, true),
        leaseId: x.leaseId ?? NO_LEASE,
      })),
      sharedPct: String(s?.sharedPct ?? 50),
    }),
    schema: PutTaxArbeitszimmerRequestSchema,
    toRequest: (v: SetupValues) => {
      const pct = intOf(v.sharedPct)
      const exclusiveUse = fromTri(v.exclusiveUse)
      const notPassage = fromTri(v.notPassage)
      const sameWork = fromTri(v.sameWork)
      return putRequest(year, s, {
        periods: v.periods.map((x) => ({
          fromMonth: Number(x.fromMonth),
          toMonth: Number(x.toMonth),
          roomM2: decimalOf(x.roomM2) ?? '?',
          flatM2: decimalOf(x.flatM2) ?? '?',
          ...(x.leaseId !== NO_LEASE ? { leaseId: x.leaseId } : {}),
        })),
        exclusiveUse,
        notPassage,
        sameWork,
        mittelpunkt: v.mittelpunkt === 'unsure' ? '' : v.mittelpunkt,
        sharedPct: Number.isNaN(pct) ? -1 : pct,
      })
    },
    send: (req) => put.mutateAsync(req),
    onDone: onClose,
    errors: azMessages,
  })
  const { control } = f.form
  const periods = useFieldArray({ control, name: 'periods' })
  // Picking a tenancy fills the flat's area from the lease when the period has none yet (the old
  // page did): the area is what the tenancy already knows.
  useEffect(() => {
    const sub = f.form.watch((values, { name }) => {
      const m = name?.match(/^periods\.(\d+)\.leaseId$/)
      if (!m) return
      const i = Number(m[1])
      const per = values.periods?.[i]
      const lease = st.leases.find((l) => l.id === per?.leaseId)
      const flat = decimalOf(per?.flatM2 ?? '')
      if (lease?.areaM2 && (flat === undefined || Number(flat) === 0))
        f.form.setValue(`periods.${i}.flatM2`, editText(lease.areaM2, locale, true))
    })
    return () => sub.unsubscribe()
  }, [f.form, st.leases, locale])
  const triOptions = [
    { id: 'yes', label: t('az.q.yes') },
    { id: 'no', label: t('az.q.no') },
    { id: 'unsure', label: t('az.q.unsure') },
  ]
  const values = f.form.watch('periods')
  const lastTo = Number(values.at(-1)?.toMonth ?? 0)
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('az.title')}
      icon="home"
      title={t('az.setupTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('az.save')}
      error={f.error}
      testId="tax-az-form"
    >
      <SelectCtl
        control={control}
        name="exclusiveUse"
        label={t('az.q.exclusive')}
        errors={f.errors}
        options={triOptions}
      />
      <SelectCtl
        control={control}
        name="notPassage"
        label={t('az.q.passage')}
        errors={f.errors}
        options={triOptions}
      />
      <SelectCtl
        control={control}
        name="sameWork"
        label={t('az.q.same')}
        errors={f.errors}
        options={triOptions}
      />
      <SelectCtl
        control={control}
        name="mittelpunkt"
        label={t('az.q.mittelpunkt')}
        description={t('az.q.note')}
        errors={f.errors}
        options={triOptions}
      />
      <p className={css.muted}>{t('az.periods.hint')}</p>
      {periods.fields.map((field, i) => (
        <fieldset key={field.id} className={css.card} data-testid="tax-az-form-period">
          <legend className={css.muted}>{t('az.p.n', { n: i + 1 })}</legend>
          <SelectCtl
            control={control}
            name={`periods.${i}.fromMonth`}
            label={t('az.p.from')}
            errors={f.errors}
            options={MONTHS.map((m) => ({ id: m, label: m }))}
          />
          <SelectCtl
            control={control}
            name={`periods.${i}.toMonth`}
            label={t('az.p.to')}
            errors={f.errors}
            options={MONTHS.map((m) => ({ id: m, label: m }))}
          />
          <TextCtl
            control={control}
            name={`periods.${i}.roomM2`}
            label={t('az.p.room')}
            errors={f.errors}
            inputMode="decimal"
            testId="tax-az-room"
          />
          <TextCtl
            control={control}
            name={`periods.${i}.flatM2`}
            label={t('az.p.flat')}
            errors={f.errors}
            inputMode="decimal"
            testId="tax-az-flat"
          />
          {st.leases.length > 0 && (
            <SelectCtl
              control={control}
              name={`periods.${i}.leaseId`}
              label={t('az.p.lease')}
              errors={f.errors}
              options={[
                { id: NO_LEASE, label: t('az.p.noLease') },
                ...st.leases.map((l) => ({ id: l.id, label: l.title })),
              ]}
            />
          )}
          <div>
            <Button size="sm" variant="ghost" onPress={() => periods.remove(i)}>
              {t('az.p.remove')}
            </Button>
          </div>
        </fieldset>
      ))}
      {periods.fields.length < 4 && lastTo < 12 && (
        <div>
          <Button
            size="sm"
            data-testid="tax-az-add-period"
            onPress={() =>
              periods.append({
                fromMonth: String(lastTo + 1),
                toMonth: '12',
                roomM2: '',
                flatM2: '',
                leaseId: NO_LEASE,
              })
            }
          >
            <Icon name="plus" size={14} />
            {t('az.p.add')}
          </Button>
        </div>
      )}
      <TextCtl
        control={control}
        name="sharedPct"
        label={t('az.shared')}
        description={t('az.shared.hint')}
        errors={f.errors}
        inputMode="numeric"
        testId="tax-az-shared"
      />
    </FormDrawer>
  )
}

interface CostValues {
  kind: CostKind
  description: string
  amount: string
  paidOn: string
  room: boolean
}

// A cost added by hand: saved into the setup's costs at once.
function CostForm({
  t,
  year,
  st,
  open,
  onClose,
}: {
  t: AT
  year: number
  st: ArbeitszimmerStatus
  open: boolean
  onClose: () => void
}) {
  const put = useTaxMutation(ArbeitszimmerService.method.putTaxArbeitszimmer)
  const [id, setId] = useState(() => `c${Date.now().toString(36)}`)
  const s = st.setup
  const f = useObligationForm({
    open,
    initial: (): CostValues => ({
      kind: 'furnishing',
      description: '',
      amount: '',
      paidOn: '',
      room: true,
    }),
    schema: PutTaxArbeitszimmerRequestSchema,
    toRequest: (v: CostValues) =>
      putRequest(year, s, {
        costs: [
          ...(s?.costs ?? []),
          {
            id,
            kind: COST_KIND[v.kind],
            description: v.description.trim() || '?',
            amount: { amount: amountOf(v.amount), currency: 'EUR' },
            ...(v.paidOn ? { paidOn: v.paidOn } : {}),
            room: v.room || v.kind === 'furnishing',
          },
        ],
      }),
    // The new cost's violations (costs.<n>.description) land on the form's fields.
    strip: `costs.${s?.costs.length ?? 0}`,
    send: async (req) => {
      await put.mutateAsync(req)
      setId(`c${Date.now().toString(36)}`)
    },
    onDone: onClose,
    errors: azMessages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('az.title')}
      icon="receipt"
      title={t('az.c.title')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('az.c.add')}
      error={f.error}
      testId="tax-az-cost-form"
    >
      <SelectCtl
        control={control}
        name="kind"
        label={t('az.l.what')}
        errors={f.errors}
        options={COST_KINDS.map((k) => ({ id: k, label: t(`az.kind.${k}`) }))}
      />
      <TextCtl
        control={control}
        name="description"
        label={t('az.c.desc')}
        errors={f.errors}
        maxLength={200}
        testId="tax-az-cost-desc"
      />
      <MoneyCtl control={control} name="amount" label={t('az.c.amount')} errors={f.errors} />
      <DateCtl
        control={control}
        name="paidOn"
        label={t('az.c.date')}
        errors={f.errors}
        min={`${year}-01-01`}
        max={`${year}-12-31`}
        optional
      />
      <CheckCtl control={control} name="room" label={t('az.c.room')} />
    </FormDrawer>
  )
}
