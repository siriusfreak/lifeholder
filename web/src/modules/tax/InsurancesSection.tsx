import type { MessageInitShape } from '@bufbuild/protobuf'
import { useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import {
  CheckCtl,
  DateCtl,
  MoneyCtl,
  optionalAmount,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import type { TaxOverview } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  Assessment,
  CreateTaxInsuranceRequestSchema,
  CreateTaxInsuranceRequestVisibility,
  type Insurance,
  InsuranceOrigin,
  type InsurancePool,
  InsurancePoolSchema,
  InsuranceService,
  InsuranceStatus,
  InsuranceStatusSchema,
  InsuranceType,
  InsuranceTypeSchema,
  InsuranceVisibility,
  InsuranceYearAmountsAmountSourceSchema,
  ItemStatus,
  ItemStatusSchema,
  type SetTaxInsuranceYearRequestSchema,
  UpdateTaxInsuranceRequestSchema,
  UpdateTaxInsuranceRequestVisibility,
  type VorsorgeSummary,
} from '../../gen/lifeholder/taxinsurance/v1/taxinsurance_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { type Catalogue, useCatalogue } from './catalogue.tsx'
import css from './expenses.module.css'
import {
  Calc,
  decimalOf,
  editText,
  MutationError,
  SectionHead,
  shareProblem,
  ThresholdBar,
  useTaxMutation,
} from './expenses.tsx'
import { messages } from './i18n.ts'
import { EvidenceChips, whoLabel } from './parts.tsx'
import { amt, nameOf, num } from './rpc.ts'
import type { T } from './shared.tsx'

// The policy open in the drawer (?open=tax_insurance:<id>), the forms (?add=1 a new policy,
// ?edit=<id>) and the dismissed ones (?dismissed=1).
const schema = {
  open: param.open(),
  add: param.flag(),
  edit: param.string({ max: 64 }),
  dismissed: param.flag(),
}

// Pools whose rows are shown dimmed with the reason (they never count).
const DIM_POOLS = new Set(['none', 'payroll', 'riester'])

const typeName = (v: InsuranceType) => nameOf(InsuranceTypeSchema, v) || 'unknown'
const typeOf = (name: string) =>
  InsuranceType[name.toUpperCase() as keyof typeof InsuranceType] ?? InsuranceType.UNKNOWN
const poolName = (v: InsurancePool) => nameOf(InsurancePoolSchema, v) || 'unknown'

// A policy type's label: the year's catalogue names the types of its insurance register.
function typeLabel(cat: Catalogue, v: InsuranceType): string {
  return cat.insuranceType(typeName(v))
}

// The type options: the likely candidates first, then every type of the catalogue.
function typeOptions(t: T, cat: Catalogue, candidates: readonly InsuranceType[]) {
  const likely = candidates.map(typeName)
  const rest = (cat.data?.insuranceTypes ?? []).map((e) => e.key).filter((x) => !likely.includes(x))
  return [
    ...likely.map((x) => ({ id: x, label: `${cat.insuranceType(x)} · ${t('ins.likely')}` })),
    ...rest.map((x) => ({ id: x, label: cat.insuranceType(x) })),
  ]
}

const EXPLAIN = new Set([
  'basis',
  'sonstige',
  'altersvorsorge',
  'riester_provider',
  'werbungskosten',
  'not_deductible',
  'payroll',
  'bav_payroll',
  'unknown_type',
  'not_policyholder',
  'lv_after_2004',
  'kfz_haftpflicht_part',
  'unfall_split',
  'rechtsschutz_work_part',
  'pkv_basis_part',
  'lv_alt_88',
])
const explain = (t: T, code: string) =>
  t(`ins.explain.${EXPLAIN.has(code) ? code : 'unknown_type'}` as never)

const MISSING = new Set([
  'unknown_type',
  'kfz_split',
  'rechtsschutz_split',
  'pkv_basis',
  'contract_start',
  'gkv_voluntary',
  'policyholder',
])
const missing = (t: T, code: string) =>
  t(`ins.missing.${MISSING.has(code) ? code : 'unknown_type'}` as never)

// «Налоги → Расходы → Страховки»: the Höchstbetrag of the sonstige Vorsorge, then every policy of
// the year with its type, Versicherungsnehmer, what was paid and from where, the deductible part
// and the honest marginal effect. A policy opens in a drawer (an unknown type is picked there);
// a new policy and a policy's changes are form drawers.
export default function InsurancesSection({ t, ov }: { t: T; ov: TaxOverview }) {
  const cat = useCatalogue()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const year = ov.year?.year ?? 0
  const q = useQuery(InsuranceService.method.listTaxInsurances, { year })
  const update = useTaxMutation(InsuranceService.method.updateTaxInsurance)
  const data = q.data?.overview
  const all = data?.insurances ?? []
  const dismissed = all.filter((x) => x.status === InsuranceStatus.DISMISSED)
  const rows = all.filter((x) => p.dismissed || x.status !== InsuranceStatus.DISMISSED)
  const openId = p.open?.kind === 'tax_insurance' ? p.open.id : null
  const editing = p.edit ? all.find((x) => x.id === p.edit) : undefined
  const counted = all.filter(
    (x) => !DIM_POOLS.has(poolName(x.pool)) && x.status !== InsuranceStatus.DISMISSED,
  )
  return (
    <section className={css.section} data-testid="tax-insurances" aria-label={t('ins.section')}>
      <SectionHead
        title={t('ins.title', { year })}
        lead={t('ins.intro')}
        actions={
          <Button variant="pri" data-testid="tax-ins-add" onPress={() => set({ add: true })}>
            <Icon name="plus" size={16} />
            {t('ins.add')}
          </Button>
        }
      />
      <MutationError
        errors={[update.error]}
        text={(reason) => t('ins.failed', { reason })}
        testId="tax-ins-error"
      />
      {q.isPending ? (
        <Skeleton rows={6} label={t('load.loading')} />
      ) : q.isError || !data ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="tax-ins-tracker"
          kpis={
            <KpiStrip
              label={t('ins.section')}
              items={[
                {
                  id: 'deductible',
                  label: t('ins.kpi.deductible'),
                  value: <Amount value={amt(data.vorsorge?.deductibleEur)} />,
                },
                {
                  id: 'cap',
                  label: t('ins.kpi.cap'),
                  value: <Amount value={amt(data.vorsorge?.capEur)} />,
                  ...(data.vorsorge?.absorbed ? { tone: 'warn' as const } : {}),
                },
                { id: 'count', label: t('ins.kpi.count'), value: String(counted.length) },
                {
                  id: 'missing',
                  label: t('ins.kpi.missing'),
                  value: String(all.filter((x) => x.missing.length > 0).length),
                  ...(all.some((x) => x.missing.length > 0) ? { tone: 'warn' as const } : {}),
                },
              ]}
            />
          }
          actions={data.vorsorge && <CapCard t={t} v={data.vorsorge} year={year} />}
          list={
            <RecordList<Insurance>
              label={t('ins.section')}
              testId="tax-ins-list"
              rowTestId="tax-ins-row"
              rows={rows}
              rowKey={(x) => x.id}
              rowName={(x) => x.name}
              titleLabel={t('ins.col.type')}
              title={(x) =>
                x.insType === InsuranceType.UNKNOWN
                  ? t('ins.typeUnknown')
                  : typeLabel(cat, x.insType)
              }
              sub={(x) => (x.name !== x.insurer ? `${x.name} · ${x.insurer}` : x.insurer)}
              lead={() => <Icon name="shield" size={16} />}
              columns={[
                {
                  id: 'who',
                  label: t('ins.col.who'),
                  width: 'sm',
                  priority: 'low',
                  render: (x) => whoLabel(t, x.policyholderUserId, ov.persons),
                },
                {
                  id: 'paid',
                  label: t('ins.col.paid'),
                  width: 'md',
                  align: 'end',
                  priority: 'low',
                  render: (x) => <Amount value={amt(x.year?.amountEur)} />,
                },
                {
                  id: 'deductible',
                  label: t('ins.col.deductible'),
                  width: 'sm',
                  align: 'end',
                  render: (x) => (
                    <span data-testid="tax-ins-deductible">
                      {DIM_POOLS.has(poolName(x.pool)) ? (
                        '—'
                      ) : (
                        <Amount value={amt(x.deductibleEur)} />
                      )}
                    </span>
                  ),
                },
                {
                  id: 'effect',
                  label: t('ins.col.effect'),
                  width: 'sm',
                  align: 'end',
                  priority: 'low',
                  render: (x) => (
                    <span data-testid="tax-ins-effect">
                      {x.effectEur ? <Amount value={amt(x.effectEur)} /> : '—'}
                    </span>
                  ),
                },
                {
                  id: 'status',
                  label: t('ins.col.status'),
                  width: 'md',
                  render: (x) => <StatusChips t={t} x={x} />,
                },
              ]}
              openId={openId}
              onOpen={(id) => set({ open: { kind: 'tax_insurance', id } })}
              rowData={(x) => ({ pool: poolName(x.pool) })}
              tone={(x) =>
                x.status === InsuranceStatus.DISMISSED || DIM_POOLS.has(poolName(x.pool))
                  ? 'dim'
                  : x.missing.length > 0
                    ? 'attn'
                    : undefined
              }
              toolbar={
                dismissed.length > 0 ? (
                  <div className={css.claim}>
                    <Switch
                      isSelected={p.dismissed}
                      onChange={(v) => set({ dismissed: v })}
                      data-testid="tax-ins-show-dismissed"
                    >
                      {t('ins.showDismissed')} ({dismissed.length})
                    </Switch>
                  </div>
                ) : undefined
              }
              density={{ value: density, onChange: setDensity }}
              {...(rows.length === 0
                ? {
                    status: (
                      <p className={css.empty} data-testid="tax-ins-empty">
                        {t('ins.empty')}
                      </p>
                    ),
                  }
                : {})}
            />
          }
        />
      )}
      {openId && data && (
        <InsuranceDrawer
          t={t}
          ov={ov}
          rows={rows}
          all={all}
          id={openId}
          busy={update.isPending}
          onStatus={(x, status) => update.mutate({ id: x.id, year, status })}
          onType={(x, insType) => update.mutate({ id: x.id, year, insType })}
          onOpen={(id) => set({ open: { kind: 'tax_insurance', id } })}
          onEdit={(id) => set({ edit: id })}
          onClose={() => set({ open: null })}
        />
      )}
      <InsuranceForm
        t={t}
        ov={ov}
        ins={undefined}
        open={p.add}
        onClose={() => set({ add: false })}
      />
      <InsuranceForm
        t={t}
        ov={ov}
        ins={editing}
        open={editing !== undefined}
        onClose={() => set({ edit: '' })}
      />
    </section>
  )
}

