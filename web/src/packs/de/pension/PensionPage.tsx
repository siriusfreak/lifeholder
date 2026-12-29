import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useId, useMemo, useState } from 'react'
import { Link } from 'react-router'
import { links } from '../../../app/links.ts'
import { param, useUrlState } from '../../../app/useUrlState.ts'
import { PlanHeader } from '../../../components/plan/PlanHeader.tsx'
import type {
  Finding,
  GetPensionOverviewResponse,
  Product,
  Statement,
} from '../../../gen/lifeholder/pension/v1/pension_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { HelpPopover } from '../../../ui/HelpPopover.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { ConfirmDialog } from '../../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../../ui/kit/KpiStrip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../../ui/kit/RecordDrawer.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../../ui/kit/RecordTracker.tsx'
import { useUndo } from '../../../ui/kit/Toast.tsx'
import { ProductForm, ProfileForm, StatementForm } from './forms.tsx'
import { messages } from './i18n.ts'
import s from './pension.module.css'
import {
  amt,
  FindingKind,
  InfoStatus,
  num,
  PensionService,
  ProductStatus,
  periodKindName,
  periodLabel,
  pointsFromName,
  productKindName,
  regimeName,
  retirementFromName,
  StatementKind,
  StatementStatus,
  sourceName,
  statementKindName,
  TargetMode,
  useInvalidatePension,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>
type Fmt = ReturnType<typeof useLocale>['fmt']

// The letter or product open in its drawer (?statement=, ?product=) and the forms (?add=, ?edit=).
const schema = {
  statement: param.string({ max: 64 }),
  product: param.string({ max: 64 }),
  add: param.optionalOneOf(['statement', 'product'] as const),
  edit: param.optionalOneOf(['profile', 'statement', 'product'] as const),
}

// «План и капитал → Пенсия» (PLAN §2.2, §3 stage 5) on lifeholder.pension.v1. The caller's own
// (private, no Мои / Общие / Все): what to do first (a letter to check, a Renteninformation due),
// the Regelaltersrente and the Rentenlücke as figures, the projection with its assumptions, the DRV
// letters and the bAV / Riester / Rürup products as lists whose rows open a drawer, and the
// Versicherungsverlauf check; the legal values beside them. A letter, a product and the settings are
// FormDrawers checked by the requests' protovalidate rules.
export function PensionPage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const q = useQuery(PensionService.method.getPensionOverview, {})
  const o = q.data
  const editStatement =
    p.edit === 'statement' ? o?.statements.find((x) => x.id === p.statement) : undefined
  const editProduct = p.edit === 'product' ? o?.products.find((x) => x.id === p.product) : undefined
  return (
    <div className={s.page} data-testid="pension-page">
      <PlanHeader>
        <HelpPopover title={t('page.help')} testId="pension-help">
          {t('page.lead')}
        </HelpPopover>
        <Button
          icon={<Icon name="sliders" size={16} />}
          onPress={() => set({ edit: 'profile' })}
          isDisabled={!o}
          data-testid="pension-settings"
        >
          {t('set.title')}
        </Button>
        <Button
          icon={<Icon name="plus" size={16} />}
          onPress={() => set({ add: 'product' })}
          data-testid="pension-product-add"
        >
          {t('pr.addShort')}
        </Button>
        <Button
          variant="pri"
          icon={<Icon name="plus" size={16} />}
          onPress={() => set({ add: 'statement' })}
          data-testid="pension-statement-add"
        >
          {t('st.addShort')}
        </Button>
      </PlanHeader>
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="pension-tracker"
          actions={
            <Actions
              t={t}
              o={q.data}
              onOpen={(id) => set({ statement: id })}
              onAdd={() => set({ add: 'statement' })}
            />
          }
          kpis={<Kpis t={t} o={q.data} />}
          list={
            <>
              <Summary t={t} o={q.data} />
              <Statements
                t={t}
                o={q.data}
                openId={p.statement || null}
                onOpen={(id) => set({ statement: id, product: '' })}
              />
              <Products
                t={t}
                o={q.data}
                openId={p.product || null}
                onOpen={(id) => set({ product: id, statement: '' })}
              />
              <Gaps t={t} o={q.data} />
            </>
          }
          aside={
            <div className={s.aside}>
              <Info t={t} o={q.data} />
              <Params t={t} o={q.data} />
            </div>
          }
        />
      )}
      {o && (
        <>
          <StatementDrawer
            t={t}
            o={o}
            id={p.edit ? null : p.statement || null}
            onMove={(id) => set({ statement: id })}
            onEdit={() => set({ edit: 'statement' })}
            onClose={() => set({ statement: '' })}
          />
          <ProductDrawer
            t={t}
            o={o}
            id={p.edit ? null : p.product || null}
            onMove={(id) => set({ product: id })}
            onEdit={() => set({ edit: 'product' })}
            onClose={() => set({ product: '' })}
          />
          <StatementForm
            t={t}
            open={p.add === 'statement' || editStatement !== undefined}
            initial={editStatement}
            onClose={() => set({ add: undefined, edit: undefined })}
          />
          <ProductForm
            t={t}
            open={p.add === 'product' || editProduct !== undefined}
            initial={editProduct}
            onClose={() => set({ add: undefined, edit: undefined })}
          />
          <ProfileForm
            t={t}
            o={o}
            open={p.edit === 'profile'}
            onClose={() => set({ edit: undefined })}
          />
        </>
      )}
    </div>
  )
}

