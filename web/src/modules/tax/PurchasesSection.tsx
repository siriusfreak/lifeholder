import { useQuery } from '@connectrpc/connect-query'
import { useEffect, useMemo, useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { TaxOverview, TaxPerson } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  PurchaseOverviewBackfillState as Backfill,
  PurchasePersonItemizingBeats as Beats,
  LineDecision,
  LineDecisionSchema,
  LineFlag,
  LineFlagSchema,
  type PurchaseLine,
  PurchaseLineFxSource,
  PurchaseLinePaymentChannelSchema,
  type PurchaseOverview,
  type PurchasePerson,
  PurchasePrefAction,
  PurchaseService,
} from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { MenuButton, MenuItem, MenuSection, MenuSeparator } from '../../ui/kit/Menu.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { type RecordGroup, RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox, Switch } from '../../ui/kit/Toggle.tsx'
import { useCatalogue } from './catalogue.tsx'
import css from './expenses.module.css'
import { MutationError, SectionHead, ThresholdBar, useTaxMutation } from './expenses.tsx'
import { EvidenceChips } from './parts.tsx'
import { BulkForm, depreciationName, deprLabel, LineForm } from './purchaseForms.tsx'
import { DECISIONS, type DecisionFilter, purchaseInput } from './purchaseQuery.ts'
import { amt, nameOf, num } from './rpc.ts'
import { isDeductibleLine, reasonLabel, type T } from './shared.tsx'

const SHARES = ['1.0000', '0.5000', '0.2000'] as const

// Flags that make a line need a person's look (shown as warning chips).
const WARN_FLAGS = new Set<LineFlag>([
  LineFlag.NEEDS_FX,
  LineFlag.KLARNA_CHECK,
  LineFlag.CASH_PAID,
  LineFlag.UNPAID,
  LineFlag.POSSIBLE_DUPLICATE,
  LineFlag.PAYMENT_MISMATCH,
  LineFlag.NO_PAYMENT_PROOF,
  LineFlag.LOW_CONFIDENCE,
])

// The line open in the drawer (?open=tax_purchase_line:<id>), its form (?edit=<id>), a merchant's
// lines at once (?bulk=<merchant>), and the filters: the decision, the person, the search and the
// lines that are no deduction.
const schema = {
  open: param.open(),
  edit: param.string({ max: 64 }),
  bulk: param.string({ max: 80 }),
  decision: param.oneOf(DECISIONS, 'pending'),
  person: param.string({ max: 64 }),
  q: param.string({ max: 100 }),
  none: param.flag(),
}

const decisionName = (d: LineDecision) => nameOf(LineDecisionSchema, d) || 'pending'
const flagName = (f: LineFlag) => nameOf(LineFlagSchema, f)

function personName(t: T, p: TaxPerson | undefined): string {
  if (!p) return t('who.spouse')
  return p.displayName || (p.isMe ? t('persons.me') : t('who.spouse'))
}

// The server refuses to accept these; say why instead of offering the button.
function blocked(
  l: PurchaseLine,
): 'line.blocked.needs_fx' | 'line.blocked.unpaid' | 'line.blocked.refunded' | null {
  if (l.flags.includes(LineFlag.NEEDS_FX)) return 'line.blocked.needs_fx'
  if (l.flags.includes(LineFlag.UNPAID)) return 'line.blocked.unpaid'
  if (l.flags.includes(LineFlag.REFUNDED)) return 'line.blocked.refunded'
  return null
}

// A ≥ 90 % work-use line at its default share needs the person to confirm the work use first.
function needsConfirm(l: PurchaseLine): boolean {
  return (
    l.category.startsWith('wk.') &&
    l.confirmWorkUse &&
    l.workShareDefault &&
    l.decision === LineDecision.PENDING
  )
}

// A medical line is its owner's alone (§9.36): the spouse sees the household purchase but never
// decides the line (the server refuses it: a second private item would count twice).
const foreignMedical = (l: PurchaseLine) => l.category === 'agb.krankheit' && !l.isMine

// §35a credit of a line: 20 % of the labour part (the caps apply to the year's sum).
function credit35a(l: PurchaseLine): string | null {
  const labour = l.category.startsWith('35a.') ? num(l.labourEur) : 0
  return labour > 0 ? (labour * 0.2).toFixed(2) : null
}

function useDebounced<V>(value: V, ms: number): V {
  const [v, setV] = useState(value)
  useEffect(() => {
    const h = setTimeout(() => setV(value), ms)
    return () => clearTimeout(h)
  }, [value, ms])
  return v
}