function StatusChips({ t, x }: { t: T; x: Insurance }) {
  return (
    <span className={css.claim}>
      {x.missing.map((m) => (
        <span key={m} data-testid="tax-ins-missing">
          <Chip tone="warn">{missing(t, m)}</Chip>
        </span>
      ))}
      {x.itemStatus !== undefined && (
        <Chip tone={x.itemStatus === ItemStatus.CONFIRMED ? 'ok' : 'neutral'}>
          {t(`ins.item.${nameOf(ItemStatusSchema, x.itemStatus) || 'suggested'}` as never)}
        </Chip>
      )}
      {x.visibility === InsuranceVisibility.PRIVATE && (
        <Chip tone="private">{t('ins.private')}</Chip>
      )}
      {x.status === InsuranceStatus.DISMISSED && <Chip>{t('ins.status.dismissed')}</Chip>}
    </span>
  )
}

// The sonstige Vorsorge Höchstbetrag of the chosen assessment: Basis KV/PV and other insurance as
// a stacked bar against the cap. When Basis alone reaches the cap, no other insurance changes the
// tax — said plainly, with the effect 0 € the rows show.
function CapCard({ t, v, year }: { t: T; v: VorsorgeSummary; year: number }) {
  const { fmt } = useLocale()
  return (
    <section
      className={css.card}
      data-testid="tax-vorsorge-cap"
      data-absorbed={v.absorbed ? 'true' : 'false'}
      aria-labelledby="tax-cap-title"
    >
      <div className={css.cardHead}>
        <h3 id="tax-cap-title" className={css.cardTitle}>
          {t('cap.title', { year })}
        </h3>
        <Chip>{v.assessment === Assessment.JOINT ? t('cap.joint') : t('cap.separate')}</Chip>
      </div>
      <p className={css.muted} data-testid="tax-cap-text">
        {v.absorbed
          ? t('cap.absorbed', { cap: fmt.money(amt(v.capEur)), basis: fmt.money(amt(v.basisEur)) })
          : t('cap.headroom', {
              cap: fmt.money(amt(v.capEur)),
              basis: fmt.money(amt(v.basisEur)),
              headroom: fmt.money(amt(v.headroomEur)),
            })}
      </p>
      <ThresholdBar
        fill={num(v.basisEur)}
        ghost={num(v.otherEur)}
        marker={num(v.capEur)}
        label={t('cap.title', { year })}
      />
      <Calc
        rows={[
          { label: t('cap.basisL'), value: amt(v.basisEur) },
          { label: t('cap.otherL'), value: amt(v.otherEur) },
          { label: t('cap.markerL'), value: amt(v.capEur), total: true },
        ]}
      />
    </section>
  )
}