// «Что сделать»: a letter that needs a look (parsed with doubts, or someone else's), a
// Renteninformation that is due; the check runs from its head.
function Actions({
  t,
  o,
  onOpen,
  onAdd,
}: {
  t: T
  o: GetPensionOverviewResponse
  onOpen: (id: string) => void
  onAdd: () => void
}) {
  const { fmt } = useLocale()
  const check = useMutation(PensionService.method.checkPension)
  const items: ActionItem[] = []
  for (const st of o.statements) {
    if (st.status !== StatementStatus.REVIEW && !st.otherPerson) continue
    items.push({
      id: `st-${st.id}`,
      chip: { label: t('st.review'), tone: 'warn' },
      text: `${t(`st.kind.${statementKindName(st.kind)}`)} · ${fmt.date(st.issuedOn)}${
        st.otherPerson ? ` · ${t('st.otherPersonShort')}` : ''
      }`,
      action: { label: t('open'), onPress: () => onOpen(st.id) },
    })
  }
  if (o.info?.status === InfoStatus.DUE) {
    items.push({
      id: 'info',
      chip: { label: t('info.chip'), tone: 'warn' },
      text: <InfoText t={t} o={o} />,
      action: { label: t('st.addShort'), onPress: onAdd },
    })
  }
  return (
    <ActionStrip
      title={t('actions.title')}
      items={items}
      onCheck={() => check.mutate({})}
      checking={check.isPending}
      checkLabel={check.isSuccess ? t('check.queued') : t('check.now')}
      testId="pension-actions"
    />
  )
}

// Итого в месяц · Rentenlücke (or the surplus) · Gesetzliche Rente netto · Entgeltpunkte к пенсии.
function Kpis({ t, o }: { t: T; o: GetPensionOverviewResponse }) {
  const { fmt } = useLocale()
  const p = o.projection
  if (!p || (p.total === undefined && !p.epNowUnknown)) return null
  const gap = p.gap ? num(p.gap) : undefined
  const items: Kpi[] = [
    {
      id: 'total',
      label: t('sum.total'),
      value: p.total ? (
        <span data-testid="pension-total">
          <Amount value={amt(p.total)} tone="none" />
        </span>
      ) : (
        '—'
      ),
      ...(p.retirementOn ? { sub: t('sum.start', { date: fmt.date(p.retirementOn) }) } : {}),
    },
    {
      id: 'gap',
      label: gap !== undefined && gap <= 0 ? t('sum.surplus') : t('sum.gap'),
      value:
        gap === undefined ? (
          '—'
        ) : (
          <span data-testid="pension-gap" data-gap={gap > 0 ? 'bad' : 'good'}>
            <Amount value={Math.abs(gap).toFixed(2)} tone="none" />
          </span>
        ),
      ...(p.target ? { sub: t('kpi.target', { amount: fmt.money(amt(p.target)) }) } : {}),
      ...(gap !== undefined ? { tone: gap > 0 ? ('warn' as const) : ('positive' as const) } : {}),
    },
    {
      id: 'net',
      label: t('sum.net'),
      value: p.net ? <Amount value={amt(p.net)} tone="none" /> : '—',
      ...(p.gross ? { sub: t('kpi.gross', { amount: fmt.money(amt(p.gross)) }) } : {}),
    },
    {
      id: 'points',
      label: t('kpi.points'),
      value: p.epAtRetirement ? fmt.number(Number(p.epAtRetirement), 2) : '—',
      ...(p.epNow ? { sub: t('kpi.pointsNow', { n: fmt.number(Number(p.epNow), 2) }) } : {}),
    },
  ]
  return (
    <div data-testid="pension-kpis">
      <KpiStrip label={t('sum.title')} items={items} />
    </div>
  )
}

const dec = (v: string | undefined, digits: number, fmt: Fmt) =>
  v === undefined ? '—' : fmt.number(Number(v), digits)

