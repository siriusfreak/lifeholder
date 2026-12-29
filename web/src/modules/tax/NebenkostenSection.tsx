import type { MessageInitShape } from '@bufbuild/protobuf'
import { useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { DateCtl, SelectCtl, useObligationForm } from '../../components/obligations/form.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  NebenkostenClass,
  NebenkostenLineSource,
  NebenkostenService,
  type NebenkostenStatement,
  NebenkostenStatementAllocation,
  NebenkostenStatementLateness,
  UpdateTaxNebenkostenRequestAllocation,
  UpdateTaxNebenkostenRequestSchema,
} from '../../gen/lifeholder/taxextras/v1/taxextras_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import css from './expenses.module.css'
import { Calc, MutationError, SectionHead, useTaxMutation } from './expenses.tsx'
import { messages } from './i18n.ts'
import { nkMessages } from './nebenkostenI18n.ts'
import { EvidenceLink } from './parts.tsx'
import { amt, num } from './rpc.ts'

type NT = TFunction<MessageKey<typeof nkMessages>>

// The statement open in the drawer (?open=tax_nebenkosten:<id>) and its form (?edit=<id>).
const schema = {
  open: param.open(),
  edit: param.string({ max: 64 }),
}

function whose(t: NT, s: NebenkostenStatement): string {
  return s.visibility === Visibility.HOUSEHOLD
    ? t('nk.shared')
    : s.isMine
      ? t('nk.private')
      : t('nk.partner')
}

function late(s: NebenkostenStatement): 'late' | 'late_check' | null {
  return s.lateness === NebenkostenStatementLateness.LATE
    ? 'late'
    : s.lateness === NebenkostenStatementLateness.LATE_CHECK
      ? 'late_check'
      : null
}

function Certificate({ t, s }: { t: NT; s: NebenkostenStatement }) {
  if (s.hasCertificate) {
    return (
      <span data-testid="tax-nk-cert">
        <Chip tone="ok">{t('nk.certificate.yes')}</Chip>
      </span>
    )
  }
  if (s.needsCertificate) {
    return (
      <span data-testid="tax-nk-cert">
        <Chip tone="warn">{t('nk.certificate.no')}</Chip>
      </span>
    )
  }
  if (s.lines.some((l) => l.source === NebenkostenLineSource.EINVOICE)) {
    return (
      <span data-testid="tax-nk-cert">
        <Chip>{t('nk.certificate.einvoice')}</Chip>
      </span>
    )
  }
  return null
}