type DrawerTab = 'details' | 'evidence'

function InsuranceDrawer({
  t,
  ov,
  rows,
  all,
  id,
  busy,
  onStatus,
  onType,
  onOpen,
  onEdit,
  onClose,
}: {
  t: T
  ov: TaxOverview
  rows: readonly Insurance[]
  all: readonly Insurance[]
  id: string
  busy: boolean
  onStatus: (x: Insurance, s: InsuranceStatus) => void
  onType: (x: Insurance, v: InsuranceType) => void
  onOpen: (id: string) => void
  onEdit: (id: string) => void
  onClose: () => void
}) {
  const cat = useCatalogue()
  const { fmt } = useLocale()
  const [tab, setTab] = useState<DrawerTab>('details')
  const { confirm, dialog } = useConfirm()
  const remove = useTaxMutation(InsuranceService.method.deleteTaxInsurance)
  const year = ov.year?.year ?? 0
  const ids = rows.map((x) => x.id)
  const at = ids.indexOf(id)
  const x = all.find((i) => i.id === id)
  const common = {
    open: true,
    onClose,
    kind: t('ins.kind'),
    icon: 'shield' as const,
    testId: 'tax-ins-drawer',
    closeTestId: 'tax-ins-drawer-close',
    nav: {
      onPrev: at > 0 ? () => onOpen(ids[at - 1] ?? '') : undefined,
      onNext: at >= 0 && at < ids.length - 1 ? () => onOpen(ids[at + 1] ?? '') : undefined,
      ...(at >= 0 ? { index: at, total: ids.length } : {}),
    },
  }
  if (!x) return <RecordDrawer {...common} status={<p className={css.empty}>{t('ins.gone')}</p>} />
  const dim = DIM_POOLS.has(poolName(x.pool))
  const y = x.year
  const tabs: RecordTab<DrawerTab>[] = [
    {
      id: 'details',
      label: t('ins.tab.details'),
      render: () => (
        <div className={css.pad}>
          {x.insType === InsuranceType.UNKNOWN && (
            <Select<string>
              label={t('ins.pickType')}
              value={null}
              isDisabled={busy}
              options={typeOptions(t, cat, x.candidates)}
              onChange={(v) => v && onType(x, typeOf(v))}
            />
          )}
          {dim ? (
            <p className={css.warn} data-testid="tax-ins-reason">
              {t('ins.notDeductible', { reason: explain(t, x.explainCode) })}
            </p>
          ) : (
            x.explainCode && <p className={css.muted}>{explain(t, x.explainCode)}</p>
          )}
          <Calc
            rows={[
              {
                label: (
                  <>
                    {t('ins.col.paid')}{' '}
                    <span data-testid="tax-ins-source">
                      <Chip>
                        {t(
                          `ins.source.${nameOf(InsuranceYearAmountsAmountSourceSchema, y?.amountSource ?? 0) || 'none'}` as never,
                        )}
                      </Chip>
                    </span>
                  </>
                ),
                value: amt(y?.amountEur),
              },
              ...(num(y?.refundEur) > 0
                ? [{ label: t('ins.refundL'), value: `-${amt(y?.refundEur)}` }]
                : []),
              ...(x.estimateEur ? [{ label: t('ins.estimateL'), value: amt(x.estimateEur) }] : []),
              {
                label: t('ins.col.deductible'),
                value: dim ? <span>—</span> : amt(x.deductibleEur),
                total: true,
              },
              {
                label: t('ins.col.effect'),
                value: x.effectEur ? amt(x.effectEur) : <span>—</span>,
              },
            ]}
          />
          <dl className={css.facts}>
            <div>
              <dt>{t('ins.col.who')}</dt>
              <dd>
                {x.policyholderUserId
                  ? whoLabel(t, x.policyholderUserId, ov.persons)
                  : t('ins.f.holder.unknown')}
              </dd>
            </div>
            <div>
              <dt>{t('ins.col.line')}</dt>
              <dd>{x.formLine ?? '—'}</dd>
            </div>
            {(y?.bookingsCount ?? 0) > 0 && (
              <div>
                <dt>{t('ins.bookingsL')}</dt>
                <dd>{t('ins.bookings', { count: y?.bookingsCount ?? 0 })}</dd>
              </div>
            )}
            {x.contractStart && (
              <div>
                <dt>{t('ins.f.start')}</dt>
                <dd>{fmt.date(x.contractStart)}</dd>
              </div>
            )}
          </dl>
          {x.missing.length > 0 && (
            <span className={css.claim}>
              {x.missing.map((m) => (
                <Chip key={m} tone="warn">
                  {missing(t, m)}
                </Chip>
              ))}
            </span>
          )}
        </div>
      ),
    },
    {
      id: 'evidence',
      label: t('ins.col.evidence'),
      count: x.evidence.length,
      render: () => (
        <div className={css.pad}>
          <EvidenceChips t={t} evidence={x.evidence} year={year} detailed />
        </div>
      ),
    },
  ]
  const title = x.name === x.insurer ? x.name : `${x.name} · ${x.insurer}`
  return (
    <>
      <RecordDrawer<DrawerTab>
        {...common}
        title={title}
        amount={<Amount value={amt(x.deductibleEur)} size="xl" />}
        meta={
          <>
            <Chip>
              {x.insType === InsuranceType.UNKNOWN
                ? t('ins.typeUnknown')
                : typeLabel(cat, x.insType)}
            </Chip>
            <StatusChips t={t} x={x} />
          </>
        }
        byline={t(`ins.status.${nameOf(InsuranceStatusSchema, x.status) || 'detected'}` as never)}
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={
          <div className={css.foot}>
            {x.status === InsuranceStatus.DISMISSED ? (
              <Button isDisabled={busy} onPress={() => onStatus(x, InsuranceStatus.DETECTED)}>
                {t('ins.restore')}
              </Button>
            ) : (
              <Button
                isDisabled={busy}
                data-testid="tax-ins-dismiss"
                onPress={() => onStatus(x, InsuranceStatus.DISMISSED)}
              >
                {t('ins.dismiss')}
              </Button>
            )}
            <span className={css.grow} />
            {x.origin === InsuranceOrigin.MANUAL && x.isMine && (
              <Button
                variant="ghost"
                data-testid="tax-ins-delete"
                onPress={() =>
                  void confirm({
                    title: t('ins.confirmDelete', { name: x.name }),
                    tone: 'danger',
                    icon: <Icon name="trash" />,
                    onConfirm: async () => {
                      await remove.mutateAsync({ id: x.id })
                      onClose()
                    },
                  })
                }
              >
                {t('ins.delete')}
              </Button>
            )}
            <Button variant="pri" data-testid="tax-ins-edit" onPress={() => onEdit(x.id)}>
              {t('ins.edit')}
            </Button>
          </div>
        }
      />
      {dialog}
    </>
  )
}