// «Прогноз Regelaltersrente»: how the figures above come about — the statutory pension before and
// after the deductions, the products, the target; the start and the points; the DRV's own figure
// and the assumptions. While the points earned so far are unknown it says so instead.
function Summary({ t, o }: { t: T; o: GetPensionOverviewResponse }) {
  const { fmt } = useLocale()
  const id = useId()
  const p = o.projection
  const params = o.params
  return (
    <section className={s.card} aria-labelledby={id} data-testid="pension-summary">
      <h2 id={id} className={s.h}>
        {t('sum.title')}
      </h2>
      {!p ? null : p.epNowUnknown ? (
        <>
          <p className={s.notice} role="status" data-testid="pension-ep-unknown">
            {/* Without any DRV letter there is none below to complete: offer adding one. */}
            {t(o.statements.length > 0 ? 'sum.unknownNow' : 'sum.unknownNoStatement')}
          </p>
          <dl className={s.kv}>
            <dt>{t('sum.products')}</dt>
            <dd>
              <Amount value={amt(p.productsTotal)} tone="none" />
            </dd>
            <dt>{t('sum.target')}</dt>
            <dd>{p.target ? <Amount value={amt(p.target)} tone="none" /> : t('none')}</dd>
          </dl>
          {Number(p.epPerYear) > 0 && (
            <p className={s.text} data-testid="pension-points">
              {t('sum.pointsUnknown', {
                perYear: dec(p.epPerYear, 2, fmt),
                years: dec(p.yearsLeft, 1, fmt),
              })}{' '}
              <span className={s.muted}>
                · {t(`sum.pointsFrom.${pointsFromName(p.epPerYearFrom)}`)}
              </span>
            </p>
          )}
        </>
      ) : p.total === undefined ? (
        <p className={s.muted}>{t('sum.empty')}</p>
      ) : (
        <>
          <dl className={s.kv}>
            {p.gross && (
              <>
                <dt>{t('sum.gross')}</dt>
                <dd data-testid="pension-gross">
                  <Amount value={amt(p.gross)} tone="none" />
                </dd>
              </>
            )}
            {p.net && (
              <>
                <dt>{t('sum.net')}</dt>
                <dd>
                  <Amount value={amt(p.net)} tone="none" />
                </dd>
              </>
            )}
            <dt>{t('sum.products')}</dt>
            <dd>
              <Amount value={amt(p.productsTotal)} tone="none" />
            </dd>
            <dt>{t('sum.total')}</dt>
            <dd>
              <Amount value={amt(p.total)} tone="none" />
            </dd>
            <dt>
              {p.targetFrom === TargetMode.SHARE && p.netPayMedian
                ? t('sum.targetShare', {
                    share: fmt.number(Number(o.profile?.targetShare ?? '0') * 100, 0),
                    net: fmt.money(amt(p.netPayMedian)),
                  })
                : t('sum.target')}
            </dt>
            <dd>{p.target ? <Amount value={amt(p.target)} tone="none" /> : t('none')}</dd>
          </dl>
          {!p.target && <p className={s.muted}>{t('sum.targetNone')}</p>}
          {p.retirementOn && (
            <p className={s.text}>
              {t('sum.start', { date: fmt.date(p.retirementOn) })}
              {retirementFromName(p.retirementFrom) && (
                <span className={s.muted}>
                  {' '}
                  · {t(`sum.startFrom.${retirementFromName(p.retirementFrom) ?? 'birth'}`)}
                </span>
              )}
            </p>
          )}
          {p.epAtRetirement && (
            <p className={s.text} data-testid="pension-points">
              {t('sum.points', {
                now: dec(p.epNow, 2, fmt),
                perYear: dec(p.epPerYear, 2, fmt),
                years: dec(p.yearsLeft, 1, fmt),
                total: dec(p.epAtRetirement, 2, fmt),
              })}{' '}
              <span className={s.muted}>
                · {t(`sum.pointsFrom.${pointsFromName(p.epPerYearFrom)}`)}
              </span>
            </p>
          )}
          {p.statementProjected && (
            <p className={s.muted}>
              {t('sum.drv', { amount: fmt.money(amt(p.statementProjected)) })}
            </p>
          )}
        </>
      )}
      {params && (
        <details className={s.details}>
          <summary>{t('sum.assumptions')}</summary>
          <ul className={s.list}>
            <li>{t('sum.a1', { rw: fmt.money(amt(params.rentenwert)) })}</li>
            <li>{t('sum.a2', { pct: fmt.number(Number(params.deductions) * 100, 2) })}</li>
            <li>
              {t('sum.a3', {
                ret: fmt.number(Number(params.realReturn) * 100, 1),
                rate: fmt.number(Number(params.payoutRate) * 100, 1),
              })}
            </li>
            <li>{t('sum.a4')}</li>
          </ul>
        </details>
      )}
    </section>
  )
}

