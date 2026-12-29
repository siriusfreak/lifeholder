import { useQuery } from '@connectrpc/connect-query'
import { type ReactNode, useMemo, useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Donation,
  DonationReasonSchema,
  DonationStatus,
  PaymentChannelSchema,
  UpdateTaxUnterhaltRecipientRequestStatus as RecipientStatus,
  type UnterhaltGroup,
  type UnterhaltOverview,
  UnterhaltPaymentSource,
  type UnterhaltRecipient,
  UnterhaltRecipientMatch,
  UnterhaltRecipientState,
  UnterhaltRecipientStatus,
  UnterhaltService,
  UpdateTaxDonationRequestStatus,
} from '../../gen/lifeholder/taxunterhalt/v1/taxunterhalt_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { type RecordGroup, RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { Checkbox, Switch } from '../../ui/kit/Toggle.tsx'
import css from './expenses.module.css'
import { Calc, MutationError, PrivateNote, SectionHead, useTaxMutation } from './expenses.tsx'
import { amt, nameOf, num } from './rpc.ts'
import { plural } from './shared.tsx'
import {
  CHANNEL,
  CHANNELS,
  type Channel,
  NewRecipientForm,
  PaymentForm,
  RecipientForm,
  SettingsForm,
  type UT,
} from './unterhaltForms.tsx'
import { unterhaltMessages } from './unterhaltI18n.ts'

// The person open in the drawer (?open=tax_unterhalt_recipient:<id>), the forms (?add=1 a person,
// ?edit=<id> a person's data, ?pay=<id> a payment, ?net=1 the net income) and the dismissed ones
// (?dismissed=1).
const schema = {
  open: param.open(),
  add: param.flag(),
  edit: param.string({ max: 64 }),
  pay: param.string({ max: 64 }),
  net: param.flag(),
  dismissed: param.flag(),
}

const STATE_TONE: Record<number, ChipTone> = {
  [UnterhaltRecipientState.ELIGIBLE]: 'ok',
  [UnterhaltRecipientState.PENDING]: 'warn',
  [UnterhaltRecipientState.BLOCKED]: 'neutral',
}

function where(r: UnterhaltRecipient): string {
  if (r.ibanCountry) return `IBAN ${r.ibanCountry}…${r.ibanTail ?? ''}`
  if (r.service) return r.service === 'wise' ? 'Wise' : r.service.replace('_', ' ')
  return ''
}

function stateLine(t: UT, r: UnterhaltRecipient): string {
  const reason = r.reason ? ` (${t(`reason.${r.reason}` as never)})` : ''
  switch (r.state) {
    case UnterhaltRecipientState.ELIGIBLE:
      return t('state.eligible', { month: r.fromMonth, months: r.months })
    case UnterhaltRecipientState.PENDING:
      return t('state.pending') + reason
    case UnterhaltRecipientState.BLOCKED:
      return t('state.blocked') + reason
  }
  return t('state.none')
}