// «Налоги → Расходы → Покупки»: per person whether the own Werbungskosten beat the Pauschbetrag,
// then the year's purchase lines grouped by category with the decision in the row (accept,
// reject, private use, undo); a line opens in a drawer with its amounts and evidence, its
// classification changes in a form drawer, and one merchant's lines are decided at once in
// another. The backfill and the remembered merchants stay as they were.
export default function PurchasesSection({ t, ov }: { t: T; ov: TaxOverview }) {
  const cat = useCatalogue()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const year = ov.year?.year ?? 0
  const [search, setSearch] = useState(p.q)
  const q = useDebounced(search.trim(), 300)
  useEffect(() => {
    if (q !== p.q) set({ q })
  }, [q, p.q, set])
  const input = purchaseInput(year, {
    decision: p.decision,
    person: p.person,
    q: p.q,
    includeNone: p.none,
  })
  // Typing waits for a pause before asking the server (each query computes the register), and the
  // previous list stays on screen meanwhile.
  const data = useQuery(PurchaseService.method.listTaxPurchases, input, {
    placeholderData: (prev) => prev,
  })
  const patch = useTaxMutation(PurchaseService.method.updateTaxPurchaseLine)
  const [confirmed, setConfirmed] = useState<ReadonlySet<string>>(new Set())
  const pv = data.data?.overview
  const lines = useMemo(() => (pv?.groups ?? []).flatMap((g) => g.lines), [pv])
  const openId = p.open?.kind === 'tax_purchase_line' ? p.open.id : null
  // A link to a line the filter hides shows every decision.
  useEffect(() => {
    if (openId && pv && !data.isPlaceholderData && p.decision !== 'all') {
      if (!lines.some((l) => l.id === openId)) set({ decision: 'all' })
    }
  }, [openId, pv, lines, p.decision, data.isPlaceholderData, set])
  const editing = p.edit ? lines.find((l) => l.id === p.edit) : undefined
  const bulkMerchant = p.bulk
    ? (() => {
        const l = lines.find((x) => x.merchantNorm === p.bulk)
        return { norm: p.bulk, name: l?.merchant ?? p.bulk }
      })()
    : undefined
  const decide = (l: PurchaseLine, body: Omit<Parameters<typeof patch.mutate>[0], 'id'>) =>
    patch.mutate({ id: l.id, ...body })
  const groups: RecordGroup<PurchaseLine>[] = (pv?.groups ?? []).map((g) => ({
    id: g.category,
    label: cat.lineCategory(g.category),
    meta: (
      <span data-testid="tax-group-sum">
        {t('purchases.groupSumL')} <Amount value={amt(g.deductibleEur)} />
      </span>
    ),
    rows: g.lines,
  }))
  const pending = lines.filter((l) => l.decision === LineDecision.PENDING).length
  return (
    <section
      className={css.section}
      data-testid="tax-purchases"
      aria-label={t('expenses.purchases')}
    >
      <SectionHead title={t('purchases.title', { year })} lead={t('purchases.lead')} />
      {pv && pv.persons.length > 0 && (
        <div className={css.cards}>
          {pv.persons.map((x) => (
            <PauschCard
              key={x.userId}
              t={t}
              p={x}
              person={ov.persons.find((y) => y.userId === x.userId)}
            />
          ))}
        </div>
      )}
      <MutationError
        errors={[patch.error]}
        text={(reason) => t('purchases.failed', { reason })}
        testId="tax-purchases-error"
      />
      <RecordTracker
        testId="tax-purchases-tracker"
        actions={pv && <BackfillBanner t={t} year={year} pv={pv} />}
        kpis={
          pv && (
            <KpiStrip
              label={t('expenses.purchases')}
              items={[
                {
                  id: 'deductible',
                  label: t('purchases.kpi.deductible'),
                  value: (
                    <Amount
                      value={pv.groups.reduce((a, g) => a + num(g.deductibleEur), 0).toFixed(2)}
                    />
                  ),
                },
                { id: 'lines', label: t('purchases.kpi.lines'), value: String(lines.length) },
                {
                  id: 'pending',
                  label: t('purchases.kpi.pending'),
                  value: String(pending),
                  ...(pending > 0 ? { tone: 'warn' as const } : {}),
                },
              ]}
            />
          )
        }
        list={
          <RecordList<PurchaseLine>
            label={t('expenses.purchases')}
            testId="tax-purchases-list"
            rowTestId="tax-purchase-line"
            rows={lines}
            groups={groups}
            rowKey={(l) => l.id}
            rowName={(l) => l.description}
            titleLabel={t('purchases.col.line')}
            title={(l) => l.description}
            sub={(l) => <LineSub t={t} l={l} year={year} />}
            lead={() => <Icon name="receipt" size={16} />}
            rowData={(l) => ({ decision: decisionName(l.decision), category: l.category })}
            columns={[
              {
                id: 'evidence',
                label: t('purchases.col.evidence'),
                width: 'lg',
                priority: 'low',
                render: (l) => (
                  // biome-ignore lint/a11y/noStaticElementInteractions: keeps a chip's link from opening the row
                  // biome-ignore lint/a11y/useKeyWithClickEvents: the links inside handle keys
                  <span onClick={(e) => e.stopPropagation()}>
                    <EvidenceChips t={t} evidence={l.evidence} year={year} />
                  </span>
                ),
              },
              {
                id: 'amount',
                label: t('purchases.col.amount'),
                width: 'md',
                align: 'end',
                priority: 'low',
                render: (l) => <LineAmount t={t} l={l} />,
              },
              {
                id: 'deductible',
                label: t('purchases.deductible'),
                width: 'md',
                align: 'end',
                render: (l) =>
                  isDeductibleLine(l.category) ? (
                    <span>
                      <span data-testid="tax-line-deductible">
                        <Amount value={amt(l.deductibleThisYearEur)} />
                      </span>
                      {credit35a(l) && (
                        <span className={css.muted} data-testid="tax-line-35a-credit">
                          {' '}
                          {t('purchases.credit35a')} <Amount value={credit35a(l) ?? '0'} />
                        </span>
                      )}
                    </span>
                  ) : (
                    '—'
                  ),
              },
            ]}
            openId={openId}
            onOpen={(id) => set({ open: { kind: 'tax_purchase_line', id } })}
            decisions={(l) => {
              if (foreignMedical(l)) return undefined
              if (l.decision !== LineDecision.PENDING) {
                return [
                  {
                    label: t('line.undo'),
                    isDisabled: patch.isPending,
                    testId: 'tax-line-undo',
                    onPress: () => decide(l, { decision: LineDecision.PENDING }),
                  },
                ]
              }
              const confirm = needsConfirm(l)
              const out = []
              if (isDeductibleLine(l.category) && !blocked(l)) {
                out.push({
                  label: t('line.accept'),
                  primary: true,
                  isDisabled: patch.isPending || (confirm && !confirmed.has(l.id)),
                  testId: 'tax-line-accept',
                  onPress: () =>
                    decide(
                      l,
                      confirm
                        ? { decision: LineDecision.ACCEPTED, workShare: '1.0000' }
                        : { decision: LineDecision.ACCEPTED },
                    ),
                })
              }
              out.push({
                label: t('line.reject'),
                isDisabled: patch.isPending,
                testId: 'tax-line-reject',
                onPress: () => decide(l, { decision: LineDecision.REJECTED }),
              })
              return out
            }}
            menu={(l) => (
              <>
                {needsConfirm(l) && !foreignMedical(l) && (
                  <Checkbox
                    isSelected={confirmed.has(l.id)}
                    onChange={(v) =>
                      setConfirmed((prev) => {
                        const next = new Set(prev)
                        if (v) next.add(l.id)
                        else next.delete(l.id)
                        return next
                      })
                    }
                    data-testid="tax-line-confirm-work"
                    aria-label={t('line.confirmWork')}
                  >
                    {t('line.confirmWorkShort')}
                  </Checkbox>
                )}
                {l.decision === LineDecision.PENDING &&
                  isDeductibleLine(l.category) &&
                  blocked(l) && (
                    <span className={css.muted} data-testid="tax-line-blocked">
                      {t(blocked(l) ?? 'line.blocked.unpaid')}
                    </span>
                  )}
                <LineMenu
                  t={t}
                  l={l}
                  merchantPending={
                    lines.filter(
                      (x) =>
                        x.merchantNorm === l.merchantNorm && x.decision === LineDecision.PENDING,
                    ).length
                  }
                  busy={patch.isPending}
                  onDecide={decide}
                  onEdit={(id) => set({ edit: id })}
                  onBulk={(norm) => set({ bulk: norm })}
                />
              </>
            )}
            // A pending line is the register's suggestion (a rule, a remembered merchant, the
            // classifier), not an agent's plan: it keeps the neutral tone of a row that waits.
            tone={(l) =>
              l.decision !== LineDecision.PENDING && l.decision !== LineDecision.ACCEPTED
                ? 'dim'
                : undefined
            }
            toolbar={
              <Filters
                t={t}
                ov={ov}
                decision={p.decision}
                person={p.person}
                search={search}
                none={p.none}
                onDecision={(decision) => set({ decision })}
                onPerson={(person) => set({ person })}
                onSearch={setSearch}
                onNone={(none) => set({ none })}
              />
            }
            density={{ value: density, onChange: setDensity }}
            {...(data.isPending
              ? { status: <Skeleton rows={6} label={t('load.loading')} /> }
              : data.isError
                ? { status: <ErrorState error={data.error} onRetry={() => void data.refetch()} /> }
                : lines.length === 0
                  ? {
                      status: (
                        <p className={css.empty} data-testid="tax-purchases-empty">
                          {t('purchases.empty')}
                        </p>
                      ),
                    }
                  : {})}
          />
        }
        aside={<MerchantPrefs t={t} />}
      />
      {openId && (
        <LineDrawer
          t={t}
          ov={ov}
          lines={lines}
          id={openId}
          year={year}
          loading={data.isPending}
          busy={patch.isPending}
          onDecide={decide}
          onOpen={(id) => set({ open: { kind: 'tax_purchase_line', id } })}
          onEdit={(id) => set({ edit: id })}
          onBulk={(norm) => set({ bulk: norm })}
          onClose={() => set({ open: null })}
        />
      )}
      <LineForm
        t={t}
        line={editing}
        persons={ov.persons}
        open={editing !== undefined}
        onClose={() => set({ edit: '' })}
      />
      <BulkForm
        t={t}
        year={year}
        merchant={bulkMerchant}
        open={bulkMerchant !== undefined}
        onClose={() => set({ bulk: '' })}
      />
    </section>
  )
}