// «Налоги → Расходы → Nebenkosten» (§9.34): every Neben-/Betriebskostenabrechnung the caller sees,
// with its §35a lines, the share per tax year, the §556 Abs. 3 BGB deadlines and, when the labour
// share is missing, the letter asking the landlord for the Bescheinigung. A statement opens in a
// drawer; its owner changes the date it arrived and the allocation in a form drawer.
export default function NebenkostenSection({ year }: { year: number }) {
  const t = useT(nkMessages)
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const q = useQuery(NebenkostenService.method.listTaxNebenkosten, {})
  const refresh = useTaxMutation(NebenkostenService.method.refreshTaxNebenkosten)
  const rows = q.data?.list?.statements ?? []
  const openId = p.open?.kind === 'tax_nebenkosten' ? p.open.id : null
  const editing = p.edit ? rows.find((s) => s.id === p.edit) : undefined
  const credit = (s: NebenkostenStatement) => num(s.years.find((y) => y.year === year)?.creditEur)
  return (
    <section className={css.section} data-testid="tax-nebenkosten" aria-label={t('nk.title')}>
      <SectionHead
        title={t('nk.title')}
        lead={t('nk.intro')}
        actions={
          <Button
            isDisabled={refresh.isPending}
            data-testid="tax-nk-refresh"
            onPress={() => refresh.mutate({})}
          >
            <Icon name="refresh" size={16} />
            {refresh.isPending ? t('nk.refreshing') : t('nk.refresh')}
          </Button>
        }
      />
      <MutationError errors={[refresh.error]} text={(reason) => t('nk.saveError', { reason })} />
      {q.isPending ? (
        <Skeleton rows={4} label={t('nk.loading')} />
      ) : q.isError ? (
        <div data-testid="tax-nk-error">
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        </div>
      ) : (
        <RecordTracker
          testId="tax-nk-tracker"
          kpis={
            rows.length > 0 && (
              <KpiStrip
                label={t('nk.title')}
                items={[
                  { id: 'count', label: t('nk.kpi.count'), value: String(rows.length) },
                  {
                    id: 'credit',
                    label: t('nk.kpi.credit', { year }),
                    value: <Amount value={rows.reduce((a, s) => a + credit(s), 0).toFixed(2)} />,
                  },
                  {
                    id: 'certificate',
                    label: t('nk.kpi.certificate'),
                    value: String(rows.filter((s) => s.needsCertificate).length),
                    ...(rows.some((s) => s.needsCertificate) ? { tone: 'warn' as const } : {}),
                  },
                  {
                    id: 'late',
                    label: t('nk.kpi.late'),
                    value: String(rows.filter((s) => late(s) !== null).length),
                    ...(rows.some((s) => late(s) !== null) ? { tone: 'danger' as const } : {}),
                  },
                ]}
              />
            )
          }
          list={
            <RecordList<NebenkostenStatement>
              label={t('nk.title')}
              testId="tax-nk-list"
              rowTestId="tax-nk-statement"
              rows={rows}
              rowKey={(s) => s.id}
              rowName={(s) => s.title || s.periodLabel}
              titleLabel={t('nk.col.statement')}
              title={(s) => s.title || s.periodLabel}
              sub={(s) =>
                [s.landlord, `${t('nk.period')}: ${s.periodLabel}`].filter(Boolean).join(' · ')
              }
              lead={() => <Icon name="bolt" size={16} />}
              columns={[
                {
                  id: 'whose',
                  label: t('nk.col.whose'),
                  width: 'sm',
                  priority: 'low',
                  render: (s) => <Chip>{whose(t, s)}</Chip>,
                },
                {
                  id: 'objection',
                  label: t('nk.objectionDue'),
                  width: 'md',
                  priority: 'low',
                  render: (s) => (s.objectionDue ? fmt.date(s.objectionDue) : '—'),
                },
                {
                  id: 'state',
                  label: t('nk.col.state'),
                  width: 'md',
                  render: (s) => (
                    <span className={css.claim}>
                      <Certificate t={t} s={s} />
                      {late(s) && (
                        <span data-testid="tax-nk-late">
                          <Chip tone="danger">{t(`nk.late.${late(s) ?? 'late'}`)}</Chip>
                        </span>
                      )}
                    </span>
                  ),
                },
                {
                  id: 'credit',
                  label: t('nk.col.creditYear', { year }),
                  width: 'sm',
                  align: 'end',
                  render: (s) => <Amount value={credit(s).toFixed(2)} />,
                },
              ]}
              openId={openId}
              onOpen={(id) => set({ open: { kind: 'tax_nebenkosten', id } })}
              tone={(s) => (late(s) ? 'attn' : s.needsCertificate ? 'agent' : undefined)}
              density={{ value: density, onChange: setDensity }}
              {...(rows.length === 0
                ? {
                    status: (
                      <p className={css.empty} data-testid="tax-nk-empty">
                        {t('nk.empty')}
                      </p>
                    ),
                  }
                : {})}
            />
          }
        />
      )}
      {openId && (
        <StatementDrawer
          t={t}
          rows={rows}
          id={openId}
          year={year}
          loading={q.isPending}
          onOpen={(id) => set({ open: { kind: 'tax_nebenkosten', id } })}
          onEdit={(id) => set({ edit: id })}
          onClose={() => set({ open: null })}
        />
      )}
      <StatementForm
        t={t}
        s={editing}
        open={editing !== undefined}
        onClose={() => set({ edit: '' })}
      />
    </section>
  )
}

type DrawerTab = 'details' | 'lines' | 'years' | 'letter'