// «Налоги → Расходы → Unterhalt» (§33a and donations): the caller's own, strictly private register —
// the transfers found on their accounts as candidates, the people they support with the
// calculation per household, the payments and the checklist in a drawer per person, and the
// donations found on their statements.
export default function UnterhaltSection({ year }: { year: number }) {
  const t = useT(unterhaltMessages)
  const { locale, fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const q = useQuery(UnterhaltService.method.getTaxUnterhalt, { year })
  const refresh = useTaxMutation(UnterhaltService.method.refreshTaxUnterhalt)
  const update = useTaxMutation(UnterhaltService.method.updateTaxUnterhaltRecipient)
  const ov = q.data?.overview
  const busy = refresh.isPending || update.isPending
  const recipients = ov?.recipients ?? []
  const byStatus = (s: UnterhaltRecipientStatus) => recipients.filter((r) => r.status === s)
  const candidates = byStatus(UnterhaltRecipientStatus.CANDIDATE)
  const confirmed = byStatus(UnterhaltRecipientStatus.CONFIRMED)
  const dismissed = byStatus(UnterhaltRecipientStatus.DISMISSED)
  const groupOf = useMemo(() => {
    const m = new Map<string, UnterhaltGroup>()
    for (const g of ov?.groups ?? []) for (const id of g.recipientIds) m.set(id, g)
    return m
  }, [ov])
  const groups: RecordGroup<UnterhaltRecipient>[] = [
    { id: 'candidates', label: t('cand.title'), meta: String(candidates.length), rows: candidates },
    {
      id: 'confirmed',
      label: t('rcpt.title'),
      meta: <Amount value={amt(ov?.total)} tone="muted" />,
      rows: confirmed,
    },
    ...(p.dismissed ? [{ id: 'dismissed', label: t('rcpt.dismissedGroup'), rows: dismissed }] : []),
  ].filter((g) => g.rows.length > 0)
  const rows = groups.flatMap((g) => g.rows)
  const openId = p.open?.kind === 'tax_unterhalt_recipient' ? p.open.id : null
  const editing = p.edit ? recipients.find((r) => r.id === p.edit) : undefined
  const paying = p.pay ? recipients.find((r) => r.id === p.pay) : undefined
  const status = (id: string, s: RecipientStatus) => update.mutate({ year, id, status: s })

  return (
    <section className={css.section} data-testid="tax-unterhalt" aria-label={t('section')}>
      <SectionHead
        title={t('section')}
        lead={t('intro')}
        actions={
          <>
            <Button
              isDisabled={busy}
              data-testid="unterhalt-refresh"
              onPress={() => refresh.mutate({ year })}
            >
              <Icon name="refresh" size={16} />
              {refresh.isPending ? t('refreshing') : t('refresh')}
            </Button>
            <Button variant="pri" data-testid="unterhalt-add" onPress={() => set({ add: true })}>
              <Icon name="plus" size={16} />
              {t('rcpt.add')}
            </Button>
          </>
        }
      />
      <PrivateNote testId="unterhalt-private">{t('private')}</PrivateNote>
      <MutationError
        errors={[refresh.error, update.error]}
        text={(reason) => t('failed', { reason })}
        testId="unterhalt-error"
      />
      {ov && confirmed.length === 0 && (
        <p className={css.muted} data-testid="unterhalt-none-confirmed">
          {t('rcpt.noneConfirmed')}
        </p>
      )}
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError || !ov ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="unterhalt-tracker"
          kpis={
            <KpiStrip
              label={t('section')}
              items={[
                {
                  id: 'total',
                  label: t('total'),
                  value: <Amount value={amt(ov.total)} />,
                  ...(amt(ov.potentialTotal) !== amt(ov.total)
                    ? {
                        sub: t('totalSub', { amount: fmt.money(amt(ov.potentialTotal)) }),
                      }
                    : {}),
                  testId: 'unterhalt-total',
                },
                {
                  id: 'cap',
                  label: t('opfer'),
                  value: ov.netIncome && ov.opferCap ? <Amount value={amt(ov.opferCap)} /> : '—',
                  ...(ov.opferCapped ? { tone: 'warn' as const } : {}),
                },
                { id: 'people', label: t('kpi.people'), value: String(confirmed.length) },
                {
                  id: 'candidates',
                  label: t('kpi.candidates'),
                  value: String(candidates.length),
                  ...(candidates.length > 0 ? { tone: 'warn' as const } : {}),
                },
              ]}
            />
          }
          actions={<OpferCard t={t} ov={ov} onEdit={() => set({ net: true })} />}
          list={
            <RecordList<UnterhaltRecipient>
              label={t('rcpt.title')}
              testId="unterhalt-list"
              rowTestId="unterhalt-row"
              rows={rows}
              groups={groups}
              rowKey={(r) => r.id}
              rowName={(r) => r.label}
              titleLabel={t('col.person')}
              title={(r) => r.label}
              sub={(r) =>
                [where(r), r.relation ? t(`rel.${r.relation}` as never) : '']
                  .filter(Boolean)
                  .join(' · ')
              }
              lead={() => <Icon name="users" size={16} />}
              columns={[
                {
                  id: 'state',
                  label: t('col.state'),
                  width: 'lg',
                  priority: 'low',
                  render: (r) =>
                    r.status === UnterhaltRecipientStatus.CANDIDATE ? (
                      <span className={css.muted}>
                        {plural(t, locale, 'cand.line', r.paymentsCount, {
                          amount: fmt.money(amt(r.paidYear)),
                        })}
                      </span>
                    ) : (
                      <span data-testid={`unterhalt-state-${r.id}`}>
                        <Chip tone={STATE_TONE[r.state] ?? 'neutral'}>{stateLine(t, r)}</Chip>
                      </span>
                    ),
                },
                {
                  id: 'paid',
                  label: t('col.paid'),
                  width: 'sm',
                  align: 'end',
                  priority: 'low',
                  render: (r) => <Amount value={amt(r.paidYear)} />,
                },
                {
                  id: 'final',
                  label: t('grp.final'),
                  width: 'sm',
                  align: 'end',
                  // A household's deduction is one amount: on its first person, the others
                  // point to it instead of repeating it (it would read as twice the sum).
                  render: (r) => {
                    const g = groupOf.get(r.id)
                    if (!g) return '—'
                    const first = g.recipientIds.find((id) => rows.some((x) => x.id === id))
                    return first === r.id || first === undefined ? (
                      <span data-testid={`unterhalt-final-${g.key}`}>
                        <Amount value={amt(g.final)} />
                      </span>
                    ) : (
                      <span className={css.muted}>{t('grp.sameHousehold')}</span>
                    )
                  },
                },
              ]}
              openId={openId}
              onOpen={(id) => set({ open: { kind: 'tax_unterhalt_recipient', id } })}
              decisions={(r) =>
                r.status === UnterhaltRecipientStatus.CANDIDATE
                  ? [
                      {
                        label: t('cand.yes'),
                        primary: true,
                        isDisabled: busy,
                        testId: `unterhalt-confirm-${r.id}`,
                        onPress: () => status(r.id, RecipientStatus.CONFIRMED),
                      },
                      {
                        label: t('cand.no'),
                        isDisabled: busy,
                        testId: `unterhalt-dismiss-${r.id}`,
                        onPress: () => status(r.id, RecipientStatus.DISMISSED),
                      },
                    ]
                  : r.status === UnterhaltRecipientStatus.DISMISSED
                    ? [
                        {
                          label: t('rcpt.restore'),
                          isDisabled: busy,
                          onPress: () => status(r.id, RecipientStatus.CANDIDATE),
                        },
                      ]
                    : undefined
              }
              tone={(r) =>
                r.status === UnterhaltRecipientStatus.CANDIDATE
                  ? 'agent'
                  : r.status === UnterhaltRecipientStatus.DISMISSED
                    ? 'dim'
                    : r.state === UnterhaltRecipientState.PENDING
                      ? 'attn'
                      : undefined
              }
              toolbar={
                dismissed.length > 0 ? (
                  <div className={css.claim}>
                    <Switch
                      isSelected={p.dismissed}
                      onChange={(v) => set({ dismissed: v })}
                      data-testid="unterhalt-show-dismissed"
                    >
                      {t('rcpt.dismissed', { n: dismissed.length })}
                    </Switch>
                  </div>
                ) : undefined
              }
              density={{ value: density, onChange: setDensity }}
              {...(rows.length === 0
                ? {
                    status: (
                      <p className={css.empty} data-testid="unterhalt-cand-empty">
                        {t('cand.empty')} {t('rcpt.empty')}
                      </p>
                    ),
                  }
                : {})}
            />
          }
        />
      )}
      {ov && <Donations t={t} ov={ov} year={year} />}
      {openId && ov && (
        <RecipientDrawer
          t={t}
          ov={ov}
          year={year}
          id={openId}
          ids={rows.map((r) => r.id)}
          onOpen={(id) => set({ open: { kind: 'tax_unterhalt_recipient', id } })}
          onEdit={(id) => set({ edit: id })}
          onPay={(id) => set({ pay: id })}
          onClose={() => set({ open: null })}
        />
      )}
      <NewRecipientForm t={t} year={year} open={p.add} onClose={() => set({ add: false })} />
      <RecipientForm
        t={t}
        year={year}
        r={editing}
        open={editing !== undefined}
        onClose={() => set({ edit: '' })}
      />
      <PaymentForm
        t={t}
        year={year}
        r={paying}
        open={paying !== undefined}
        onClose={() => set({ pay: '' })}
      />
      {ov && (
        <SettingsForm t={t} year={year} ov={ov} open={p.net} onClose={() => set({ net: false })} />
      )}
    </section>
  )
}