function Filters({
  t,
  ov,
  decision,
  person,
  search,
  none,
  onDecision,
  onPerson,
  onSearch,
  onNone,
}: {
  t: T
  ov: TaxOverview
  decision: DecisionFilter
  person: string
  search: string
  none: boolean
  onDecision: (d: DecisionFilter) => void
  onPerson: (p: string) => void
  onSearch: (q: string) => void
  onNone: (v: boolean) => void
}) {
  const ALL = '-'
  return (
    <div className={css.toolbar}>
      <div className={css.segScroll}>
        <SegmentedControl<DecisionFilter>
          label={t('purchases.filter')}
          value={decision}
          onChange={onDecision}
          options={DECISIONS.map((d) => ({ value: d, label: t(`purchases.decision.${d}`) }))}
        />
      </div>
      {ov.persons.length > 1 && (
        <Select<string>
          label={t('purchases.person')}
          value={person || ALL}
          options={[
            { id: ALL, label: t('purchases.person.all') },
            ...ov.persons.map((x) => ({ id: x.userId, label: personName(t, x) })),
          ]}
          onChange={(v) => onPerson(v && v !== ALL ? v : '')}
        />
      )}
      <TextField
        label={t('purchases.search')}
        value={search}
        onChange={onSearch}
        data-testid="tax-purchases-search"
      />
      <Switch isSelected={none} onChange={onNone} data-testid="tax-purchases-include-none">
        {t('purchases.includeNone')}
      </Switch>
    </div>
  )
}

