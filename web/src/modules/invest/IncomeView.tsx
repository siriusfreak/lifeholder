import './IncomeView.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMutation as useSteps } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useScope } from '../../app/scope.tsx'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import type {
  AccountIncome,
  GetCapitalIncomeResponse,
  Position,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { normalizeDecimalInput, normalizeMoneyInput } from '../../ui/kit/money.ts'
import { messages } from './i18n.ts'
import {
  amt,
  CATEGORY_LABEL,
  fundCategoryName,
  InvestService,
  lossPotName,
  num,
  percent,
  useInvalidateInvest,
  vpCheckName,
} from './queries.ts'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

// Capital income per account for a tax year (view "Доходы и налоги"): the Anlage KAP / KAP-INV
// figures, withheld tax, Freistellungsauftrag, Vorabpauschale details and what still needs input.
// The year comes from the page's picker (?year=).
export function IncomeView({ year }: { year: number }) {
  const t = useT(messages)
  const { scope } = useScope()
  const errorText = useDescribeError(messages)
  const report = useQuery(InvestService.method.getCapitalIncome, {
    scope: listScope[scope],
    year,
  })
  const positions = useQuery(InvestService.method.listPositions, { scope: listScope[scope] })

  return (
    <>
      <section className="card" data-testid="income-head">
        <div className="row iv-head">
          <strong data-testid="income-year">{t('income.yearTitle', { year })}</strong>
          <span className="grow muted small">{t('income.intro')}</span>
        </div>
      </section>
      {report.isPending ? (
        <div className="card empty" role="status">
          {t('income.loading')}
        </div>
      ) : report.isError ? (
        <div className="notice error" role="alert" data-testid="income-error">
          <span className="iv-banner-text">
            {t('income.error', { reason: errorText(report.error) })}
          </span>
          <button type="button" className="btn" onClick={() => void report.refetch()}>
            {t('retry')}
          </button>
        </div>
      ) : report.data.accounts.length === 0 ? (
        <div className="card empty" data-testid="income-empty">
          {t('income.empty')}
        </div>
      ) : (
        <>
          <AdviceCard t={t} report={report.data} />
          {report.data.accounts.map((a) => (
            <AccountCard
              key={a.account?.id}
              t={t}
              income={a}
              year={year}
              positions={positions.data?.items ?? []}
            />
          ))}
        </>
      )}
    </>
  )
}