const SPLITS = [
  { key: 'kfzHaftpflichtShare', label: 'ins.f.kfz', types: ['kfz'] },
  { key: 'rechtsschutzWorkShare', label: 'ins.f.rechtsschutz', types: ['rechtsschutz'] },
  { key: 'unfallWorkShare', label: 'ins.f.unfall', types: ['unfall'] },
  { key: 'pkvBasisShare', label: 'ins.f.pkv', types: ['kv_pkv_basis', 'pv_ppv'] },
] as const
type SplitKey = (typeof SPLITS)[number]['key']

const NO = '-'

interface InsValues {
  type: string
  name: string
  insurer: string
  holder: string
  start: string
  kfzHaftpflichtShare: string
  rechtsschutzWorkShare: string
  unfallWorkShare: string
  pkvBasisShare: string
  manual: string
  certified: string
  certifiedBasis: string
  certDoc: string
  status: string
  household: boolean
}

// A share typed in percent («60», «62,5») as the request's fraction; what cannot be read goes
// as typed for the rule to name.
function share(text: string): string | undefined {
  const v = decimalOf(text)
  if (v === undefined) return undefined
  const n = Number(v)
  if (!Number.isFinite(n)) return v
  return (Math.min(100, Math.max(0, n)) / 100).toFixed(4)
}