// The line's date, merchant and the chips that need a look: the depreciation, the flags, another
// tax year, private, in the joint return, the subscription note.
function LineSub({ t, l, year }: { t: T; l: PurchaseLine; year: number }) {
  const { fmt } = useLocale()
  return (
    <span className={css.claim}>
      <span>
        {fmt.date(l.paidOn)} · {l.merchant}
        {l.qty && Number(l.qty) > 1 ? ` · ${t('line.qty', { qty: l.qty })}` : ''}
      </span>
      {l.gwgStatus && (
        <span data-testid="tax-line-method">
          <Chip>{deprLabel(t, depreciationName(l.gwgStatus.method), l)}</Chip>
        </span>
      )}
      {l.flags.map((f) => (
        <Chip key={f} tone={WARN_FLAGS.has(f) ? 'warn' : 'neutral'}>
          {t(`flag.${flagName(f)}` as never)}
        </Chip>
      ))}
      {l.taxYear !== year && isDeductibleLine(l.category) && (
        <Chip>{t('purchases.fromYear', { year: l.taxYear })}</Chip>
      )}
      {l.visibility === Visibility.PRIVATE && <Chip tone="private">{t('purchases.private')}</Chip>}
      {l.itemVisibility === Visibility.HOUSEHOLD && l.visibility === Visibility.PRIVATE && (
        <Chip tone="ok">{t('purchases.inReturn')}</Chip>
      )}
      {l.classifier === 'rule:subscription_path' && (
        <span className={css.muted}>{t('purchases.subscriptionNote')}</span>
      )}
    </span>
  )
}