function StatementDrawer({
  t,
  rows,
  id,
  year,
  loading,
  onOpen,
  onEdit,
  onClose,
}: {
  t: NT
  rows: readonly NebenkostenStatement[]
  id: string
  year: number
  loading: boolean
  onOpen: (id: string) => void
  onEdit: (id: string) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<DrawerTab>('details')
  const ids = rows.map((s) => s.id)
  const at = ids.indexOf(id)
  const s = rows[at]
  const common = {
    open: true,
    onClose,
    kind: t('nk.kind'),
    icon: 'bolt' as const,
    testId: 'tax-nk-drawer',
    closeTestId: 'tax-nk-drawer-close',
    nav: {
      onPrev: at > 0 ? () => onOpen(ids[at - 1] ?? '') : undefined,
      onNext: at >= 0 && at < ids.length - 1 ? () => onOpen(ids[at + 1] ?? '') : undefined,
      ...(at >= 0 ? { index: at, total: ids.length } : {}),
    },
  }
  if (!s) {
    return (
      <RecordDrawer
        {...common}
        status={loading ? <Skeleton rows={3} /> : <p className={css.empty}>{t('nk.gone')}</p>}
      />
    )
  }
  const balance = s.balanceEur ? amt(s.balanceEur) : undefined
  const owes = balance !== undefined && Number(balance) > 0
  const tabs: RecordTab<DrawerTab>[] = [
    {
      id: 'details',
      label: t('nk.tab.details'),
      render: () => (
        <div className={css.pad}>
          <dl className={css.facts}>
            <div>
              <dt>{t('nk.document')}</dt>
              <dd>
                <EvidenceLink kind="document" id={s.documentId} year={year}>
                  {s.title || s.periodLabel}
                </EvidenceLink>
              </dd>
            </div>
            {s.issuedOn && (
              <div>
                <dt>{t('nk.issued')}</dt>
                <dd>{fmt.date(s.issuedOn)}</dd>
              </div>
            )}
            <div>
              <dt>{t('nk.received')}</dt>
              <dd data-testid="tax-nk-received">
                {s.receivedManual
                  ? fmt.date(s.receivedManual)
                  : s.receivedOn
                    ? t('nk.receivedAuto', { date: fmt.date(s.receivedOn) })
                    : '—'}
              </dd>
            </div>
            {balance !== undefined && (
              <div>
                <dt>{owes ? t('nk.balance.owe') : t('nk.balance.credit')}</dt>
                <dd>
                  <Amount value={balance.replace(/^-/, '')} />
                </dd>
              </div>
            )}
            {s.advancesEur && (
              <div>
                <dt>{t('nk.advances')}</dt>
                <dd>
                  <Amount value={amt(s.advancesEur)} />
                </dd>
              </div>
            )}
            {s.abrechnungDue && (
              <div>
                <dt>{t('nk.abrechnungDue')}</dt>
                <dd>{fmt.date(s.abrechnungDue)}</dd>
              </div>
            )}
            {s.objectionDue && (
              <div>
                <dt>{t('nk.objectionDue')}</dt>
                <dd data-testid="tax-nk-objection">{fmt.date(s.objectionDue)}</dd>
              </div>
            )}
            <div>
              <dt>{t('nk.allocation')}</dt>
              <dd>
                {s.allocation === NebenkostenStatementAllocation.VORAUSZAHLUNG
                  ? t('nk.allocation.vorauszahlung')
                  : t('nk.allocation.abrechnung')}
              </dd>
            </div>
          </dl>
          {!s.isMine && <p className={css.muted}>{t('nk.ownerOnly')}</p>}
        </div>
      ),
    },
    {
      id: 'lines',
      label: t('nk.lines'),
      count: s.lines.length,
      render: () =>
        s.lines.length === 0 ? (
          <p className={css.empty}>{t('nk.noLines')}</p>
        ) : (
          <ul className={`${css.list} ${css.pad}`} data-testid="tax-nk-lines">
            {s.lines.map((l, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: lines have no id and never reorder
              <li key={i} className={css.item}>
                <span className={css.itemMain}>
                  <p className={css.itemTitle}>{l.desc}</p>
                  <p className={css.itemSub}>
                    {l.class === NebenkostenClass.HANDWERKER
                      ? t('nk.class.handwerker')
                      : t('nk.class.haushaltsnah')}
                    {' · '}
                    {t('nk.col.labour')}:{' '}
                    {l.labourEur ? <Amount value={amt(l.labourEur)} /> : t('nk.labourUnknown')}
                  </p>
                </span>
                <span className={css.itemAmt}>
                  <Amount value={amt(l.amountEur)} />
                </span>
              </li>
            ))}
          </ul>
        ),
    },
    {
      id: 'years',
      label: t('nk.years'),
      count: s.years.length,
      render: () => (
        <div className={css.pad} data-testid="tax-nk-years">
          {s.years.map((y) => (
            <div key={y.year} className={y.year === year ? css.card : undefined}>
              <p className={css.itemTitle}>{y.year}</p>
              <Calc
                rows={[
                  { label: t('nk.col.hh'), value: amt(y.haushaltsnahEur) },
                  { label: t('nk.col.hw'), value: amt(y.handwerkerEur) },
                  { label: t('nk.col.unknown'), value: amt(y.unknownEur) },
                  { label: t('nk.col.credit'), value: amt(y.creditEur), total: true },
                ]}
              />
            </div>
          ))}
        </div>
      ),
    },
    ...(s.needsCertificate
      ? [
          {
            id: 'letter' as const,
            label: t('nk.letter.open'),
            render: () => <Letter t={t} id={s.id} />,
          },
        ]
      : []),
  ]
  return (
    <RecordDrawer<DrawerTab>
      {...common}
      title={s.title || s.periodLabel}
      amount={
        balance !== undefined ? <Amount value={balance.replace(/^-/, '')} size="xl" /> : undefined
      }
      meta={
        <>
          <Chip>{whose(t, s)}</Chip>
          <Certificate t={t} s={s} />
          {late(s) && <Chip tone="danger">{t(`nk.late.${late(s) ?? 'late'}`)}</Chip>}
        </>
      }
      byline={[s.landlord, s.periodLabel].filter(Boolean).join(' · ')}
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
      {...(s.isMine
        ? {
            footer: (
              <div className={css.foot}>
                <span className={css.grow} />
                <Button data-testid="tax-nk-edit" onPress={() => onEdit(s.id)}>
                  {t('nk.edit')}
                </Button>
              </div>
            ),
          }
        : {})}
    />
  )
}

// The letter asking the landlord for the §35a Bescheinigung, to copy.
function Letter({ t, id }: { t: NT; id: string }) {
  const q = useQuery(NebenkostenService.method.getTaxNebenkostenLetter, { id })
  const [copied, setCopied] = useState(false)
  const l = q.data?.letter
  if (q.isPending) return <Skeleton rows={3} />
  if (q.isError || !l) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  return (
    <div className={css.pad} data-testid="tax-nk-letter">
      <p className={css.muted}>{l.explanation}</p>
      <p className={css.text}>
        <strong>{t('nk.letter.subject')}:</strong> {l.subject}
      </p>
      <pre className={css.letter} lang="de">
        {l.body}
      </pre>
      <div>
        <Button
          size="sm"
          onPress={() =>
            void navigator.clipboard
              ?.writeText(`${l.subject}\n\n${l.body}`)
              .then(() => setCopied(true))
          }
        >
          {copied ? t('nk.letter.copied') : t('nk.letter.copy')}
        </Button>
      </div>
    </div>
  )
}

interface Values {
  receivedOn: string
  allocation: 'abrechnung' | 'vorauszahlung'
}

// The owner's changes of a statement: the day it arrived (empty: the day lifeholder got it) and
// how its §35a amounts spread over the years.
function StatementForm({
  t,
  s,
  open,
  onClose,
}: {
  t: NT
  s: NebenkostenStatement | undefined
  open: boolean
  onClose: () => void
}) {
  const update = useTaxMutation(NebenkostenService.method.updateTaxNebenkosten)
  const f = useObligationForm({
    open,
    deps: [s?.id],
    initial: (): Values => ({
      receivedOn: s?.receivedManual ?? '',
      allocation:
        s?.allocation === NebenkostenStatementAllocation.VORAUSZAHLUNG
          ? 'vorauszahlung'
          : 'abrechnung',
    }),
    schema: UpdateTaxNebenkostenRequestSchema,
    toRequest: (v: Values): MessageInitShape<typeof UpdateTaxNebenkostenRequestSchema> => {
      const allocation =
        v.allocation === 'vorauszahlung'
          ? UpdateTaxNebenkostenRequestAllocation.VORAUSZAHLUNG
          : UpdateTaxNebenkostenRequestAllocation.ABRECHNUNG
      const was =
        s?.allocation === NebenkostenStatementAllocation.VORAUSZAHLUNG
          ? 'vorauszahlung'
          : 'abrechnung'
      return {
        id: s?.id ?? '',
        ...(v.allocation !== was ? { allocation } : {}),
        ...(v.receivedOn !== (s?.receivedManual ?? '')
          ? v.receivedOn
            ? { receivedOn: v.receivedOn }
            : { clearReceived: true }
          : {}),
      }
    },
    send: (req) => update.mutateAsync(req),
    onDone: onClose,
    errors: messages,
  })
  const { control } = f.form
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('nk.kind')}
      icon="bolt"
      title={s ? s.title || s.periodLabel : t('nk.kind')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('nk.save')}
      error={f.error}
      testId="tax-nk-form"
    >
      <DateCtl
        control={control}
        name="receivedOn"
        label={t('nk.received')}
        description={t('nk.receivedHint')}
        errors={f.errors}
        max={todayLocalIso()}
        optional
      />
      <SelectCtl
        control={control}
        name="allocation"
        label={t('nk.allocation')}
        description={t('nk.allocationHint')}
        errors={f.errors}
        options={[
          { id: 'abrechnung', label: t('nk.allocation.abrechnung') },
          { id: 'vorauszahlung', label: t('nk.allocation.vorauszahlung') },
        ]}
      />
    </FormDrawer>
  )
}