function statementTitle(t: T, st: Statement): string {
  return t(`st.kind.${statementKindName(st.kind)}`)
}

// A Versicherungsverlauf lists periods, not points or amounts: its figures show only when one was
// entered for it.
function hasFigures(st: Statement): boolean {
  return (
    st.kind !== StatementKind.VERSICHERUNGSVERLAUF ||
    st.entgeltpunkte !== undefined ||
    st.entitlement !== undefined ||
    st.projected !== undefined
  )
}

function StatementChips({ t, st }: { t: T; st: Statement }) {
  return (
    <>
      {st.status === StatementStatus.REVIEW && <Chip tone="warn">{t('st.review')}</Chip>}
      {st.otherPerson && <Chip tone="warn">{t('st.otherPersonShort')}</Chip>}
      {st.status === StatementStatus.MANUAL && <Chip>{t('st.manual')}</Chip>}
      {st.status === StatementStatus.DISMISSED && <Chip>{t('st.dismissed')}</Chip>}
      {st.edited && st.fromDocument && <Chip tone="info">{t('st.edited')}</Chip>}
    </>
  )
}

// «Renteninformation по годам»: the DRV letters, newest first, with the points and how many were
// gained since the letter before; a row opens the letter's drawer.
function Statements({
  t,
  o,
  openId,
  onOpen,
}: {
  t: T
  o: GetPensionOverviewResponse
  openId: string | null
  onOpen: (id: string) => void
}) {
  const { fmt } = useLocale()
  return (
    <RecordList<Statement>
      label={t('st.title')}
      testId="pension-statements"
      rowTestId="pension-statement"
      rows={o.statements}
      rowKey={(st) => st.id}
      rowName={(st) => `${statementTitle(t, st)} ${fmt.date(st.issuedOn)}`}
      titleLabel={t('st.title')}
      title={(st) => (
        <span className={s.title}>
          {statementTitle(t, st)}
          <StatementChips t={t} st={st} />
        </span>
      )}
      sub={(st) => (
        <span>
          {fmt.date(st.issuedOn)}
          {hasFigures(st) && st.entgeltpunkte && (
            <>
              {' · '}
              {t('st.points')} {fmt.number(Number(st.entgeltpunkte), 4)}
              {st.epDelta && (
                <span data-testid="pension-ep-delta">
                  {' '}
                  ({t('st.delta')} {Number(st.epDelta) >= 0 ? '+' : ''}
                  {fmt.number(Number(st.epDelta), 2)})
                </span>
              )}
            </>
          )}
          {st.periodsCount > 0 && ` · ${t('st.periods', { n: st.periodsCount })}`}
        </span>
      )}
      columns={[
        {
          id: 'entitlement',
          label: t('st.entitlement'),
          align: 'end',
          width: 'md',
          render: (st) =>
            st.entitlement ? <Amount value={amt(st.entitlement)} tone="none" /> : t('none'),
        },
        {
          id: 'projected',
          label: t('st.projected'),
          align: 'end',
          width: 'md',
          priority: 'low',
          render: (st) =>
            st.projected ? <Amount value={amt(st.projected)} tone="none" /> : t('none'),
        },
      ]}
      tone={(st) => (st.status === StatementStatus.DISMISSED ? 'dim' : undefined)}
      openId={openId}
      onOpen={onOpen}
      {...(o.statements.length === 0
        ? { status: <EmptyState title={t('st.title')} message={t('st.empty')} inline /> }
        : {})}
    />
  )
}