function LineAmount({ t, l }: { t: T; l: PurchaseLine }) {
  const { fmt } = useLocale()
  return (
    <span>
      {l.amountEur ? (
        <Amount value={amt(l.amountEur)} />
      ) : (
        <span className={css.muted}>
          {t('line.orig', { amount: l.amountOrig ?? '?', currency: l.currency })}
        </span>
      )}
      {l.amountEur && l.currency !== 'EUR' && l.amountOrig && (
        <span className={css.muted} data-testid="tax-line-orig">
          {' '}
          {l.fxSource === PurchaseLineFxSource.ECB && l.fxRate && l.fxRateDay
            ? t('line.origECB', {
                amount: l.amountOrig,
                currency: l.currency,
                rate: fmt.number(Number(l.fxRate), 4),
                date: fmt.date(l.fxRateDay),
              })
            : t('line.orig', { amount: l.amountOrig, currency: l.currency })}
        </span>
      )}
    </span>
  )
}

// One person's own Werbungskosten (commute + home office + confirmed purchases) against the
// Arbeitnehmer-Pauschbetrag, with the suggested purchases as the ghost part of the bar.
function PauschCard({ t, p, person }: { t: T; p: PurchasePerson; person: TaxPerson | undefined }) {
  const { fmt } = useLocale()
  const actual = num(p.commuteEur) + num(p.homeofficeEur) + num(p.wkConfirmedEur)
  const lump = num(p.pauschbetragEur)
  const name = personName(t, person)
  const state =
    p.itemizingBeats === Beats.YES
      ? 'yes'
      : p.itemizingBeats === Beats.IF_ACCEPTED
        ? 'if_accepted'
        : 'none'
  const verdict =
    state === 'yes'
      ? t('pausch.beats', { gain: fmt.money(amt(p.gainEur)) })
      : state === 'if_accepted'
        ? t('pausch.ifAccepted', { gain: fmt.money(amt(p.gainIfAcceptedEur)) })
        : t('pausch.below', { gap: fmt.money(Math.max(0, lump - actual).toFixed(2)) })
  return (
    <section
      className={css.card}
      data-testid="tax-pausch"
      data-state={state}
      aria-label={t('pausch.title', { person: name })}
    >
      <div className={css.cardHead}>
        <h3 className={css.cardTitle}>{name}</h3>
      </div>
      <p className={css.text} data-testid="tax-pausch-verdict">
        {verdict}
      </p>
      <ThresholdBar
        fill={actual}
        ghost={num(p.wkSuggestedEur)}
        marker={lump}
        label={t('pausch.title', { person: name })}
      />
      <p className={css.muted}>
        {t('pausch.commute', { amount: fmt.money(amt(p.commuteEur)) })} ·{' '}
        {t('pausch.homeoffice', { amount: fmt.money(amt(p.homeofficeEur)) })} ·{' '}
        {t('pausch.confirmed', { amount: fmt.money(amt(p.wkConfirmedEur)) })}
        {num(p.wkSuggestedEur) > 0 &&
          ` · ${t('pausch.suggested', { amount: fmt.money(amt(p.wkSuggestedEur)) })}`}
        {` · ${t('pausch.marker', { amount: fmt.money(amt(p.pauschbetragEur)) })}`}
      </p>
    </section>
  )
}