function OpferCard({ t, ov, onEdit }: { t: UT; ov: UnterhaltOverview; onEdit: () => void }) {
  const { fmt } = useLocale()
  return (
    <div className={css.card} data-testid="unterhalt-opfer">
      <div className={css.cardHead}>
        <h3 className={css.cardTitle}>{t('opfer')}</h3>
        {ov.opferCapped && <Chip tone="warn">{t('opferCapped')}</Chip>}
        <Button size="sm" data-testid="unterhalt-net-edit" onPress={onEdit}>
          {t('net.edit')}
        </Button>
      </div>
      <p className={css.muted}>
        {ov.netIncome && ov.opferCap
          ? t('opferSub', {
              pct: ov.opferPct,
              net: fmt.money(amt(ov.netIncome)),
              cap: fmt.money(amt(ov.opferCap)),
            })
          : t('opferNone')}
      </p>
    </div>
  )
}

type DrawerTab = 'calc' | 'data' | 'check' | 'payments'

function RecipientDrawer({
  t,
  ov,
  year,
  id,
  ids,
  onOpen,
  onEdit,
  onPay,
  onClose,
}: {
  t: UT
  ov: UnterhaltOverview
  year: number
  id: string
  ids: readonly string[]
  onOpen: (id: string) => void
  onEdit: (id: string) => void
  onPay: (id: string) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<DrawerTab>('calc')
  const { confirm, dialog } = useConfirm()
  const accept = useTaxMutation(UnterhaltService.method.acceptTaxUnterhalt)
  const withdraw = useTaxMutation(UnterhaltService.method.withdrawTaxUnterhalt)
  const remove = useTaxMutation(UnterhaltService.method.deleteTaxUnterhaltRecipient)
  const setYear = useTaxMutation(UnterhaltService.method.setTaxUnterhaltYear)
  const busy = accept.isPending || withdraw.isPending || setYear.isPending
  const r = ov.recipients.find((x) => x.id === id)
  const at = ids.indexOf(id)
  const common = {
    open: true,
    onClose,
    kind: t('rcpt.kind'),
    icon: 'users' as const,
    testId: 'unterhalt-drawer',
    closeTestId: 'unterhalt-drawer-close',
    nav: {
      onPrev: at > 0 ? () => onOpen(ids[at - 1] ?? '') : undefined,
      onNext: at >= 0 && at < ids.length - 1 ? () => onOpen(ids[at + 1] ?? '') : undefined,
      ...(at >= 0 ? { index: at, total: ids.length } : {}),
    },
  }
  if (!r) return <RecordDrawer {...common} status={<p className={css.empty}>{t('rcpt.gone')}</p>} />
  const g = ov.groups.find((x) => x.recipientIds.includes(r.id))
  const lead = g ? ov.recipients.find((x) => x.id === g.recipientIds[0]) : r
  const payments = ov.payments.filter((x) => (g ? g.recipientIds : [r.id]).includes(x.recipientId))
  const accepted = g?.acceptedAmount ? amt(g.acceptedAmount) : ''
  const changed = accepted !== '' && g !== undefined && accepted !== amt(g.final)
  const ready = g !== undefined && !g.pending && num(g.final) > 0
  const check = (k: 'erklaerung' | 'proof' | 'beduerftig' | 'erwerbProof', v: boolean) =>
    setYear.mutate({ year, id: r.id, [k]: v })
  const tabs: RecordTab<DrawerTab>[] = [
    {
      id: 'calc',
      label: t('tab.calc'),
      render: () =>
        g ? (
          <div className={css.pad} data-testid={`unterhalt-group-${g.key}`}>
            {/* What was transferred is always the payments' sum; while a person's data is
                missing (pending) nothing of it counts yet and the rest of the calculation is
                not there, so it says so instead of showing zeros. */}
            <Calc
              rows={[
                { label: t('grp.paid'), value: amt(g.paid) },
                ...(g.pending && num(g.paidEligible) === 0
                  ? []
                  : [
                      ...(amt(g.paidEligible) !== amt(g.paid)
                        ? [{ label: t('grp.paidEligible'), value: amt(g.paidEligible) }]
                        : []),
                      {
                        label: t('grp.hoechst', { lg: g.laendergruppe || '?' }),
                        value: amt(g.hoechst),
                      },
                      ...(num(g.reduction) > 0
                        ? [{ label: t('grp.reduction'), value: `-${amt(g.reduction)}` }]
                        : []),
                      { label: t('grp.cap'), value: amt(g.cap) },
                      { label: t('grp.final'), value: amt(g.final), total: true },
                    ]),
              ]}
            />
            {g.pending && (
              <p className={css.warn} data-testid="unterhalt-calc-pending">
                {t('grp.incomplete')}
              </p>
            )}
            {num(g.excluded) > 0 && (
              <p className={css.warn}>
                {t('grp.excluded', { amount: fmt.money(amt(g.excluded)) })}
              </p>
            )}
            {g.effect && num(g.effect) > 0 && (
              <p className={css.muted}>
                {t('grp.effectL')} <Amount value={amt(g.effect)} />
              </p>
            )}
            {accepted && (
              <p data-testid={`unterhalt-accepted-${g.key}`}>
                <Chip tone="ok">{t('grp.acceptedL')}</Chip> <Amount value={accepted} />
              </p>
            )}
            {!ready && !accepted && <p className={css.muted}>{t('grp.notReady')}</p>}
          </div>
        ) : (
          <p className={css.empty}>{stateLine(t, r)}</p>
        ),
    },
    {
      id: 'data',
      label: t('tab.data'),
      render: () => (
        <div className={css.pad}>
          <dl className={css.facts}>
            <Fact
              label={t('f.relation')}
              value={r.relation ? t(`rel.${r.relation}` as never) : '—'}
            />
            <Fact label={t('f.country')} value={r.country || '—'} />
            <Fact label={t('f.lg')} value={String(r.laendergruppe || r.laendergruppeAuto || '—')} />
            <Fact label={t('f.birth')} value={r.birthYear ? String(r.birthYear) : '—'} />
            <Fact label={t('f.exemption')} value={t(`ex.${r.exemption || 'none'}` as never)} />
            <Fact
              label={t('f.assets')}
              value={
                r.assetsOk === undefined
                  ? t('f.assets.unknown')
                  : r.assetsOk
                    ? t('f.assets.yes')
                    : t('f.assets.no')
              }
            />
            <Fact label={t('f.kindergeld')} value={r.kindergeld ? t('f.yes') : t('f.no')} />
            <Fact label={t('f.group')} value={r.householdGroup || '—'} />
            <Fact label={t('f.size')} value={r.householdSize ? String(r.householdSize) : '—'} />
            <Fact label={t('f.income')} value={<Amount value={amt(r.year?.income)} />} />
            <Fact
              label={t('f.incomeKind')}
              value={t(`inc.${r.year?.incomeKind || 'none'}` as never)}
            />
            <Fact label={t('f.kvpv')} value={<Amount value={amt(r.year?.kvPv)} />} />
            <Fact label={t('f.copayers')} value={<Amount value={amt(r.year?.coPayers)} />} />
          </dl>
        </div>
      ),
    },
    {
      id: 'check',
      label: t('check.title'),
      count: r.checklistMissing.length,
      attn: r.checklistMissing.length > 0,
      render: () => (
        <div className={css.pad} data-testid={`unterhalt-check-${r.id}`}>
          {r.state !== UnterhaltRecipientState.ELIGIBLE && (
            <p className={css.muted}>{t('check.notYet')}</p>
          )}
          {(['erklaerung', 'proof', 'beduerftig'] as const).map((k) => (
            <Checkbox
              key={k}
              isSelected={r.year?.[k] ?? false}
              isDisabled={busy}
              onChange={(v) => check(k, v)}
            >
              {t(`check.${k}`)}
            </Checkbox>
          ))}
          {r.exemption && r.country !== 'DE' && (
            <Checkbox
              isSelected={r.year?.erwerbProof ?? false}
              isDisabled={busy}
              onChange={(v) => check('erwerbProof', v)}
            >
              {t('check.erwerb')}
            </Checkbox>
          )}
        </div>
      ),
    },
    {
      id: 'payments',
      label: t('tab.payments'),
      count: payments.length,
      render: () => (
        <div className={css.pad}>
          <Payments t={t} year={year} ov={ov} recipientIds={g ? g.recipientIds : [r.id]} />
          <div>
            <Button size="sm" data-testid="unterhalt-pay-add" onPress={() => onPay(r.id)}>
              <Icon name="plus" size={14} />
              {t('pay.add')}
            </Button>
          </div>
        </div>
      ),
    },
  ]
  return (
    <>
      <RecordDrawer<DrawerTab>
        {...common}
        title={r.label}
        amount={<Amount value={amt(g?.final ?? r.paidYear)} size="xl" />}
        meta={
          <>
            <Chip tone={STATE_TONE[r.state] ?? 'neutral'}>{stateLine(t, r)}</Chip>
            {where(r) && <Chip>{where(r)}</Chip>}
            <Chip tone="private">{t('onlyYou')}</Chip>
          </>
        }
        byline={
          r.match === UnterhaltRecipientMatch.MANUAL ? t('rcpt.byHand') : t('rcpt.fromTransfers')
        }
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={
          <div className={css.foot}>
            <MutationError
              errors={[accept.error, withdraw.error, setYear.error, remove.error]}
              text={(reason) => t('failed', { reason })}
            />
            {g && lead && (!accepted || changed) && (
              <Button
                variant="pri"
                isDisabled={busy || !ready}
                data-testid={`unterhalt-accept-${g.key}`}
                onPress={() => accept.mutate({ year, id: lead.id })}
              >
                {changed ? t('grp.update') : t('grp.accept')}
              </Button>
            )}
            {g && lead && accepted && (
              <Button
                isDisabled={busy}
                data-testid={`unterhalt-withdraw-${g.key}`}
                onPress={() => withdraw.mutate({ year, id: lead.id })}
              >
                {t('grp.withdraw')}
              </Button>
            )}
            <span className={css.grow} />
            {r.match === UnterhaltRecipientMatch.MANUAL && (
              <Button
                variant="ghost"
                data-testid="unterhalt-delete"
                onPress={() =>
                  void confirm({
                    title: t('rcpt.deleteConfirm', { name: r.label }),
                    tone: 'danger',
                    icon: <Icon name="trash" />,
                    onConfirm: async () => {
                      await remove.mutateAsync({ year, id: r.id })
                      onClose()
                    },
                  })
                }
              >
                {t('rcpt.delete')}
              </Button>
            )}
            <Button data-testid="unterhalt-edit" onPress={() => onEdit(r.id)}>
              {t('rcpt.editData')}
            </Button>
          </div>
        }
      />
      {dialog}
    </>
  )
}

function Fact({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{value}</dd>
    </div>
  )
}

// The transfers of a person (or of the household they live in): the channel (a cash payment does
// not count), not Unterhalt, delete one added by hand.
function Payments({
  t,
  year,
  ov,
  recipientIds,
}: {
  t: UT
  year: number
  ov: UnterhaltOverview
  recipientIds: readonly string[]
}) {
  const { fmt } = useLocale()
  const { confirm, dialog } = useConfirm()
  const update = useTaxMutation(UnterhaltService.method.updateTaxUnterhaltPayment)
  const remove = useTaxMutation(UnterhaltService.method.deleteTaxUnterhaltPayment)
  const busy = update.isPending || remove.isPending
  const list = ov.payments.filter((x) => recipientIds.includes(x.recipientId))
  if (list.length === 0) return <p className={css.muted}>{t('pay.none')}</p>
  return (
    <>
      <MutationError
        errors={[update.error, remove.error]}
        text={(reason) => t('failed', { reason })}
      />
      <ul className={css.list}>
        {list.map((x) => (
          <li key={x.id} className={css.item} data-testid={`unterhalt-pay-${x.id}`}>
            <span className={css.itemMain}>
              <p className={css.itemTitle}>{fmt.date(x.bookingDate)}</p>
              <p className={css.itemSub}>
                {x.source === UnterhaltPaymentSource.MANUAL ? t('pay.manual') : t('pay.found')}
                {!x.counted && !x.excluded && (
                  <>
                    {' · '}
                    <Chip tone="warn">{t('pay.notCounted')}</Chip>
                  </>
                )}
              </p>
            </span>
            <span className={css.itemAmt}>
              <Amount value={amt(x.amount)} />
            </span>
            <span className={css.itemActions}>
              <Select<Channel>
                label={t('pay.channel')}
                value={(nameOf(PaymentChannelSchema, x.channel) || 'bank') as Channel}
                isDisabled={busy}
                options={CHANNELS.map((c) => ({ id: c, label: t(`ch.${c}`) }))}
                onChange={(c) => c && update.mutate({ year, id: x.id, channel: CHANNEL[c] })}
              />
              <Checkbox
                isSelected={x.excluded}
                isDisabled={busy}
                onChange={(v) => update.mutate({ year, id: x.id, excluded: v })}
              >
                {t('pay.excluded')}
              </Checkbox>
              {x.source === UnterhaltPaymentSource.MANUAL && (
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={busy}
                  data-testid="unterhalt-pay-delete"
                  onPress={() =>
                    void confirm({
                      title: t('pay.deleteConfirm', {
                        date: fmt.date(x.bookingDate),
                        amount: fmt.money(amt(x.amount)),
                      }),
                      tone: 'danger',
                      icon: <Icon name="trash" />,
                      onConfirm: async () => {
                        await remove.mutateAsync({ year, id: x.id })
                      },
                    })
                  }
                >
                  {t('rcpt.delete')}
                </Button>
              )}
            </span>
          </li>
        ))}
      </ul>
      {dialog}
    </>
  )
}

// The donations found on the caller's statements (a spouse's from a shared account shows, but
// only its owner dismisses it).
function Donations({ t, ov, year }: { t: UT; ov: UnterhaltOverview; year: number }) {
  const { fmt } = useLocale()
  const update = useTaxMutation(UnterhaltService.method.updateTaxDonation)
  return (
    <section className={css.card} data-testid="unterhalt-donations" aria-labelledby="unterhalt-don">
      <div className={css.cardHead}>
        <h3 id="unterhalt-don" className={css.cardTitle}>
          {t('don.title')}
        </h3>
      </div>
      <p className={css.muted}>{t('don.intro')}</p>
      <MutationError errors={[update.error]} text={(reason) => t('failed', { reason })} />
      {ov.donations.length === 0 ? (
        <p className={css.muted}>{t('don.empty')}</p>
      ) : (
        <ul className={css.list}>
          {ov.donations.map((d: Donation) => {
            const dim = d.status === DonationStatus.DISMISSED
            return (
              <li key={d.id} className={css.item} data-testid={`unterhalt-don-${d.id}`}>
                <span className={`${css.itemMain}${dim ? ` ${css.dim}` : ''}`}>
                  <p className={css.itemTitle}>{d.payee}</p>
                  <p className={css.itemSub}>
                    {fmt.date(d.bookingDate)} ·{' '}
                    {t(`don.reason.${nameOf(DonationReasonSchema, d.reason) || 'name'}` as never)}
                  </p>
                  <span className={css.claim}>
                    {d.visibility === Visibility.HOUSEHOLD && <Chip>{t('don.shared')}</Chip>}
                    {d.covered && <Chip tone="ok">{t('don.covered')}</Chip>}
                    {d.needsReceipt &&
                      (d.hasReceipt ? (
                        <Chip tone="ok">{t('don.hasReceipt')}</Chip>
                      ) : (
                        <span data-testid={`unterhalt-don-receipt-${d.id}`}>
                          <Chip tone="warn">{t('don.receipt')}</Chip>
                        </span>
                      ))}
                  </span>
                </span>
                <span className={css.itemAmt}>
                  <Amount value={amt(d.amount)} />
                </span>
                {d.own && (
                  <Button
                    size="sm"
                    isDisabled={update.isPending}
                    onPress={() =>
                      update.mutate({
                        year,
                        id: d.id,
                        status: dim
                          ? UpdateTaxDonationRequestStatus.DETECTED
                          : UpdateTaxDonationRequestStatus.DISMISSED,
                      })
                    }
                  >
                    {dim ? t('don.restore') : t('don.dismiss')}
                  </Button>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