// One DRV letter (?statement=<id>): its figures, the contributions by year and where it came from;
// it is corrected in a form, a letter read from a document hidden or brought back, one entered by
// hand deleted after a question.
function StatementDrawer({
  t,
  o,
  id,
  onMove,
  onEdit,
  onClose,
}: {
  t: T
  o: GetPensionOverviewResponse
  id: string | null
  onMove: (id: string) => void
  onEdit: () => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidatePension()
  const patch = useMutation(PensionService.method.updatePensionStatement)
  const remove = useMutation(PensionService.method.deletePensionStatement)
  const [asking, setAsking] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const ids = o.statements.map((x) => x.id)
  const index = id ? ids.indexOf(id) : -1
  const st = index >= 0 ? o.statements[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const fail = (e: unknown) => setError(t('failed', { reason: errorText(e) }))
  return (
    <>
      <RecordDrawer
        open={id !== null && st !== undefined}
        onClose={onClose}
        kind={t('st.kindLabel')}
        icon="doc"
        testId="pension-statement-drawer"
        title={st ? statementTitle(t, st) : undefined}
        amount={
          st?.entitlement ? <Amount value={amt(st.entitlement)} size="xl" tone="none" /> : undefined
        }
        meta={
          st ? (
            <span className={s.title}>
              {fmt.date(st.issuedOn)}
              <StatementChips t={t} st={st} />
            </span>
          ) : undefined
        }
        nav={{
          onPrev: prev ? () => onMove(prev) : undefined,
          onNext: next ? () => onMove(next) : undefined,
          index,
          total: ids.length,
        }}
        tabs={
          st
            ? [
                {
                  id: 'details',
                  label: t('details'),
                  render: () => (
                    <div className={s.col}>
                      {st.otherPerson && <p className={s.notice}>{t('st.otherPerson')}</p>}
                      {hasFigures(st) && (
                        <dl className={s.kv}>
                          <dt>{t('st.points')}</dt>
                          <dd>{dec(st.entgeltpunkte, 4, fmt)}</dd>
                          <dt>{t('st.entitlement')}</dt>
                          <dd>
                            {st.entitlement ? (
                              <Amount value={amt(st.entitlement)} tone="none" />
                            ) : (
                              t('none')
                            )}
                          </dd>
                          <dt>{t('st.projected')}</dt>
                          <dd>
                            {st.projected ? (
                              <Amount value={amt(st.projected)} tone="none" />
                            ) : (
                              t('none')
                            )}
                          </dd>
                          {st.disability && (
                            <>
                              <dt>{t('st.disability')}</dt>
                              <dd>
                                <Amount value={amt(st.disability)} tone="none" />
                              </dd>
                            </>
                          )}
                          {st.retirementOn && (
                            <>
                              <dt>{t('st.retirement')}</dt>
                              <dd>{fmt.date(st.retirementOn)}</dd>
                            </>
                          )}
                        </dl>
                      )}
                      {st.contributions.length > 0 && (
                        <>
                          <h3 className={s.sub}>
                            {t('st.contribHead', { n: st.contributions.length })}
                          </h3>
                          <ul className={s.list}>
                            {st.contributions.map((c) => (
                              <li key={c.year}>
                                {t('st.contributions', {
                                  year: c.year,
                                  employee: fmt.money(amt(c.employee)),
                                  employer: fmt.money(amt(c.employer)),
                                })}
                              </li>
                            ))}
                          </ul>
                        </>
                      )}
                      {st.documentId && (
                        <Link
                          className={s.link}
                          to={links.record('document', st.documentId)}
                          data-testid="pension-statement-document"
                        >
                          {t('st.document')}
                        </Link>
                      )}
                      {error && (
                        <p className={s.error} role="alert">
                          {error}
                        </p>
                      )}
                    </div>
                  ),
                },
              ]
            : []
        }
        footer={
          st ? (
            <div className={s.drawerFoot}>
              {st.fromDocument ? (
                <Button
                  variant="ghost"
                  isDisabled={patch.isPending}
                  onPress={() =>
                    patch.mutate(
                      { id: st.id, dismissed: st.status !== StatementStatus.DISMISSED },
                      { onSuccess: () => void invalidate(), onError: fail },
                    )
                  }
                  data-testid="pension-statement-dismiss"
                >
                  {st.status === StatementStatus.DISMISSED ? t('restore') : t('dismiss')}
                </Button>
              ) : (
                <Button
                  variant="danger-soft"
                  icon={<Icon name="trash" size={16} />}
                  onPress={() => setAsking(true)}
                  data-testid="pension-statement-delete"
                >
                  {t('delete')}
                </Button>
              )}
              <Button variant="pri" onPress={onEdit} data-testid="pension-statement-edit">
                {t('edit')}
              </Button>
            </div>
          ) : undefined
        }
      />
      {st && (
        <ConfirmDialog
          isOpen={asking}
          onOpenChange={setAsking}
          title={t('st.confirmDelete', {
            kind: statementTitle(t, st),
            date: fmt.date(st.issuedOn),
          })}
          confirmLabel={t('delete')}
          icon={<Icon name="trash" />}
          onConfirm={async () => {
            await remove.mutateAsync({ id: st.id })
            await invalidate()
            onClose()
          }}
        />
      )}
    </>
  )
}

// «bAV, Riester, Rürup и частные»: each product with its contribution and the pension it adds (the
// Standmitteilung's, or an estimate); a row opens its drawer.
function Products({
  t,
  o,
  openId,
  onOpen,
}: {
  t: T
  o: GetPensionOverviewResponse
  openId: string | null
  onOpen: (id: string) => void
}) {
  const proj = useMemo(
    () => new Map((o.projection?.products ?? []).map((p) => [p.productId, p])),
    [o.projection],
  )
  return (
    <RecordList<Product>
      label={t('pr.title')}
      testId="pension-products"
      rowTestId="pension-product"
      rows={o.products}
      rowKey={(p) => p.id}
      rowName={(p) => p.name}
      titleLabel={t('pr.title')}
      title={(p) => (
        <span className={s.title}>
          <Chip tone="info">{t(`pr.kind.${productKindName(p.kind)}`)}</Chip>
          {p.name}
          {p.status === ProductStatus.DISMISSED && <Chip>{t('st.dismissed')}</Chip>}
        </span>
      )}
      sub={(p) => (
        <span>
          {[p.provider, t(`pr.source.${sourceName(p.source)}`)].filter(Boolean).join(' · ')}
          {p.monthlyContribution &&
            ` · ${t('pr.contribution')}: ${amt(p.monthlyContribution).replace('.', ',')} €`}
        </span>
      )}
      columns={[
        {
          id: 'monthly',
          label: t('pr.pension'),
          align: 'end',
          width: 'md',
          render: (p) => {
            const pp = proj.get(p.id)
            if (!pp?.monthly) return t('none')
            return (
              <span className={s.colEnd}>
                <Amount value={amt(pp.monthly)} tone="none" />
                {pp.estimated && <span className={s.muted}>{t('pr.estimated')}</span>}
              </span>
            )
          },
        },
      ]}
      tone={(p) => (p.status === ProductStatus.DISMISSED ? 'dim' : undefined)}
      openId={openId}
      onOpen={onOpen}
      {...(o.products.length === 0
        ? { status: <EmptyState title={t('pr.title')} message={t('pr.empty')} inline /> }
        : {})}
    />
  )
}

// One product (?product=<id>): its figures and source; changed in a form, a found one hidden at
// once with an undo, one entered by hand deleted after a question.
function ProductDrawer({
  t,
  o,
  id,
  onMove,
  onEdit,
  onClose,
}: {
  t: T
  o: GetPensionOverviewResponse
  id: string | null
  onMove: (id: string) => void
  onEdit: () => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const undo = useUndo()
  const errorText = useDescribeError()
  const invalidate = useInvalidatePension()
  const remove = useMutation(PensionService.method.deletePensionProduct)
  const patch = useMutation(PensionService.method.updatePensionProduct)
  const [asking, setAsking] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const ids = o.products.map((x) => x.id)
  const index = id ? ids.indexOf(id) : -1
  const p = index >= 0 ? o.products[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const pp = o.projection?.products.find((x) => x.productId === p?.id)
  const fail = (e: unknown) => setError(t('failed', { reason: errorText(e) }))
  const restore = (x: Product) =>
    patch.mutate(
      { id: x.id, dismissed: false },
      { onSuccess: () => void invalidate(), onError: fail },
    )
  return (
    <>
      <RecordDrawer
        open={id !== null && p !== undefined}
        onClose={onClose}
        kind={t('pr.kindLabel')}
        icon="hourglass"
        testId="pension-product-drawer"
        title={p?.name}
        amount={pp?.monthly ? <Amount value={amt(pp.monthly)} size="xl" tone="none" /> : undefined}
        meta={
          p ? (
            <span className={s.title}>
              <Chip tone="info">{t(`pr.kind.${productKindName(p.kind)}`)}</Chip>
              {t(`pr.source.${sourceName(p.source)}`)}
              {p.status === ProductStatus.DISMISSED && <Chip>{t('st.dismissed')}</Chip>}
            </span>
          ) : undefined
        }
        nav={{
          onPrev: prev ? () => onMove(prev) : undefined,
          onNext: next ? () => onMove(next) : undefined,
          index,
          total: ids.length,
        }}
        tabs={
          p
            ? [
                {
                  id: 'details',
                  label: t('details'),
                  render: () => (
                    <div className={s.col}>
                      <dl className={s.kv}>
                        <dt>{t('pr.provider')}</dt>
                        <dd>{p.provider || t('none')}</dd>
                        <dt>{t('pr.contribution')}</dt>
                        <dd>
                          {p.monthlyContribution ? (
                            <Amount value={amt(p.monthlyContribution)} tone="none" />
                          ) : (
                            t('none')
                          )}
                        </dd>
                        <dt>{t('pr.expected')}</dt>
                        <dd>
                          {p.expectedMonthly ? (
                            <Amount value={amt(p.expectedMonthly)} tone="none" />
                          ) : (
                            t('none')
                          )}
                        </dd>
                        <dt>{t('pr.capital')}</dt>
                        <dd>
                          {p.capital ? <Amount value={amt(p.capital)} tone="none" /> : t('none')}
                          {p.asOf && <span className={s.muted}> · {fmt.date(p.asOf)}</span>}
                        </dd>
                      </dl>
                      {pp?.monthly && (
                        <p className={s.muted}>
                          {pp.estimated
                            ? t('pr.estimate', { amount: fmt.money(amt(pp.monthly)) })
                            : t('pr.monthly', { amount: fmt.money(amt(pp.monthly)) })}
                        </p>
                      )}
                      {error && (
                        <p className={s.error} role="alert">
                          {error}
                        </p>
                      )}
                    </div>
                  ),
                },
              ]
            : []
        }
        footer={
          p ? (
            <div className={s.drawerFoot}>
              {p.status === ProductStatus.DISMISSED ? (
                <Button variant="ghost" isDisabled={patch.isPending} onPress={() => restore(p)}>
                  {t('restore')}
                </Button>
              ) : sourceName(p.source) === 'manual' ? (
                <Button
                  variant="danger-soft"
                  icon={<Icon name="trash" size={16} />}
                  onPress={() => setAsking(true)}
                  data-testid="pension-product-delete"
                >
                  {t('delete')}
                </Button>
              ) : (
                // A found product is only hidden (restore brings it back): no question, an undo.
                <Button
                  variant="ghost"
                  isDisabled={remove.isPending}
                  onPress={() =>
                    remove.mutate(
                      { id: p.id },
                      {
                        onSuccess: () => {
                          void invalidate()
                          undo({
                            message: t('pr.dismissed', { name: p.name }),
                            undo: () => restore(p),
                          })
                        },
                        onError: fail,
                      },
                    )
                  }
                  data-testid="pension-product-dismiss"
                >
                  {t('dismiss')}
                </Button>
              )}
              <Button variant="pri" onPress={onEdit} data-testid="pension-product-edit">
                {t('edit')}
              </Button>
            </div>
          ) : undefined
        }
      />
      {p && (
        <ConfirmDialog
          isOpen={asking}
          onOpenChange={setAsking}
          title={t('pr.confirmDelete', { name: p.name })}
          confirmLabel={t('delete')}
          icon={<Icon name="trash" />}
          onConfirm={async () => {
            await remove.mutateAsync({ id: p.id })
            await invalidate()
            onClose()
          }}
        />
      )}
    </>
  )
}

function findingText(t: T, f: Finding, fmt: Fmt): string {
  const month = (iso?: string) => (iso ? fmt.date(iso).replace(/^\d{2}[./]/, '') : '')
  switch (f.kind) {
    case FindingKind.VERLAUF_GAP:
      return t('gap.verlauf_gap', { from: month(f.from), to: month(f.to), n: f.months })
    case FindingKind.PAYROLL_MISSING:
      return t('gap.payroll_missing', { from: month(f.from), to: month(f.to), n: f.months })
    case FindingKind.CONTRIBUTION_MISMATCH:
      return t('gap.contribution_mismatch', {
        year: f.year ?? '',
        drv: f.drv ? fmt.money(amt(f.drv)) : '',
        payroll: f.payroll ? fmt.money(amt(f.payroll)) : '',
      })
    default:
      return t('gap.foreign_unreported', { country: f.country ?? '' })
  }
}

// «Проверка Versicherungsverlauf»: the gaps and mismatches found, the allgemeine Wartezeit, the
// countries worked in before Germany, and the Verlauf's periods as a table (opened).
function Gaps({ t, o }: { t: T; o: GetPensionOverviewResponse }) {
  const { fmt } = useLocale()
  const id = useId()
  const g = o.gaps
  if (!g) return null
  return (
    <section className={s.card} aria-labelledby={id} data-testid="pension-gaps">
      <h2 id={id} className={s.h}>
        {t('gap.title')}
      </h2>
      {!g.hasVerlauf && <p className={s.muted}>{t('gap.noVerlauf')}</p>}
      {g.cutoff && <p className={s.muted}>{t('gap.cutoff', { date: fmt.date(g.cutoff) })}</p>}
      {g.findings.length === 0 ? (
        <p className={s.text}>
          <Chip tone="ok">{t('gap.okChip')}</Chip> {t('gap.ok')}
        </p>
      ) : (
        <>
          <ul className={s.findings} data-testid="pension-findings">
            {g.findings.map((f) => (
              <li key={`${f.kind}-${f.from ?? ''}-${f.year ?? ''}-${f.country ?? ''}`}>
                <Chip tone="warn">{t('gap.chip')}</Chip>
                <span>{findingText(t, f, fmt)}</span>
              </li>
            ))}
          </ul>
          <p className={s.notice}>{t('gap.task')}</p>
        </>
      )}
      <p className={s.text}>
        {/* Without a Versicherungsverlauf the months are the payslips' only: «3 из 60» beside
            19 Entgeltpunkte would read as a missing Wartezeit. */}
        {g.waitingMonths >= g.waitingNeeded
          ? t('gap.waitingDone', { n: g.waitingMonths })
          : g.hasVerlauf
            ? t('gap.waiting', { n: g.waitingMonths, need: g.waitingNeeded })
            : t('gap.waitingPayroll', { n: g.waitingMonths })}
      </p>
      {o.countries.length > 0 && (
        <div className={s.col}>
          <h3 className={s.sub}>{t('gap.countries')}</h3>
          <ul className={s.list} data-testid="pension-countries">
            {o.countries.map((c) => (
              <li key={c.code}>
                <strong>{c.code}</strong> — {t(`regime.${regimeName(c.regime)}`)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {o.periods.length > 0 && (
        <details className={s.details}>
          <summary>{t('gap.periods', { n: o.periods.length })}</summary>
          <table className={s.table}>
            <tbody>
              {o.periods.map((p) => (
                <tr key={`${p.from}-${p.to}-${p.label}`}>
                  <td className={s.dates}>
                    {fmt.date(p.from)} – {fmt.date(p.to)}
                  </td>
                  <td>
                    <Chip tone={periodKindName(p.kind) === 'gap' ? 'warn' : 'neutral'}>
                      {t(`period.${periodKindName(p.kind)}`)}
                    </Chip>{' '}
                    {periodLabel(p.label)}
                    {p.earnings && <span className={s.muted}> · {fmt.money(amt(p.earnings))}</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
    </section>
  )
}

function InfoText({ t, o }: { t: T; o: GetPensionOverviewResponse }) {
  const { fmt } = useLocale()
  const i = o.info
  const kind = t(`st.kind.${statementKindName(i?.kind)}`)
  switch (i?.status) {
    case InfoStatus.NOT_YET:
      return <>{t('info.notYet', { date: i.eligibleOn ? fmt.date(i.eligibleOn) : '' })}</>
    case InfoStatus.DUE:
      return <>{i.nextDue ? t('info.due', { kind, date: fmt.date(i.nextDue) }) : t('info.first')}</>
    case InfoStatus.ENDED:
      return <>{t('info.ended')}</>
    case InfoStatus.OK:
      return <>{t('info.ok', { kind, date: i.nextDue ? fmt.date(i.nextDue) : '' })}</>
    default:
      return <>{t('info.unknown')}</>
  }
}

// «Renteninformation»: when the next letter is expected (or overdue, or no longer sent).
function Info({ t, o }: { t: T; o: GetPensionOverviewResponse }) {
  const id = useId()
  return (
    <section className={s.card} aria-labelledby={id}>
      <h2 id={id} className={s.h}>
        {t('info.title')}
      </h2>
      <p
        className={s.text}
        data-testid="pension-info"
        data-due={o.info?.status === InfoStatus.DUE ? '' : undefined}
      >
        <InfoText t={t} o={o} />
      </p>
    </section>
  )
}

// «Параметры расчёта»: the legal values the projection uses.
function Params({ t, o }: { t: T; o: GetPensionOverviewResponse }) {
  const { fmt } = useLocale()
  const id = useId()
  const p = o.params
  if (!p) return null
  return (
    <section className={s.card} aria-labelledby={id} data-testid="pension-params">
      <h2 id={id} className={s.h}>
        {t('params.title')}
      </h2>
      <dl className={s.kv}>
        <dt title={p.rentenwertSource}>
          {t('params.rentenwert', { date: fmt.date(p.rentenwertFrom) })}
        </dt>
        <dd>
          <Amount value={amt(p.rentenwert)} tone="none" />
        </dd>
        <dt title={p.averageWageSource}>
          {t('params.average', { year: p.averageWageYear })}{' '}
          {p.averageWageProvisional ? t('params.provisional') : ''}
        </dt>
        <dd>
          <Amount value={p.averageWage} tone="none" />
        </dd>
        <dt>{t('params.bbg', { year: p.averageWageYear })}</dt>
        <dd>
          <Amount value={p.bbgYear} tone="none" />
        </dd>
        <dt>{t('params.rate')}</dt>
        <dd>{fmt.number(Number(p.employeeRate) * 100, 1)} %</dd>
      </dl>
    </section>
  )
}