// The backfill of a year: «none» nothing collected yet, «pending» collected and only the
// classification waits for the owner's go-ahead, «classifying» under way.
function BackfillBanner({ t, year, pv }: { t: T; year: number; pv: PurchaseOverview }) {
  const [ask, setAsk] = useState(false)
  const est = useQuery(PurchaseService.method.getTaxPurchaseBackfill, { year }, { enabled: ask })
  const start = useTaxMutation(PurchaseService.method.startTaxPurchaseBackfill)
  const state = pv.backfill?.state
  if (state === Backfill.CLASSIFYING) {
    return (
      <p className={css.warn} role="status" data-testid="tax-backfill-progress">
        {t('backfill.classifying', { count: pv.backfill?.unclassified ?? 0 })}
      </p>
    )
  }
  if (state !== Backfill.NONE && state !== Backfill.PENDING) return null
  const e = est.data?.estimate
  return (
    <div
      className={css.card}
      data-testid="tax-backfill"
      data-state={state === Backfill.PENDING ? 'pending' : 'none'}
    >
      <p className={css.text}>
        {state === Backfill.PENDING
          ? t('backfill.pending', { year, count: pv.backfill?.unclassified ?? 0 })
          : t('backfill.banner', { year })}
      </p>
      {e && (
        <p className={css.muted}>
          {t('backfill.estimate', {
            lines: e.lines,
            llm: e.linesNeedingLlm,
            usd: e.estUsd.toFixed(2),
          })}
        </p>
      )}
      {start.isSuccess && <p className={css.muted}>{t('backfill.started')}</p>}
      <MutationError
        errors={[est.error, start.error]}
        text={(reason) => t('purchases.failed', { reason })}
      />
      <div className={css.actions}>
        {!e ? (
          <Button
            data-testid="tax-backfill-check"
            isDisabled={est.isFetching}
            onPress={() => setAsk(true)}
          >
            {t('backfill.check')}
          </Button>
        ) : (
          <Button
            variant="pri"
            data-testid="tax-backfill-start"
            isDisabled={start.isPending || start.isSuccess}
            onPress={() => start.mutate({ year, confirm: true })}
          >
            {state === Backfill.PENDING ? t('backfill.classify') : t('backfill.start')}
          </Button>
        )}
      </div>
    </div>
  )
}

// A row's «⋯»: what the drawer offers in one click without opening it: the work share (100, 50,
// 20 % or another in the form), private use, the classification form, and all pending lines of the
// merchant at once (the bulk form).
function LineMenu({
  t,
  l,
  merchantPending,
  busy,
  onDecide,
  onEdit,
  onBulk,
}: {
  t: T
  l: PurchaseLine
  merchantPending: number
  busy: boolean
  onDecide: (l: PurchaseLine, body: { workShare?: string; privateUse?: boolean }) => void
  onEdit: (id: string) => void
  onBulk: (norm: string) => void
}) {
  if (foreignMedical(l)) return null
  const pending = l.decision === LineDecision.PENDING
  const share = l.category.startsWith('wk.') && pending
  const custom = !SHARES.includes(l.workShare as (typeof SHARES)[number])
  return (
    <MenuButton
      label={t('line.more', { line: l.description })}
      iconOnly
      size="sm"
      onAction={(key) => {
        const k = String(key)
        if (k.startsWith('share:')) {
          const v = k.slice('share:'.length)
          // The pressed share is already set: sending it again would count as an explicit
          // choice and skip the ≥ 90 % work-use confirmation.
          if (v === 'custom') onEdit(l.id)
          else if (v !== l.workShare) onDecide(l, { workShare: v })
        } else if (k === 'private') onDecide(l, { privateUse: true })
        else if (k === 'edit') onEdit(l.id)
        else if (k === 'bulk') onBulk(l.merchantNorm)
      }}
    >
      {share && (
        <MenuSection title={t('line.share')}>
          {[...SHARES, 'custom' as const].map((v) => {
            const on = v === 'custom' ? custom : l.workShare === v
            return (
              <MenuItem
                key={v}
                id={`share:${v}`}
                isDisabled={busy}
                data-testid={`tax-line-share-${v === 'custom' ? 'custom' : Math.round(Number(v) * 100)}`}
                {...(on ? { hint: t('line.share.current') } : {})}
              >
                {v === 'custom'
                  ? custom
                    ? `${Math.round(Number(l.workShare) * 100)} % · ${t('line.share.custom')}`
                    : `${t('line.share.custom')}…`
                  : `${Math.round(Number(v) * 100)} %`}
              </MenuItem>
            )
          })}
        </MenuSection>
      )}
      {share && <MenuSeparator />}
      {share && (
        <MenuItem id="private" isDisabled={busy} data-testid="tax-line-private">
          {t('line.privateUse')}
        </MenuItem>
      )}
      {l.isMine && (
        <MenuItem id="edit" data-testid="tax-line-edit">
          {t('line.edit')}
        </MenuItem>
      )}
      {merchantPending > 0 && (
        <MenuItem id="bulk" data-testid="tax-bulk-open">
          {t('bulk.open', { merchant: l.merchant })}
        </MenuItem>
      )}
    </MenuButton>
  )
}

type DrawerTab = 'details' | 'evidence'

