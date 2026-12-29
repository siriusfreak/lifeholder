import type { MessageInitShape } from '@bufbuild/protobuf'
import { useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import {
  CheckCtl,
  SelectCtl,
  TextCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import type { TaxOverview } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { ItemStatus as TaxItemStatus, TaxService } from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import {
  type CareEntry,
  CreateTaxCareRequestSchema,
  ItemStatus,
  LineDecision,
  type MedicalOverview,
  MedicalService,
  type PurchaseLine,
} from '../../gen/lifeholder/taxextras/v1/taxextras_pb.ts'
import {
  LineDecision as PurchaseDecision,
  PurchaseService,
} from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import css from './expenses.module.css'
import {
  intOf,
  MutationError,
  PrivateNote,
  SectionHead,
  ThresholdBar,
  useTaxMutation,
} from './expenses.tsx'
import { messages } from './i18n.ts'
import { EvidenceChip, EvidenceChips } from './parts.tsx'
import { amt, num } from './rpc.ts'
import type { T } from './shared.tsx'

// The line open in the drawer (?open=tax_purchase_line:<id>) and the care form (?care=1).
const schema = {
  open: param.open(),
  care: param.flag(),
}

const STATUS_TONE: Record<string, ChipTone> = {
  confirmed: 'ok',
  rejected: 'neutral',
  suggested: 'agent',
  none: 'neutral',
}

function lineStatus(l: PurchaseLine): 'confirmed' | 'rejected' | 'suggested' | 'none' {
  if (l.decision === LineDecision.REJECTED) return 'rejected'
  return statusName(l.itemStatus)
}

function statusName(s: ItemStatus | undefined): 'confirmed' | 'rejected' | 'suggested' | 'none' {
  return s === ItemStatus.CONFIRMED
    ? 'confirmed'
    : s === ItemStatus.REJECTED
      ? 'rejected'
      : s === ItemStatus.SUGGESTED
        ? 'suggested'
        : 'none'
}

// «Налоги → Расходы → Медицина» (§9.36): the caller's own Krankheitskosten against the stepwise
// zumutbare Belastung, the bills as a list with the decision in the row, the insurer
// reimbursements, the total per person the owner moves into the joint return, the
// Pflege-Pauschbetrag entries (a new one in a form drawer) and the Krankenkasse bonus. Everything
// is private to the viewer; the spouse only ever sees a total that was moved.
export default function MedicalSection({ t, ov }: { t: T; ov: TaxOverview }) {
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const year = ov.year?.year ?? 0
  const q = useQuery(MedicalService.method.getTaxMedical, { year })
  const decide = useTaxMutation(PurchaseService.method.updateTaxPurchaseLine)
  const share = useTaxMutation(MedicalService.method.shareTaxMedical)
  const item = useTaxMutation(TaxService.method.updateTaxItem)
  const m = q.data?.overview
  const lines = m?.lines ?? []
  const openId = p.open?.kind === 'tax_purchase_line' ? p.open.id : null
  const onDecide = (id: string, accept: boolean) =>
    decide.mutate({ id, decision: accept ? PurchaseDecision.ACCEPTED : PurchaseDecision.REJECTED })
  return (
    <section className={css.section} data-testid="tax-medical" aria-label={t('med.section')}>
      <SectionHead
        title={t('med.title', { year })}
        lead={t('med.lines.intro')}
        actions={
          <Button data-testid="tax-med-care-open" onPress={() => set({ care: true })}>
            <Icon name="plus" size={16} />
            {t('med.care.new')}
          </Button>
        }
      />
      <PrivateNote testId="tax-med-private">{t('med.private')}</PrivateNote>
      <MutationError
        errors={[decide.error, share.error, item.error]}
        text={(reason) => t('med.failed', { reason })}
        testId="tax-med-error"
      />
      {q.isPending ? (
        <Skeleton rows={6} label={t('load.loading')} />
      ) : q.isError || !m ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="tax-med-tracker"
          kpis={
            <KpiStrip
              label={t('med.section')}
              items={[
                { id: 'costs', label: t('med.kpi.costs'), value: <Amount value={amt(m.costs)} /> },
                {
                  id: 'threshold',
                  label: t('med.kpi.threshold'),
                  value: <Amount value={amt(m.zumutbar)} />,
                },
                {
                  id: 'deductible',
                  label: t('med.kpi.deductible'),
                  value: <Amount value={amt(m.deductible)} />,
                  ...(num(m.deductible) > 0 ? { tone: 'positive' as const } : {}),
                },
                {
                  id: 'pending',
                  label: t('med.kpi.pending'),
                  value: <Amount value={amt(m.pending)} />,
                  ...(num(m.pending) > 0 ? { tone: 'warn' as const } : {}),
                },
              ]}
            />
          }
          actions={<ThresholdCard t={t} m={m} />}
          list={
            <RecordList<PurchaseLine>
              label={t('med.lines.title')}
              testId="tax-med-lines"
              rowTestId="tax-med-line"
              rows={lines}
              rowKey={(l) => l.id}
              rowName={(l) => l.merchant}
              titleLabel={t('med.col.bill')}
              title={(l) => l.merchant}
              sub={(l) =>
                l.description && l.description !== l.merchant ? l.description : l.paidOn
              }
              lead={() => <Icon name="heart" size={16} />}
              columns={[
                {
                  id: 'date',
                  label: t('med.col.date'),
                  width: 'sm',
                  priority: 'low',
                  render: (l) => <DateText d={l.paidOn} />,
                },
                {
                  id: 'status',
                  label: t('med.col.status'),
                  width: 'md',
                  render: (l) => (
                    <Chip tone={STATUS_TONE[lineStatus(l)] ?? 'neutral'}>
                      {t(`med.status.${lineStatus(l)}`)}
                    </Chip>
                  ),
                },
                {
                  id: 'amount',
                  label: t('med.col.amount'),
                  width: 'sm',
                  align: 'end',
                  render: (l) => (l.amountEur ? <Amount value={amt(l.amountEur)} /> : '—'),
                },
              ]}
              openId={openId}
              onOpen={(id) => set({ open: { kind: 'tax_purchase_line', id } })}
              decisions={(l) =>
                l.isMine && l.decision === LineDecision.PENDING
                  ? [
                      {
                        label: t('med.accept'),
                        primary: true,
                        isDisabled: decide.isPending,
                        testId: 'tax-med-accept',
                        onPress: () => onDecide(l.id, true),
                      },
                      {
                        label: t('med.reject'),
                        isDisabled: decide.isPending,
                        testId: 'tax-med-reject',
                        onPress: () => onDecide(l.id, false),
                      },
                    ]
                  : undefined
              }
              tone={(l) =>
                l.decision === LineDecision.PENDING
                  ? 'agent'
                  : l.decision === LineDecision.REJECTED
                    ? 'dim'
                    : undefined
              }
              density={{ value: density, onChange: setDensity }}
              {...(lines.length === 0
                ? {
                    status: (
                      <p className={css.empty} data-testid="tax-med-lines-empty">
                        {t('med.lines.empty')}
                      </p>
                    ),
                  }
                : {})}
            />
          }
          aside={
            <>
              {ov.persons.length > 1 && (
                <Persons
                  t={t}
                  m={m}
                  busy={share.isPending}
                  onShare={(person, on) => share.mutate({ year, personUserId: person, share: on })}
                />
              )}
              <Refunds
                t={t}
                m={m}
                year={year}
                busy={item.isPending}
                onItem={(id, accept) =>
                  item.mutate({
                    id,
                    status: accept ? TaxItemStatus.CONFIRMED : TaxItemStatus.REJECTED,
                  })
                }
              />
              <Care t={t} m={m} year={year} onAdd={() => set({ care: true })} />
              {m.bonus.length > 0 && <Bonus t={t} m={m} />}
            </>
          }
        />
      )}
      {openId && m && (
        <LineDrawer
          t={t}
          m={m}
          year={year}
          id={openId}
          busy={decide.isPending}
          onOpen={(id) => set({ open: { kind: 'tax_purchase_line', id } })}
          onDecide={onDecide}
          onClose={() => set({ open: null })}
        />
      )}
      <CareForm t={t} year={year} open={p.care} onClose={() => set({ care: false })} />
    </section>
  )
}

function DateText({ d }: { d: string }) {
  const { fmt } = useLocale()
  return <span className={css.muted}>{fmt.date(d)}</span>
}

function ThresholdCard({ t, m }: { t: T; m: MedicalOverview }) {
  const { fmt } = useLocale()
  const above = num(m.deductible) > 0
  const rates = m.rates.map((r) => String(Math.round(Number(r) * 100))).join('/')
  return (
    <section
      className={css.card}
      data-testid="tax-med-threshold"
      data-state={above ? 'above' : 'below'}
      aria-labelledby="tax-med-title"
    >
      <div className={css.cardHead}>
        <h3 id="tax-med-title" className={css.cardTitle}>
          {t('med.thresholdTitle')}
        </h3>
      </div>
      <p className={css.text} data-testid="tax-med-verdict">
        {above
          ? t('med.above', {
              amount: fmt.money(amt(m.deductible)),
              saving: fmt.money(amt(m.saving)),
            })
          : t('med.gap', { amount: fmt.money(amt(m.gap)) })}
      </p>
      <ThresholdBar
        fill={num(m.costs)}
        ghost={num(m.pending)}
        marker={num(m.zumutbar)}
        label={t('med.thresholdTitle')}
      />
      <p className={css.muted}>
        {t('med.costs', { amount: fmt.money(amt(m.costs)) })}
        {num(m.pending) > 0 && ` · ${t('med.pending', { amount: fmt.money(amt(m.pending)) })}`}
        {` · ${t('med.threshold', { amount: fmt.money(amt(m.zumutbar)) })}`}
        {num(m.pflege) > 0 && ` · ${t('med.pflege', { amount: fmt.money(amt(m.pflege)) })}`}
      </p>
      <p className={css.muted}>
        {t('med.rates', {
          rates,
          gde: fmt.money(amt(m.gde)),
          assessment: m.joint ? t('med.assess.joint') : t('med.assess.separate'),
        })}
      </p>
    </section>
  )
}

function Persons({
  t,
  m,
  busy,
  onShare,
}: {
  t: T
  m: MedicalOverview
  busy: boolean
  onShare: (person: string, on: boolean) => void
}) {
  const { fmt } = useLocale()
  return (
    <section className={css.card} aria-labelledby="tax-med-persons">
      <div className={css.cardHead}>
        <h3 id="tax-med-persons" className={css.cardTitle}>
          {t('med.persons.title')}
        </h3>
      </div>
      <p className={css.muted}>{t('med.persons.intro')}</p>
      <ul className={css.list} data-testid="tax-med-persons">
        {m.persons.map((x) => (
          <li key={x.userId} className={css.item}>
            <span className={css.itemMain}>
              <p className={css.itemTitle}>
                {t('med.person.private', { name: x.name, amount: fmt.money(amt(x.private)) })}
              </p>
              {x.shared ? (
                <Chip tone={x.stale ? 'warn' : 'ok'}>
                  {t('med.person.shared', { amount: fmt.money(x.shared) })}
                  {x.stale && ` · ${t('med.person.stale')}`}
                </Chip>
              ) : (
                <Chip>{t('med.person.notShared')}</Chip>
              )}
            </span>
            <span className={css.itemActions}>
              {num(x.private) > 0 && (!x.shared || x.stale) && (
                <Button
                  size="sm"
                  variant="pri"
                  isDisabled={busy}
                  data-testid={`tax-med-share-${x.userId}`}
                  onPress={() => onShare(x.userId, true)}
                >
                  {x.shared ? t('med.update') : t('med.share')}
                </Button>
              )}
              {x.shared && (
                <Button size="sm" isDisabled={busy} onPress={() => onShare(x.userId, false)}>
                  {t('med.unshare')}
                </Button>
              )}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

function Refunds({
  t,
  m,
  year,
  busy,
  onItem,
}: {
  t: T
  m: MedicalOverview
  year: number
  busy: boolean
  onItem: (id: string, accept: boolean) => void
}) {
  return (
    <section className={css.card} aria-labelledby="tax-med-refunds">
      <div className={css.cardHead}>
        <h3 id="tax-med-refunds" className={css.cardTitle}>
          {t('med.refunds.title')}
        </h3>
      </div>
      <p className={css.muted}>{t('med.refunds.intro')}</p>
      {m.refunds.length === 0 ? (
        <p className={css.muted}>{t('med.refunds.empty')}</p>
      ) : (
        <ul className={css.list} data-testid="tax-med-refunds">
          {m.refunds.map((r) => (
            <li key={r.transactionId} className={css.item}>
              <span className={css.itemMain}>
                <p className={css.itemTitle}>{r.payer}</p>
                <p className={css.itemSub}>
                  <DateText d={r.date} />
                </p>
                <span className={css.claim}>
                  {r.evidence.map((e) => (
                    <EvidenceChip
                      key={`${e.subjectKind}:${e.subjectId ?? ''}`}
                      t={t}
                      e={e}
                      year={year}
                    />
                  ))}
                  <Chip tone={STATUS_TONE[statusName(r.itemStatus)] ?? 'neutral'}>
                    {t(`med.status.${statusName(r.itemStatus)}`)}
                  </Chip>
                </span>
              </span>
              <span className={css.itemAmt}>
                <Amount value={amt(r.amount)} />
              </span>
              {r.itemId && r.itemStatus === ItemStatus.SUGGESTED && (
                <span className={css.itemActions}>
                  <Button size="sm" isDisabled={busy} onPress={() => onItem(r.itemId ?? '', true)}>
                    {t('med.refund.confirm')}
                  </Button>
                  <Button size="sm" isDisabled={busy} onPress={() => onItem(r.itemId ?? '', false)}>
                    {t('med.refund.reject')}
                  </Button>
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function Care({
  t,
  m,
  year,
  onAdd,
}: {
  t: T
  m: MedicalOverview
  year: number
  onAdd: () => void
}) {
  const { fmt } = useLocale()
  const { confirm, dialog } = useConfirm()
  const update = useTaxMutation(MedicalService.method.updateTaxCare)
  const remove = useTaxMutation(MedicalService.method.deleteTaxCare)
  const toggle = (e: CareEntry) =>
    update.mutate({
      id: e.id,
      caredName: e.caredName,
      pflegegrad: e.pflegegrad,
      helpless: e.helpless,
      carers: e.carers,
      atHome: true,
      unpaid: true,
      ...(e.documentId ? { documentId: e.documentId } : {}),
      shared: !e.shared,
    })
  return (
    <section className={css.card} aria-labelledby="tax-med-care" data-testid="tax-med-care">
      <div className={css.cardHead}>
        <h3 id="tax-med-care" className={css.cardTitle}>
          {t('med.care.title')}
        </h3>
        <Button size="sm" data-testid="tax-med-care-new" onPress={onAdd}>
          <Icon name="plus" size={14} />
          {t('med.care.new')}
        </Button>
      </div>
      <p className={css.muted}>{t('med.care.intro')}</p>
      <MutationError
        errors={[update.error, remove.error]}
        text={(reason) => t('med.failed', { reason })}
      />
      {m.careDocuments.length > 0 && (
        <p className={css.muted} data-testid="tax-med-care-docs">
          {t('med.care.docs')}{' '}
          <span className={css.claim}>
            {m.careDocuments.map((e) => (
              <EvidenceChip key={e.subjectId ?? e.title ?? ''} t={t} e={e} year={year} />
            ))}
          </span>
        </p>
      )}
      {m.care.length === 0 ? (
        <p className={css.muted}>{t('med.care.empty')}</p>
      ) : (
        <ul className={css.list}>
          {m.care.map((e) => (
            <li key={e.id} className={css.item} data-testid="tax-med-care-entry">
              <span className={css.itemMain}>
                <p className={css.itemTitle}>
                  {t('med.care.entry', {
                    name: e.caredName,
                    pg: e.helpless ? 'H' : e.pflegegrad,
                    amount: fmt.money(amt(e.amount)),
                  })}
                </p>
                <Chip tone={e.shared ? 'ok' : 'private'}>
                  {e.shared ? t('med.care.sharedChip') : t('med.care.privateChip')}
                </Chip>
              </span>
              <span className={css.itemActions}>
                <Button size="sm" isDisabled={update.isPending} onPress={() => toggle(e)}>
                  {e.shared ? t('med.unshare') : t('med.share')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={remove.isPending}
                  onPress={() =>
                    void confirm({
                      title: t('med.care.confirmDelete', { name: e.caredName }),
                      tone: 'danger',
                      icon: <Icon name="trash" />,
                      onConfirm: () => remove.mutateAsync({ id: e.id }),
                    })
                  }
                >
                  {t('med.care.delete')}
                </Button>
              </span>
            </li>
          ))}
        </ul>
      )}
      {dialog}
    </section>
  )
}

function Bonus({ t, m }: { t: T; m: MedicalOverview }) {
  const { fmt } = useLocale()
  return (
    <section className={css.card} aria-labelledby="tax-med-bonus" data-testid="tax-med-bonus">
      <div className={css.cardHead}>
        <h3 id="tax-med-bonus" className={css.cardTitle}>
          {t('med.bonus.title')}
        </h3>
      </div>
      <p className={css.muted}>{t('med.bonus.intro', { free: fmt.money('150') })}</p>
      <ul className={css.list}>
        {m.bonus.map((b) => (
          <li key={`${b.programmeYear}:${b.paidOn}:${amt(b.amount)}`} className={css.item}>
            {t('med.bonus.row', {
              year: b.programmeYear,
              amount: fmt.money(amt(b.amount)),
              date: fmt.date(b.paidOn),
            })}
          </li>
        ))}
      </ul>
    </section>
  )
}

function LineDrawer({
  t,
  m,
  year,
  id,
  busy,
  onOpen,
  onDecide,
  onClose,
}: {
  t: T
  m: MedicalOverview
  year: number
  id: string
  busy: boolean
  onOpen: (id: string) => void
  onDecide: (id: string, accept: boolean) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const ids = m.lines.map((l) => l.id)
  const at = ids.indexOf(id)
  const l = m.lines[at]
  const common = {
    open: true,
    onClose,
    kind: t('med.lineKind'),
    icon: 'heart' as const,
    testId: 'tax-med-drawer',
    closeTestId: 'tax-med-drawer-close',
    nav: {
      onPrev: at > 0 ? () => onOpen(ids[at - 1] ?? '') : undefined,
      onNext: at >= 0 && at < ids.length - 1 ? () => onOpen(ids[at + 1] ?? '') : undefined,
      ...(at >= 0 ? { index: at, total: ids.length } : {}),
    },
  }
  if (!l) return <RecordDrawer {...common} status={<p className={css.empty}>{t('med.gone')}</p>} />
  return (
    <RecordDrawer
      {...common}
      title={l.merchant}
      amount={<Amount value={amt(l.amountEur)} size="xl" />}
      meta={
        <>
          <Chip tone={STATUS_TONE[lineStatus(l)] ?? 'neutral'}>
            {t(`med.status.${lineStatus(l)}`)}
          </Chip>
          <Chip tone="private">{t('med.onlyYou')}</Chip>
        </>
      }
      byline={fmt.date(l.paidOn)}
      tabs={[
        {
          id: 'details',
          label: t('med.tab.details'),
          render: () => (
            <div className={css.pad}>
              {l.description && <p className={css.text}>{l.description}</p>}
              <EvidenceChips t={t} evidence={l.evidence} year={year} detailed />
            </div>
          ),
        },
      ]}
      tab="details"
      {...(l.isMine && l.decision === LineDecision.PENDING
        ? {
            footer: (
              <div className={css.foot}>
                <Button variant="pri" isDisabled={busy} onPress={() => onDecide(l.id, true)}>
                  {t('med.accept')}
                </Button>
                <Button isDisabled={busy} onPress={() => onDecide(l.id, false)}>
                  {t('med.reject')}
                </Button>
              </div>
            ),
          }
        : {})}
    />
  )
}

interface CareValues {
  caredName: string
  pflegegrad: string
  carers: string
  helpless: boolean
  atHome: boolean
  unpaid: boolean
  shared: boolean
}

// A Pflege-Pauschbetrag entry: who is cared for, the Pflegegrad, the carers, and both
// confirmations (at home, unpaid) the Pauschbetrag needs.
function CareForm({
  t,
  year,
  open,
  onClose,
}: {
  t: T
  year: number
  open: boolean
  onClose: () => void
}) {
  const create = useTaxMutation(MedicalService.method.createTaxCare)
  const [missing, setMissing] = useState(false)
  const f = useObligationForm({
    open,
    initial: (): CareValues => ({
      caredName: '',
      pflegegrad: '2',
      carers: '1',
      helpless: false,
      atHome: false,
      unpaid: false,
      shared: false,
    }),
    schema: CreateTaxCareRequestSchema,
    toRequest: (v: CareValues): MessageInitShape<typeof CreateTaxCareRequestSchema> => {
      const carers = intOf(v.carers)
      return {
        year,
        caredName: v.caredName.trim(),
        pflegegrad: Number(v.pflegegrad),
        helpless: v.helpless,
        carers: Number.isNaN(carers) ? 0 : carers,
        atHome: v.atHome,
        unpaid: v.unpaid,
        shared: v.shared,
      }
    },
    send: async (req) => {
      // The Pauschbetrag needs both confirmations; the request's rules do not say so.
      if (!req.atHome || !req.unpaid || !req.caredName) {
        setMissing(true)
        throw new Error('confirm')
      }
      setMissing(false)
      await create.mutateAsync(req)
    },
    onDone: onClose,
    errors: messages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('med.care.title')}
      icon="heart"
      title={t('med.care.new')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('med.care.add')}
      error={missing ? t('med.care.needBoth') : f.error}
      testId="tax-med-care-form"
    >
      <TextCtl
        control={control}
        name="caredName"
        label={t('med.care.name')}
        errors={f.errors}
        maxLength={120}
        testId="tax-med-care-name"
      />
      <SelectCtl
        control={control}
        name="pflegegrad"
        label={t('med.care.pg')}
        errors={f.errors}
        options={['1', '2', '3', '4', '5'].map((g) => ({ id: g, label: g }))}
      />
      <TextCtl
        control={control}
        name="carers"
        label={t('med.care.carers')}
        errors={f.errors}
        inputMode="numeric"
      />
      <CheckCtl control={control} name="helpless" label={t('med.care.helpless')} />
      <CheckCtl control={control} name="atHome" label={t('med.care.atHome')} />
      <CheckCtl control={control} name="unpaid" label={t('med.care.unpaid')} />
      <CheckCtl control={control} name="shared" label={t('med.care.shared')} />
    </FormDrawer>
  )
}