const pct = (v: string | undefined, locale: string) =>
  v === undefined ? '' : editText(String(Math.round(Number(v) * 10000) / 100), locale)

// A new policy or a policy's changes: type, name, Versicherungsnehmer, contract start, the splits
// the type needs, the year's amount by hand or from the Beitragsbescheinigung with its document,
// the status and «в общую декларацию» (owner). A change sends the policy's fields, then the
// year's amounts when they changed.
function InsuranceForm({
  t,
  ov,
  ins,
  open,
  onClose,
}: {
  t: T
  ov: TaxOverview
  ins: Insurance | undefined
  open: boolean
  onClose: () => void
}) {
  const cat = useCatalogue()
  const { locale } = useLocale()
  const create = useTaxMutation(InsuranceService.method.createTaxInsurance)
  const update = useTaxMutation(InsuranceService.method.updateTaxInsurance)
  const setYear = useTaxMutation(InsuranceService.method.setTaxInsuranceYear)
  const year = ov.year?.year ?? 0
  const me = ov.persons.find((x) => x.isMe)?.userId ?? ''
  const docs = (ins?.evidence ?? []).filter((e) => e.subjectKind === 'document' && !e.hidden)
  const splitsOf = (v: InsValues) => {
    const out: Partial<Record<SplitKey, string>> = {}
    for (const s of SPLITS) {
      if (!(s.types as readonly string[]).includes(v.type)) continue
      const n = share(v[s.key])
      const cur = ins?.splits?.[s.key]
      if (n !== undefined && (cur === undefined || Number(cur).toFixed(4) !== n)) out[s.key] = n
    }
    return out
  }
  const yearOf = (v: InsValues): MessageInitShape<typeof SetTaxInsuranceYearRequestSchema> => ({
    id: ins?.id ?? '',
    year,
    ...(optionalAmount(v.manual) ? { manualEur: optionalAmount(v.manual) } : {}),
    ...(optionalAmount(v.certified) ? { certifiedEur: optionalAmount(v.certified) } : {}),
    ...(optionalAmount(v.certifiedBasis)
      ? { certifiedBasisEur: optionalAmount(v.certifiedBasis) }
      : {}),
    ...(v.certDoc !== NO ? { certifiedDocumentId: v.certDoc } : {}),
  })
  const yearChanged = (v: InsValues) => {
    const y = ins?.year
    const same = (a: string | undefined, m: string) =>
      (a && Number(a) !== 0 ? Number(a) : undefined) ===
      (optionalAmount(m) ? Number(optionalAmount(m)) : undefined)
    return (
      !same(y?.manualEur ? amt(y.manualEur) : undefined, v.manual) ||
      !same(y?.certifiedEur ? amt(y.certifiedEur) : undefined, v.certified) ||
      !same(y?.certifiedBasisEur ? amt(y.certifiedBasisEur) : undefined, v.certifiedBasis) ||
      (y?.certifiedDocumentId ?? NO) !== v.certDoc
    )
  }
  const f = useObligationForm({
    open,
    deps: [ins?.id],
    initial: (): InsValues => ({
      type: ins ? typeName(ins.insType) : 'haftpflicht',
      name: ins?.name ?? '',
      insurer: ins?.insurer ?? '',
      // A new policy is the creator's; an existing one without a holder stays without until
      // someone picks one (R038 asks), so a save of another field never attributes it silently.
      holder: ins ? (ins.policyholderUserId ?? NO) : me || NO,
      start: ins?.contractStart ?? '',
      kfzHaftpflichtShare: pct(ins?.splits?.kfzHaftpflichtShare, locale),
      rechtsschutzWorkShare: pct(ins?.splits?.rechtsschutzWorkShare, locale),
      unfallWorkShare: pct(ins?.splits?.unfallWorkShare, locale),
      pkvBasisShare: pct(ins?.splits?.pkvBasisShare, locale),
      manual: ins?.year?.manualEur ? editText(amt(ins.year.manualEur), locale, true) : '',
      certified: ins?.year?.certifiedEur ? editText(amt(ins.year.certifiedEur), locale, true) : '',
      certifiedBasis: ins?.year?.certifiedBasisEur
        ? editText(amt(ins.year.certifiedBasisEur), locale, true)
        : '',
      certDoc: ins?.year?.certifiedDocumentId ?? NO,
      status: ins ? nameOf(InsuranceStatusSchema, ins.status) || 'detected' : 'confirmed',
      household:
        (ins?.visibility ?? InsuranceVisibility.HOUSEHOLD) === InsuranceVisibility.HOUSEHOLD,
    }),
    schema: ins ? UpdateTaxInsuranceRequestSchema : CreateTaxInsuranceRequestSchema,
    toRequest: (
      v: InsValues,
    ):
      | MessageInitShape<typeof UpdateTaxInsuranceRequestSchema>
      | MessageInitShape<typeof CreateTaxInsuranceRequestSchema> => {
      const sp = splitsOf(v)
      const splits = Object.keys(sp).length > 0 ? { splits: sp } : {}
      if (!ins) {
        const manual = optionalAmount(v.manual)
        return {
          name: v.name.trim(),
          insurer: v.insurer.trim(),
          insType: typeOf(v.type),
          year,
          ...(v.holder !== NO ? { policyholderUserId: v.holder } : {}),
          ...(v.start ? { contractStart: v.start } : {}),
          ...splits,
          ...(manual ? { manualEur: manual } : {}),
          visibility: v.household
            ? CreateTaxInsuranceRequestVisibility.HOUSEHOLD
            : CreateTaxInsuranceRequestVisibility.PRIVATE,
        }
      }
      const status = InsuranceStatus[v.status.toUpperCase() as keyof typeof InsuranceStatus]
      return {
        id: ins.id,
        year,
        ...(v.name.trim() !== ins.name ? { name: v.name.trim() } : {}),
        ...(v.insurer.trim() !== ins.insurer ? { insurer: v.insurer.trim() } : {}),
        ...(typeOf(v.type) !== ins.insType ? { insType: typeOf(v.type) } : {}),
        ...(v.holder !== NO && v.holder !== ins.policyholderUserId
          ? { policyholderUserId: v.holder }
          : {}),
        ...(v.start && v.start !== ins.contractStart ? { contractStart: v.start } : {}),
        ...splits,
        ...(status !== ins.status ? { status } : {}),
        ...(ins.isMine && v.household !== (ins.visibility === InsuranceVisibility.HOUSEHOLD)
          ? {
              visibility: v.household
                ? UpdateTaxInsuranceRequestVisibility.HOUSEHOLD
                : UpdateTaxInsuranceRequestVisibility.PRIVATE,
            }
          : {}),
      }
    },
    send: async (req) => {
      const v = f.form.getValues()
      if (!ins) {
        await create.mutateAsync(req as MessageInitShape<typeof CreateTaxInsuranceRequestSchema>)
        return
      }
      const patch = req as MessageInitShape<typeof UpdateTaxInsuranceRequestSchema>
      if (Object.keys(patch).length > 2) await update.mutateAsync(patch)
      if (yearChanged(v)) await setYear.mutateAsync(yearOf(v))
    },
    onDone: onClose,
    // The server needs a name and an insurer (CreateInsurance) and takes a share from 0 to 1.
    check: (v) => {
      const out: Record<string, string | undefined> = {
        name: v.name.trim() ? undefined : t('form.required'),
        insurer: v.insurer.trim() ? undefined : t('form.required'),
      }
      for (const sp of SPLITS) {
        if ((sp.types as readonly string[]).includes(v.type))
          out[sp.key] = shareProblem(v[sp.key], t('form.shareRange'))
      }
      return out
    },
    errors: messages,
  })
  const { control, watch } = f.form
  const type = watch('type')
  const shown = SPLITS.filter((s) => (s.types as readonly string[]).includes(type))
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('ins.kind')}
      icon="shield"
      title={
        ins
          ? ins.name === ins.insurer
            ? ins.name
            : `${ins.name} · ${ins.insurer}`
          : t('ins.drawer.new')
      }
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('ins.save')}
      error={f.error}
      testId="tax-ins-form"
    >
      <SelectCtl
        control={control}
        name="type"
        label={t('ins.f.type')}
        errors={f.errors}
        options={typeOptions(t, cat, ins?.candidates ?? [])}
      />
      <TextCtl
        control={control}
        name="name"
        label={t('ins.f.name')}
        errors={f.errors}
        maxLength={120}
      />
      <TextCtl
        control={control}
        name="insurer"
        label={t('ins.f.insurer')}
        errors={f.errors}
        maxLength={120}
      />
      {ov.persons.length > 0 && (
        <SelectCtl
          control={control}
          name="holder"
          label={t('ins.f.holder')}
          errors={f.errors}
          options={[
            ...(watch('holder') === NO ? [{ id: NO, label: t('ins.f.holder.unknown') }] : []),
            ...ov.persons.map((x) => ({
              id: x.userId,
              label: x.displayName || (x.isMe ? t('persons.me') : t('who.spouse')),
            })),
          ]}
        />
      )}
      <DateCtl control={control} name="start" label={t('ins.f.start')} errors={f.errors} optional />
      {shown.map((s) => (
        <TextCtl
          key={s.key}
          control={control}
          name={s.key}
          label={t(s.label)}
          errors={f.errors}
          inputMode="decimal"
          optional
        />
      ))}
      <MoneyCtl
        control={control}
        name="manual"
        label={t('ins.f.manual', { year })}
        errors={f.errors}
        optional
      />
      {ins && (
        <>
          <MoneyCtl
            control={control}
            name="certified"
            label={t('ins.f.certified', { year })}
            errors={f.errors}
            optional
          />
          {(type === 'kv_pkv_basis' || type === 'pv_ppv') && (
            <MoneyCtl
              control={control}
              name="certifiedBasis"
              label={t('ins.f.certifiedBasis')}
              errors={f.errors}
              optional
            />
          )}
          {docs.length > 0 && (
            <SelectCtl
              control={control}
              name="certDoc"
              label={t('ins.f.certDoc')}
              errors={f.errors}
              options={[
                { id: NO, label: t('ins.f.noDoc') },
                ...docs.map((d) => ({
                  id: d.subjectId ?? NO,
                  label: d.title ?? d.subjectId ?? '',
                })),
              ]}
            />
          )}
          <p className={css.muted}>{t('ins.f.amountsNote')}</p>
          <SelectCtl
            control={control}
            name="status"
            label={t('ins.f.status')}
            errors={f.errors}
            options={(['detected', 'confirmed', 'dismissed', 'ended'] as const).map((s) => ({
              id: s,
              label: t(`ins.status.${s}`),
            }))}
          />
        </>
      )}
      {(!ins || ins.isMine) && (
        <CheckCtl control={control} name="household" label={t('ins.f.household')} />
      )}
    </FormDrawer>
  )
}