function LineDrawer({
  t,
  ov,
  lines,
  id,
  year,
  loading,
  busy,
  onDecide,
  onOpen,
  onEdit,
  onBulk,
  onClose,
}: {
  t: T
  ov: TaxOverview
  lines: readonly PurchaseLine[]
  id: string
  year: number
  loading: boolean
  busy: boolean
  onDecide: (
    l: PurchaseLine,
    body: {
      decision?: LineDecision
      workShare?: string
      personUserId?: string
      privateUse?: boolean
    },
  ) => void
  onOpen: (id: string) => void
  onEdit: (id: string) => void
  onBulk: (norm: string) => void
  onClose: () => void
}) {
  const cat = useCatalogue()
  const { fmt } = useLocale()
  const [tab, setTab] = useState<DrawerTab>('details')
  const ids = lines.map((l) => l.id)
  const at = ids.indexOf(id)
  const l = lines[at]
  const common = {
    open: true,
    onClose,
    kind: t('drawer.kind'),
    icon: 'receipt' as const,
    testId: 'tax-line-drawer',
    closeTestId: 'tax-line-drawer-close',
    nav: {
      onPrev: at > 0 ? () => onOpen(ids[at - 1] ?? '') : undefined,
      onNext: at >= 0 && at < ids.length - 1 ? () => onOpen(ids[at + 1] ?? '') : undefined,
      ...(at >= 0 ? { index: at, total: ids.length } : {}),
    },
  }
  if (!l) {
    return (
      <RecordDrawer
        {...common}
        status={loading ? <Skeleton rows={4} /> : <p className={css.empty}>{t('drawer.gone')}</p>}
      />
    )
  }
  const isWK = l.category.startsWith('wk.')
  const pending = l.decision === LineDecision.PENDING
  const custom = !SHARES.includes(l.workShare as (typeof SHARES)[number])
  const tabs: RecordTab<DrawerTab>[] = [
    {
      id: 'details',
      label: t('drawer.tab.details'),
      render: () => (
        <div className={css.pad}>
          <p className={css.muted}>
            {t('drawer.paid', {
              date: fmt.date(l.paidOn),
              channel: t(
                `channel.${nameOf(PurchaseLinePaymentChannelSchema, l.paymentChannel) || 'unknown'}` as never,
              ),
            })}
            {l.reason && <> · {t('drawer.reason', { reason: reasonLabel(t, l.reason) })}</>}
          </p>
          <LineSub t={t} l={l} year={year} />
          <dl className={css.facts}>
            <div>
              <dt>{t('drawer.category')}</dt>
              <dd>{cat.lineCategory(l.category)}</dd>
            </div>
            <div>
              <dt>{t('purchases.col.amount')}</dt>
              <dd>
                <LineAmount t={t} l={l} />
              </dd>
            </div>
            {isDeductibleLine(l.category) && (
              <div>
                <dt>{t('purchases.deductible')}</dt>
                <dd>
                  <Amount value={amt(l.deductibleThisYearEur)} />
                </dd>
              </div>
            )}
            {isWK && (
              <div>
                <dt>{t('line.person')}</dt>
                <dd>
                  {personName(
                    t,
                    ov.persons.find((x) => x.userId === l.personUserId),
                  )}
                </dd>
              </div>
            )}
          </dl>
          {isWK && pending && (
            <div className={css.claim}>
              <SegmentedControl<string>
                label={t('line.share')}
                value={custom ? 'custom' : l.workShare}
                onChange={(v) => {
                  if (v === 'custom') onEdit(l.id)
                  // The pressed share is already set: sending it again would count as an
                  // explicit choice and skip the ≥ 90 % work-use confirmation.
                  else if (v !== l.workShare) onDecide(l, { workShare: v })
                }}
                isDisabled={busy}
                options={[
                  ...SHARES.map((s) => ({
                    value: s,
                    label: `${Math.round(Number(s) * 100)} %`,
                  })),
                  {
                    value: 'custom',
                    label: custom
                      ? `${Math.round(Number(l.workShare) * 100)} %`
                      : t('line.share.custom'),
                  },
                ]}
              />
            </div>
          )}
          {isWK && pending && ov.persons.length > 1 && l.isMine && (
            <Select<string>
              label={t('line.person')}
              value={l.personUserId ?? null}
              isDisabled={busy}
              options={ov.persons.map((x) => ({ id: x.userId, label: personName(t, x) }))}
              onChange={(v) => v && v !== l.personUserId && onDecide(l, { personUserId: v })}
            />
          )}
        </div>
      ),
    },
    {
      id: 'evidence',
      label: t('drawer.evidence'),
      count: l.evidence.length,
      render: () => (
        <div className={css.pad}>
          <EvidenceChips t={t} evidence={l.evidence} year={year} detailed />
        </div>
      ),
    },
  ]
  return (
    <RecordDrawer<DrawerTab>
      {...common}
      title={l.description}
      amount={<Amount value={amt(l.amountEur)} size="xl" />}
      meta={
        <>
          <Chip tone={pending ? 'warn' : l.decision === LineDecision.ACCEPTED ? 'ok' : 'neutral'}>
            {t(`line.decision.${decisionName(l.decision)}` as never)}
          </Chip>
          <Chip>{cat.lineCategory(l.category)}</Chip>
        </>
      }
      byline={l.merchant}
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
      footer={
        <div className={css.foot}>
          {!foreignMedical(l) &&
            pending &&
            isDeductibleLine(l.category) &&
            !blocked(l) &&
            !needsConfirm(l) && (
              <Button
                variant="pri"
                isDisabled={busy}
                data-testid="tax-drawer-accept"
                onPress={() => onDecide(l, { decision: LineDecision.ACCEPTED })}
              >
                {t('line.accept')}
              </Button>
            )}
          {!foreignMedical(l) && pending && (
            <Button
              isDisabled={busy}
              onPress={() => onDecide(l, { decision: LineDecision.REJECTED })}
            >
              {t('line.reject')}
            </Button>
          )}
          {!foreignMedical(l) && !pending && (
            <Button
              variant="ghost"
              isDisabled={busy}
              onPress={() => onDecide(l, { decision: LineDecision.PENDING })}
            >
              {t('line.undo')}
            </Button>
          )}
          <span className={css.grow} />
          {pending && (
            <Button
              variant="ghost"
              data-testid="tax-bulk-open"
              onPress={() => onBulk(l.merchantNorm)}
            >
              {t('bulk.open', { merchant: l.merchant })}
            </Button>
          )}
          <Button data-testid="tax-line-edit" onPress={() => onEdit(l.id)}>
            {t('line.edit')}
          </Button>
        </div>
      }
    />
  )
}