function AccountCard({
  t,
  income: a,
  year,
  positions,
}: {
  t: T
  income: AccountIncome
  year: number
  positions: Position[]
}) {
  const { fmt } = useLocale()
  const invalidate = useInvalidateInvest()
  const errorText = useDescribeError(messages)
  const confirm = useMutation(InvestService.method.confirmTaxStatement, {
    onSettled: () => invalidate(),
  })
  const m = (v: Money | undefined) => fmt.money(amt(v))
  const account = a.account
  if (!account) return null
  const rows: [Key, string][] = [
    ['income.dividends', m(a.dividends)],
    ['income.interest', m(a.interest)],
    ['income.stockGains', m(a.stockGains)],
    ['income.stockLosses', m(a.stockLosses)],
    ['income.otherGains', m(a.otherGains)],
    ['income.otherLosses', m(a.otherLosses)],
    [
      'income.foreignTax',
      t('income.foreignTaxValue', {
        paid: m(a.foreignTaxPaid),
        credit: m(a.foreignTaxCreditable),
      }),
    ],
  ]
  if (account.domestic) {
    rows.push([
      'income.withheld',
      a.withheldSplit
        ? t('income.withheldSplit', {
            total: m(a.withheldTotal),
            kapest: m(a.withheldKapest),
            soli: m(a.withheldSoli),
            kist: m(a.withheldKist),
          })
        : m(a.withheldTotal),
    ])
    rows.push([
      'income.exemption',
      t(a.exemptionUsedEstimated ? 'income.exemptionEstimated' : 'income.exemptionValue', {
        used: m(a.exemptionUsed),
        order: m(a.exemptionOrder),
      }),
    ])
  }
  return (
    <section className="card" aria-labelledby={`inc-${account.id}`} data-testid="income-account">
      <h2 id={`inc-${account.id}`}>
        {account.label}{' '}
        <span className={`chip ${account.domestic ? 'gray' : 'amber'}`}>
          {account.domestic ? t('income.domestic') : t('income.foreign')}
        </span>{' '}
        {!account.isMine && <span className="chip gray">{t('owner.partner')}</span>}
      </h2>
      <dl className="iv-facts">
        {rows.map(([k, v]) => (
          <div className="kv" key={k}>
            <dt>{t(k)}</dt>
            <dd className="num">{v}</dd>
          </div>
        ))}
      </dl>
      {a.funds.length > 0 && (
        <div className="tblwrap iv-block">
          <table className="table" data-testid="income-funds">
            <caption className="muted small iv-caption">
              {account.domestic ? t('income.fundsDomestic') : 'Anlage KAP-INV'}
            </caption>
            <thead>
              <tr>
                <th>{t('income.category')}</th>
                <th className="r">{t('income.distributions')}</th>
                <th className="r">Vorabpauschale</th>
                <th className="r">{t('income.sales')}</th>
                <th className="r">{t('income.taxable')}</th>
              </tr>
            </thead>
            <tbody>
              {a.funds.map((f) => (
                <tr key={f.category}>
                  <td>
                    {CATEGORY_LABEL[fundCategoryName(f.category) ?? 'sonstiger_fonds']}{' '}
                    <span className="muted">{percent(f.teilfreistellung)}</span>
                  </td>
                  <td className="r num">{m(f.distributions)}</td>
                  <td className="r num">{m(f.vorabpauschale)}</td>
                  <td className="r num">{m(f.saleResult)}</td>
                  <td className="r num">{m(f.taxableAfterExemption)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {a.vorabpauschale.length > 0 && (
        <ul className="muted small iv-list" data-testid="income-vp">
          {a.vorabpauschale.map((v) => (
            <li key={v.isin}>
              {t('income.vpLine', {
                name: v.name || v.isin,
                forYear: v.forYear,
                basis: percent(v.basiszins),
                start: fmt.money(v.priceStart),
                end: fmt.money(v.priceEnd),
                units: fmt.number(Number(v.units), 3),
                amount: m(v.amount),
              })}
            </li>
          ))}
        </ul>
      )}
      <ReclaimList t={t} income={a} />
      <VPCheckList t={t} income={a} />
      {a.statement && (
        <div className="notice iv-block" data-testid="income-statement">
          <span className="iv-banner-text">
            {t('income.statement', {
              income: m(a.statement.capitalIncome),
              losses: m(a.statement.stockLosses),
              used: m(a.statement.exemptionUsed),
            })}
          </span>
          {a.statement.confirmed ? (
            <span className="chip teal">{t('income.statementConfirmed')}</span>
          ) : account.isMine ? (
            <button
              type="button"
              className="btn"
              disabled={confirm.isPending}
              data-testid="income-statement-confirm"
              onClick={() => a.statement && confirm.mutate({ id: a.statement.id })}
            >
              {t('income.statementConfirm')}
            </button>
          ) : null}
        </div>
      )}
      {confirm.isError && (
        <div className="notice error" role="alert">
          {errorText(confirm.error)}
        </div>
      )}
      {a.warnings.length > 0 && (
        <ul className="small iv-list" data-testid="income-warnings">
          {a.warnings.map((w) => (
            <Warning key={w} t={t} code={w} positions={positions} canEdit={account.isMine} />
          ))}
        </ul>
      )}
      {account.domestic && account.isMine && (
        <ExemptionForm
          t={t}
          accountId={account.id}
          year={year}
          current={amt(a.exemptionOrder)}
          joint={a.exemptionJoint}
        />
      )}
    </section>
  )
}

function Warning({
  t,
  code,
  positions,
  canEdit,
}: {
  t: T
  code: string
  positions: Position[]
  canEdit: boolean
}) {
  const [kind, isinOrYear, year] = code.split(':')
  const inst = positions.find(
    (p) => p.instrument?.isin === isinOrYear && p.instrument?.isMine,
  )?.instrument
  // Warnings name the security the way the rest of the page does, with the ISIN after the name.
  const name = positions.find((p) => p.instrument?.isin === isinOrYear && p.instrument?.name)
    ?.instrument?.name
  const isin = name ? `${name} (${isinOrYear})` : (isinOrYear ?? '')
  switch (kind) {
    case 'missing_price':
      return (
        <li>
          {t('warn.missing_price', { isin, year: year ?? '' })}
          {canEdit && inst && year && (
            <PriceForm t={t} instrumentId={inst.id} year={Number(year)} />
          )}
        </li>
      )
    case 'unclassified_fund':
      return <li>{t('warn.unclassified_fund', { isin })}</li>
    case 'oversold':
      return <li>{t('warn.oversold', { isin })}</li>
    case 'missing_cost':
      return <li data-testid="warn-missing-cost">{t('warn.missing_cost', { isin })}</li>
    case 'altbestand':
      return <li data-testid="warn-altbestand">{t('warn.altbestand', { isin })}</li>
    case 'fund_pre2018':
      return <li data-testid="warn-fund-pre2018">{t('warn.fund_pre2018', { isin })}</li>
    case 'lots_reduced':
      return <li>{t('warn.lots_reduced', { isin })}</li>
    case 'incomplete_cost':
      return <li>{t('warn.incomplete_cost', { isin })}</li>
    case 'corporate_action':
      return <li>{t('warn.corporate_action', { isin })}</li>
    case 'missing_basiszins':
      return <li>{t('warn.missing_basiszins', { year: isinOrYear ?? '' })}</li>
    case 'wht_reclaim':
      return <li>{t('warn.wht_reclaim', { isin })}</li>
    case 'vp_mismatch':
      return <li>{t('warn.vp_mismatch', { isin, year: year ?? '' })}</li>
    case 'vp_not_reported':
      return <li>{t('warn.vp_not_reported', { isin, year: year ?? '' })}</li>
    case 'verlustbescheinigung':
      return <li>{t('warn.verlustbescheinigung', { year: isinOrYear ?? '' })}</li>
    case 'fsa_over_allowance':
      return <li>{t('warn.fsa_over_allowance')}</li>
  }
  return <li>{code}</li>
}

const DECIMAL = /^\d+([.,]\d+)?$/

// Year-start (31.12. of the year before) and year-end prices for the Vorabpauschale.
function PriceForm({ t, instrumentId, year }: { t: T; instrumentId: string; year: number }) {
  const invalidate = useInvalidateInvest()
  const errorText = useDescribeError(messages)
  const [date, setDate] = useState(`${year}-12-31`)
  const [price, setPrice] = useState('')
  const save = useMutation(InvestService.method.setInstrumentPrice, {
    onSuccess: () => setPrice(''),
    onSettled: () => invalidate(),
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (DECIMAL.test(price.trim()))
      save.mutate({ id: instrumentId, date, priceEur: normalizeDecimalInput(price) })
  }
  return (
    <form className="row iv-inline-form" onSubmit={submit} data-testid="price-form">
      <select
        className="fld"
        aria-label={t('price.date')}
        value={date}
        onChange={(e) => setDate(e.target.value)}
      >
        <option value={`${year - 1}-12-31`}>
          {t('price.start', { date: `31.12.${year - 1}` })}
        </option>
        <option value={`${year}-12-31`}>{t('price.end', { date: `31.12.${year}` })}</option>
      </select>
      <input
        className="fld iv-amount-field"
        inputMode="decimal"
        aria-label={t('price.value')}
        placeholder={t('price.value')}
        value={price}
        onChange={(e) => setPrice(e.target.value)}
      />
      <button
        type="submit"
        className="btn"
        disabled={save.isPending || !DECIMAL.test(price.trim())}
      >
        {t('price.save')}
      </button>
      {save.isError && <span className="muted xsmall">{errorText(save.error)}</span>}
    </form>
  )
}

function ExemptionForm({
  t,
  accountId,
  year,
  current,
  joint,
}: {
  t: T
  accountId: string
  year: number
  current: string
  joint: boolean
}) {
  const invalidate = useInvalidateInvest()
  const errorText = useDescribeError(messages)
  const amountId = useId()
  const [amount, setAmount] = useState(Number(current) > 0 ? current : '')
  const [isJoint, setJoint] = useState(joint)
  const save = useMutation(InvestService.method.setExemptionOrder, {
    onSettled: () => invalidate(),
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (DECIMAL.test(amount.trim()))
      save.mutate({ accountId, year, amount: normalizeMoneyInput(amount), joint: isJoint })
  }
  return (
    <form className="row iv-inline-form" onSubmit={submit} data-testid="exemption-form">
      <label className="field" htmlFor={amountId}>
        {t('exemption.label', { year })}
        <input
          id={amountId}
          className="fld iv-amount-field"
          inputMode="decimal"
          value={amount}
          onChange={(e) => setAmount(e.target.value)}
        />
      </label>
      <label className="small">
        <input type="checkbox" checked={isJoint} onChange={(e) => setJoint(e.target.checked)} />{' '}
        {t('exemption.joint')}
      </label>
      <button
        type="submit"
        className="btn"
        disabled={save.isPending || !DECIMAL.test(amount.trim())}
      >
        {t('exemption.save')}
      </button>
      {save.isError && (
        <span className="notice error" role="alert">
          {errorText(save.error)}
        </span>
      )}
      {save.isSuccess && <span className="chip teal">{t('exemption.saved')}</span>}
    </form>
  )
}

// Foreign tax above the treaty rate, refundable from the source country (T20).
function ReclaimList({ t, income: a }: { t: T; income: AccountIncome }) {
  const { fmt } = useLocale()
  const rs = a.withholdingReclaims ?? []
  if (rs.length === 0) return null
  return (
    <div data-testid="income-wht" className="iv-block">
      <b className="small">{t('wht.title')}</b>
      <ul className="small iv-checks">
        {rs.map((r) => {
          const vars = {
            name: r.name || r.isin,
            rate: percent(r.rate),
            treaty: percent(r.treatyRate),
            amount: fmt.money(amt(r.reclaimable)),
          }
          return (
            <li key={r.isin}>
              {r.form
                ? t('wht.line', {
                    ...vars,
                    form: r.form,
                    authority: r.authority,
                    deadline: r.deadline ? t('wht.deadline', { date: fmt.date(r.deadline) }) : '',
                  })
                : t('wht.noForm', vars)}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

// Vorabpauschale per fund: checked against a domestic broker, forecast for the running year (T19).
// A foreign broker's computed figures are already listed above (income.vpLine).
function VPCheckList({ t, income: a }: { t: T; income: AccountIncome }) {
  const { fmt } = useLocale()
  const cs = a.vpChecks.filter((c) => vpCheckName(c.status) !== 'self_declare')
  if (cs.length === 0) return null
  return (
    <div data-testid="income-vp-checks" className="iv-block">
      <b className="small">{t('vp.title')}</b>
      <ul className="small iv-checks">
        {cs.map((c) => (
          <li
            key={`${c.isin}-${c.forYear}-${c.status}`}
            className={
              vpCheckName(c.status) === 'mismatch' || vpCheckName(c.status) === 'not_reported'
                ? undefined
                : 'muted'
            }
          >
            {t(
              `vp.${vpCheckName(c.status) as Exclude<ReturnType<typeof vpCheckName>, 'self_declare'>}`,
              {
                name: c.name || c.isin,
                year: c.forYear,
                amount: fmt.money(amt(c.computed)),
                reported: c.reported ? fmt.money(amt(c.reported)) : '—',
                basis: percent(c.basiszins),
                taxable: fmt.money(amt(c.taxable)),
                tax: fmt.money(amt(c.tax)),
              },
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}

// Cross-account advice: Verlustbescheinigung (T21) and the Freistellungsauftrag split (T22).
function AdviceCard({ t, report }: { t: T; report: GetCapitalIncomeResponse }) {
  const { fmt } = useLocale()
  const losses = report.lossCertificates
  const plan = report.exemption ?? null
  if (losses.length === 0 && !plan) return null
  return (
    <section className="card" aria-labelledby="inc-advice" data-testid="income-advice">
      {losses.length > 0 && (
        <>
          <h2 id="inc-advice">{t('loss.title')}</h2>
          <ul className="small iv-list" data-testid="income-loss">
            {losses.map((h) => {
              const vars = {
                label: h.label,
                pot: t(`loss.pot.${lossPotName(h.pot)}`),
                loss: fmt.money(amt(h.loss)),
                offset: fmt.money(amt(h.offsettable)),
                effect: fmt.money(amt(h.taxEffect)),
                deadline: fmt.date(h.deadline),
              }
              return (
                <li
                  key={`${h.accountId}-${h.pot}`}
                  className={h.deadlinePassed ? 'muted' : undefined}
                >
                  {t(h.deadlinePassed ? 'loss.passed' : 'loss.line', vars)}
                </li>
              )
            })}
          </ul>
        </>
      )}
      {plan && <ExemptionPlanView t={t} plan={plan} titled={losses.length === 0} />}
    </section>
  )
}

function ExemptionPlanView({
  t,
  plan,
  titled,
}: {
  t: T
  plan: NonNullable<GetCapitalIncomeResponse['exemption']>
  titled: boolean
}) {
  const { fmt } = useLocale()
  const invalidate = useInvalidateInvest()
  const setOrder = useMutation(InvestService.method.setExemptionOrder)
  const errorText = useDescribeError(messages)
  const mine = plan.accounts.filter((a) => a.isMine && amt(a.suggested) !== amt(a.current))
  // Only the caller's orders change; the other member's stay as filed. When their part of the
  // suggestion is not applied, the total must still fit the allowance.
  const afterApply = plan.accounts.reduce(
    (sum, a) => sum + num(a.isMine ? a.suggested : a.current),
    0,
  )
  const othersPending = plan.accounts.some((a) => !a.isMine && amt(a.suggested) !== amt(a.current))
  const fits = afterApply <= num(plan.allowance) + 0.005
  const [confirming, setConfirming] = useState(false)
  const apply = useSteps({
    mutationFn: async () => {
      // Each order keeps its joint flag: the suggestion is about amounts only.
      for (const a of mine)
        await setOrder.mutateAsync({
          accountId: a.accountId,
          year: plan.year,
          amount: amt(a.suggested),
          joint: a.joint,
        })
    },
    onSettled: () => {
      setConfirming(false)
      return invalidate()
    },
  })
  const title = t('fsa.title', {
    allowance: fmt.money(amt(plan.allowance)),
    who: t(plan.joint ? 'fsa.couple' : 'fsa.single'),
  })
  return (
    <div data-testid="income-fsa" className={titled ? undefined : 'iv-block'}>
      {titled ? <h2 id="inc-advice">{title}</h2> : <b className="small">{title}</b>}
      {plan.overAllowance && (
        <p className="small iv-fsa-line">
          {t('fsa.over', {
            ordered: fmt.money(amt(plan.ordered)),
            allowance: fmt.money(amt(plan.allowance)),
          })}
        </p>
      )}
      {num(plan.taxOnUnused) > 0 && (
        <p className="small iv-fsa-line">
          {t('fsa.unused', { tax: fmt.money(amt(plan.taxOnUnused)) })}
        </p>
      )}
      {!plan.needsChange && <p className="muted small iv-fsa-line">{t('fsa.ok')}</p>}
      <div className="tblwrap">
        <table className="table">
          <thead>
            <tr>
              <th>{t('fsa.account')}</th>
              <th className="r">{t('fsa.current')}</th>
              <th className="r">{t('fsa.expected')}</th>
              <th className="r">{t('fsa.suggested')}</th>
            </tr>
          </thead>
          <tbody>
            {plan.accounts.map((a) => (
              <tr key={a.accountId}>
                <td>
                  {a.label} {!a.isMine && <span className="chip gray">{t('owner.partner')}</span>}
                </td>
                <td className="r num">{fmt.money(amt(a.current))}</td>
                <td className="r num">{fmt.money(amt(a.expected))}</td>
                <td className="r num">
                  <b>{fmt.money(amt(a.suggested))}</b>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="muted xsmall iv-fsa-line">{t('fsa.visibleOnly')}</p>
      {plan.needsChange && mine.length > 0 && !plan.applicable && (
        <p className="muted small iv-fsa-line" data-testid="fsa-past">
          {t('fsa.past', { year: plan.year })}
        </p>
      )}
      {plan.needsChange && mine.length > 0 && plan.applicable && !fits && (
        <p className="small iv-fsa-line" data-testid="fsa-blocked">
          {t('fsa.othersFirst', {
            total: fmt.money(afterApply.toFixed(2)),
            allowance: fmt.money(amt(plan.allowance)),
          })}
        </p>
      )}
      {plan.needsChange && mine.length > 0 && plan.applicable && fits && (
        <div className="row iv-fsa-actions">
          {confirming ? (
            <>
              <span className="small">
                {t(othersPending ? 'fsa.confirmOthers' : 'fsa.confirm', { year: plan.year })}
              </span>
              <button
                type="button"
                className="btn"
                data-testid="fsa-confirm"
                disabled={apply.isPending}
                onClick={() => apply.mutate()}
              >
                {t('fsa.confirmYes')}
              </button>
              <button type="button" className="btn ghost" onClick={() => setConfirming(false)}>
                {t('fsa.cancel')}
              </button>
            </>
          ) : (
            <button
              type="button"
              className="btn"
              data-testid="fsa-apply"
              onClick={() => setConfirming(true)}
            >
              {t('fsa.apply')}
            </button>
          )}
          {apply.isSuccess && <span className="chip teal">{t('fsa.applied')}</span>}
          {apply.isError && (
            <span className="notice error" role="alert">
              {errorText(apply.error)}
            </span>
          )}
        </div>
      )}
    </div>
  )
}