// The merchants the person told the register to remember (bulk «запомнить», «Никогда не
// предлагать»), each with a way to forget it; loaded when unfolded.
function MerchantPrefs({ t }: { t: T }) {
  const cat = useCatalogue()
  const [open, setOpen] = useState(false)
  const prefs = useQuery(PurchaseService.method.listTaxPurchasePrefs, {}, { enabled: open })
  const forget = useTaxMutation(PurchaseService.method.deleteTaxPurchasePref)
  const list = prefs.data?.prefs ?? []
  return (
    <section
      className={css.card}
      data-testid="tax-purchase-prefs"
      aria-labelledby="tax-prefs-title"
    >
      <div className={css.cardHead}>
        <h3 id="tax-prefs-title" className={css.cardTitle}>
          {t('purchases.prefs')}
        </h3>
        <Button size="sm" variant="ghost" aria-expanded={open} onPress={() => setOpen((v) => !v)}>
          {open ? t('purchases.prefs.hide') : t('purchases.prefs.show')}
        </Button>
      </div>
      <MutationError
        errors={[prefs.error, forget.error]}
        text={(reason) => t('purchases.failed', { reason })}
      />
      {open &&
        (prefs.isPending ? (
          <Skeleton rows={2} />
        ) : list.length === 0 ? (
          <p className={css.muted}>{t('purchases.prefs.empty')}</p>
        ) : (
          <ul className={css.list}>
            {list.map((x) => (
              <li key={x.id} className={css.item} data-testid="tax-purchase-pref">
                <span className={css.itemMain}>
                  <p className={css.itemTitle}>{x.merchantNorm}</p>
                  <p className={css.itemSub}>
                    {x.action === PurchasePrefAction.IGNORE
                      ? t('purchases.prefs.ignore')
                      : [
                          x.category ? cat.lineCategory(x.category) : '',
                          x.workShare ? `${Math.round(Number(x.workShare) * 100)} %` : '',
                          x.autoAccept ? t('purchases.prefs.auto') : '',
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                  </p>
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={forget.isPending}
                  aria-label={`${t('purchases.prefs.forget')}: ${x.merchantNorm}`}
                  onPress={() => forget.mutate({ id: x.id })}
                >
                  {t('purchases.prefs.forget')}
                </Button>
              </li>
            ))}
          </ul>
        ))}
    </section>
  )
}
