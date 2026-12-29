import './EquatePlusFlow.css'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useEffect, useId, useRef, useState } from 'react'
import { enumName } from '../../api/restShape.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import {
  EquatePlusLayoutSchema,
  type Import,
  ImportFormat,
  PlanDateSourceSchema,
  type PlanImportDetails,
  type PlanVestDetails,
  PreviewEventStatusSchema,
  TaxPaid,
  VestBasis,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages, type MessageKey } from '../../i18n/messages.ts'
import { DateInput } from '../../ui/DateInputs.tsx'
import { messages } from './i18n.ts'
import {
  amt,
  eventKindName,
  forgetUpload,
  InvestService,
  investPreviewKeys,
  num,
  withUpload,
} from './queries.ts'

// EquatePlus «Allocations» downloads (§9.75): one vest, or one transfer out of the plan, without
// a date or an ISIN. The server matches a vest to a payslip vest and proposes its day; the owner
// checks the day (and how the tax was paid) before anything is booked.

export const eqpMessages = defineMessages({
  en: {
    'eqp.loading': 'Reading “{file}”…',
    'eqp.vestTitle': 'EquatePlus vest · “{file}”',
    'eqp.transferTitle': 'Transfer out of EquatePlus · “{file}”',
    'eqp.vestShares':
      '{shares} shares at {price} {ccy}, tax per the plan {tax} {ccy} ({grants} grants)',
    'eqp.match': 'Matches the payslip of {month}: value {value}.',
    'eqp.matchStc': 'Sold for tax per the payslip: {stc}.',
    'eqp.noMatch':
      'No vest on your payslips fits. Give the date, the ISIN and how the tax was paid.',
    'eqp.ambiguous': 'Several payslip vests fit — give the vest date.',
    'eqp.candidate': '{month}: {value} ({off} % off)',
    'eqp.date': 'Vest date',
    'eqp.transferDate': 'Transfer date',
    'eqp.source.given': 'yours',
    'eqp.source.plan': 'from the plan',
    'eqp.source.lots': 'from your lots of this vest',
    'eqp.source.pattern': 'like another vest — please check',
    'eqp.source.broker': 'from the IBKR transfer',
    'eqp.source.none': 'unknown — please give it',
    'eqp.isin': 'ISIN',
    'eqp.taxPaid': 'Tax',
    'eqp.taxPaid.sold': 'by selling shares (sell to cover)',
    'eqp.taxPaid.payroll': 'from the wage — every share stayed',
    'eqp.sold': 'Sold for the tax: {n} shares',
    'eqp.value': 'Value on the vest day: {value}, plan tax {tax}',
    'eqp.note.vest_value_differs':
      'The payslip values the shares more than 2 % differently from the plan: the cost is the payslip’s value.',
    'eqp.note.basis_plan_price':
      'No payslip found for this vest: the cost is the plan’s price, without a payslip (ECB rate of the vest day).',
    'eqp.note.vest_ambiguous':
      'Several payslips fit this vest — booked at the plan’s price, without a payslip.',
    'eqp.note.vest_date_moved': 'A vest booked earlier from another file moved to the plan’s date.',
    'eqp.note.vest_booked_elsewhere':
      'This payslip’s vest is booked already from another file with other shares — skipped.',
    'eqp.note.vest_not_booked': 'A vest without a date or ISIN was skipped.',
    'eqp.note.currency_assumed': 'The export names no currency — read as US dollars.',
    'eqp.note.no_rate': 'No ECB rate for the day of an order — it was skipped.',
    'eqp.basis': 'Cost basis: the payslip’s value, {value}.',
    'eqp.basisPlan': 'Cost basis: the plan’s price, without a payslip, {value}.',
    'eqp.saleEur': 'Sold for tax at the plan’s price: {value}.',
    'eqp.bookedFrom':
      'This vest is booked already from “{file}” ({date}, {shares} shares) — it cannot be booked twice.',
    'eqp.done.vestRow': '{date}: {shares} shares, cost {basis}',
    'eqp.done.vestPlan': ' (plan price, without a payslip)',
    'eqp.done.soldRow': ', {sold} sold for tax for {sale}',
    'eqp.done.moved': ', date moved from {from}',
    'eqp.done.transferRow': 'Transfer {date}: {shares} shares',
    'eqp.done.transferDup': ' — booked already',
    'eqp.done.skipped': '{date}: {shares} shares — not booked',
    'eqp.error.booked': 'this vest is booked already from “{file}”',
    'eqp.note.tax_differs':
      'The plan’s tax differs from the payslip’s sell to cover by more than 2 %.',
    'eqp.note.tax_from_payroll':
      'The payslip took the tax from the wage: no shares were sold for it, all stay in the plan.',
    'eqp.note.tax_paid_overridden': 'You chose how the tax was paid against the payslip.',
    'eqp.note.transfer_already_booked': 'This transfer is booked already (from the confirmation).',
    'eqp.note.transfer_not_received':
      'No IBKR transfer of these shares yet — it is linked after a sync.',
    'eqp.transferShares': '{shares} shares · {name}',
    'eqp.receiving':
      'Received in {account} on {date}: a move between your accounts; the lots come from the vests.',
    'eqp.duplicate': 'This transfer is booked already — nothing new.',
    'eqp.book': 'Book',
    'eqp.cancel': 'Cancel',
    'eqp.done.vest': 'Vest {date}: {shares} shares.',
    'eqp.done.sold': 'Sold for tax: {sold}.',
    'eqp.done.transfer': 'Transfer {date}: {shares} shares.',
    'eqp.done.linked': 'Linked to the IBKR transfer.',
  },
  lazy: import.meta.glob('./EquatePlusFlow.[a-z][a-z].ts', { import: 'default' }),
})

type EqpKey = MessageKey<typeof eqpMessages>

// isAllocations reports whether a CSV's first line is an EquatePlus «Allocations» header.
export function isAllocations(head: string): boolean {
  const first = (head.replace(/^﻿/, '').split(/\r?\n/)[0] ?? '').toLowerCase()
  return first.includes('"plan"') && first.includes('"instrument"') && first.includes('"quantity"')
}

// isUpcoming reports whether a CSV's first line is the plan's «Upcoming asset availability» header.
export function isUpcoming(head: string): boolean {
  const first = (head.replace(/^\uFEFF/, '').split(/\r?\n/)[0] ?? '').toLowerCase()
  return first.includes('available from') && first.includes('quantity')
}

// sniffCsv tells an «Allocations» download and the unvested schedule from other CSVs.
export async function sniffCsv(file: File): Promise<'allocations' | 'upcoming' | 'other'> {
  try {
    const head = await file.slice(0, 1024).text()
    if (isUpcoming(head)) return 'upcoming'
    return isAllocations(head) ? 'allocations' : 'other'
  } catch {
    return 'other'
  }
}

type TaxPaidName = 'sold' | 'payroll' | ''
const taxPaidName = (v: TaxPaid | undefined): TaxPaidName =>
  v === TaxPaid.SOLD ? 'sold' : v === TaxPaid.PAYROLL ? 'payroll' : ''

// The owner's choices as the import options (unset: the server's proposal).
function options(date: string, isin: string, taxPaid: TaxPaidName) {
  return {
    ...(date ? { date } : {}),
    ...(isin ? { isin } : {}),
    ...(taxPaid ? { taxPaid: taxPaid === 'sold' ? TaxPaid.SOLD : TaxPaid.PAYROLL } : {}),
  }
}

// The last day of the month before a payslip month (YYYY-MM): where vests usually fall.
function monthEndBefore(month: string): string {
  const [y, m] = month.split('-').map(Number)
  if (!y || !m) return ''
  const d = new Date(Date.UTC(y, m - 1, 0))
  return d.toISOString().slice(0, 10)
}

// One allocations download through preview → booking. onDone gets the import, or null.
export function EquatePlusFlow({
  file,
  onDone,
  onError,
}: {
  file: File
  onDone: (im: Import | null) => void
  onError: (err: unknown) => void
}) {
  const t = useT(eqpMessages)
  const ti = useT(messages)
  const { fmt } = useLocale()
  const client = useRpcClient(InvestService)
  const dateId = useId()
  const isinId = useId()
  const taxId = useId()
  // What the owner set; '' = the server's proposal.
  const [date, setDate] = useState('')
  const [isin, setIsin] = useState('')
  const [taxPaid, setTaxPaid] = useState<TaxPaidName>('')
  const preview = useQuery({
    queryKey: investPreviewKeys.eqp(file, date, isin, taxPaid),
    queryFn: async () => {
      const res = await withUpload(file, (uploadId) =>
        client.previewImport({
          uploadId,
          format: ImportFormat.EQUATEPLUS_CSV,
          options: options(date, isin, taxPaid),
        }),
      )
      if (res.preview.case !== 'equateplus') throw new Error('unexpected preview')
      return res.preview.value
    },
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
    placeholderData: (prev) => prev,
  })
  const commit = useMutation({
    mutationFn: async (p: { date: string; isin: string; taxPaid: TaxPaidName }) => {
      const res = await withUpload(file, (uploadId) =>
        client.commitImport({
          uploadId,
          format: ImportFormat.EQUATEPLUS_CSV,
          options: options(p.date, p.isin, p.taxPaid),
        }),
      )
      forgetUpload(file)
      if (!res.import) throw new Error('no import')
      return res.import
    },
    onSuccess: (im) => onDone(im),
    onError,
  })
  const reported = useRef(false)
  const failed = preview.isError ? preview.error : null
  useEffect(() => {
    if (failed && !reported.current) {
      reported.current = true
      onError(failed)
    }
  }, [failed, onError])
  if (failed) return null
  const p = preview.data
  if (!p) {
    return (
      <p className="muted xsmall" role="status">
        {t('eqp.loading', { file: file.name })}
      </p>
    )
  }
  const v = p.vest
  const tr = p.transfer
  // The day shown: the owner's, the server's, else the month end before the matched payslip month.
  const proposed = v?.date ?? tr?.date ?? (v?.match ? monthEndBefore(v.match.month) : '')
  const shownDate = date || proposed
  const shownIsin = isin || v?.isin || tr?.isin || ''
  const taxShown: TaxPaidName = taxPaid || taxPaidName(v?.taxPaid)
  const source = date
    ? 'given'
    : enumName(PlanDateSourceSchema, v?.dateSource ?? tr?.dateSource) || 'none'
  const duplicate = tr?.duplicate === true
  const canBook =
    !commit.isPending &&
    shownDate !== '' &&
    shownIsin !== '' &&
    !duplicate &&
    !v?.bookedFrom &&
    (tr !== undefined || taxShown !== '')
  const month = (m: string) => m.split('-').reverse().join('.')
  return (
    <section
      className="card"
      data-testid="eqp-preview"
      data-layout={enumName(EquatePlusLayoutSchema, p.layout)}
    >
      <h2>{t(v ? 'eqp.vestTitle' : 'eqp.transferTitle', { file: file.name })}</h2>
      {v && (
        <>
          <p className="small" data-testid="eqp-vest-shares">
            {t('eqp.vestShares', {
              shares: fmt.number(Number(v.shares), 0),
              price: fmt.amount(Number(v.price), 2),
              ccy: v.currency,
              tax: fmt.amount(num(v.taxWithheld), 2),
              grants: v.grants,
            })}
          </p>
          {v.match ? (
            <p className="small" data-testid="eqp-match">
              {t('eqp.match', {
                month: month(v.match.month),
                value: fmt.money(amt(v.match.valueEur)),
              })}
              {v.match.soldToCoverEur &&
                ` ${t('eqp.matchStc', { stc: fmt.money(amt(v.match.soldToCoverEur)) })}`}
            </p>
          ) : (
            <div className="notice" role="status" data-testid="eqp-nomatch">
              <span>{t(v.ambiguous ? 'eqp.ambiguous' : 'eqp.noMatch')}</span>
              {v.candidates.length > 0 && (
                <ul className="xsmall muted eqp-notes">
                  {v.candidates.map((c) => (
                    <li key={c.payslipId}>
                      {t('eqp.candidate', {
                        month: month(c.month),
                        value: fmt.money(amt(c.valueEur)),
                        off: fmt.number(Number(c.score) * 100, 1),
                      })}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
        </>
      )}
      {tr && (
        <>
          <p className="small" data-testid="eqp-transfer-shares">
            {t('eqp.transferShares', {
              shares: fmt.number(Number(tr.shares), 0),
              name: tr.name || tr.isin,
            })}
          </p>
          {tr.receivingLabel && tr.receivingDate && (
            <p className="small" data-testid="eqp-receiving">
              {t('eqp.receiving', {
                account: tr.receivingLabel,
                date: fmt.date(tr.receivingDate),
              })}
            </p>
          )}
          {duplicate && (
            <p className="small" data-testid="eqp-duplicate">
              {t('eqp.duplicate')}
            </p>
          )}
        </>
      )}
      <div className="eqp-fields">
        <label className="field" htmlFor={dateId}>
          {t(v ? 'eqp.date' : 'eqp.transferDate')}
          <DateInput
            id={dateId}
            className="fld"
            value={shownDate}
            data-testid="eqp-date"
            onChange={(e) => setDate(e.target.value)}
          />
          <span className="muted xsmall" data-testid="eqp-date-source">
            {t(`eqp.source.${source}` as EqpKey)}
          </span>
        </label>
        {(v ? !v.isin : !tr?.isin) && (
          <label className="field" htmlFor={isinId}>
            {t('eqp.isin')}
            <input
              id={isinId}
              className="fld"
              value={isin}
              maxLength={12}
              data-testid="eqp-isin"
              onChange={(e) => setIsin(e.target.value.trim().toUpperCase())}
            />
          </label>
        )}
        {v && (
          <label className="field" htmlFor={taxId}>
            {t('eqp.taxPaid')}
            <select
              id={taxId}
              className="fld"
              value={taxShown}
              data-testid="eqp-tax-paid"
              onChange={(e) => setTaxPaid(e.target.value as TaxPaidName)}
            >
              {!taxShown && <option value="">—</option>}
              <option value="sold">{t('eqp.taxPaid.sold')}</option>
              <option value="payroll">{t('eqp.taxPaid.payroll')}</option>
            </select>
          </label>
        )}
      </div>
      {v && v.taxPaid === TaxPaid.SOLD && Number(v.soldShares) > 0 && (
        <p className="small" data-testid="eqp-sold">
          {t('eqp.sold', { n: fmt.number(Number(v.soldShares), 0) })}
        </p>
      )}
      {v?.valueEur && v.taxEur && (
        <p className="muted xsmall">
          {t('eqp.value', { value: fmt.money(amt(v.valueEur)), tax: fmt.money(amt(v.taxEur)) })}
        </p>
      )}
      {v?.basisEur && (
        <p
          className="small"
          data-testid="eqp-basis"
          data-source={
            v.basisSource === VestBasis.PLAN
              ? 'plan'
              : v.basisSource === VestBasis.PAYSLIP
                ? 'payslip'
                : ''
          }
        >
          {t(v.basisSource === VestBasis.PLAN ? 'eqp.basisPlan' : 'eqp.basis', {
            value: fmt.money(amt(v.basisEur)),
          })}
          {v.taxPaid === TaxPaid.SOLD &&
            v.saleEur &&
            Number(v.soldShares) > 0 &&
            ` ${t('eqp.saleEur', { value: fmt.money(amt(v.saleEur)) })}`}
        </p>
      )}
      {v?.bookedFrom && (
        <div className="notice error" role="alert" data-testid="eqp-booked-from">
          {t('eqp.bookedFrom', {
            file: v.bookedFrom.filename,
            date: fmt.date(v.bookedFrom.date),
            shares: fmt.number(Number(v.bookedFrom.shares), 0),
          })}
        </div>
      )}
      {(v?.notes ?? []).map((n) => (
        <p key={n} className="muted xsmall" data-testid="eqp-note">
          {t(`eqp.note.${n}` as EqpKey)}
        </p>
      ))}
      {p.events.length > 0 && (
        <ul className="uploads">
          {p.events.map((e) => (
            <li
              key={e.index}
              className="row"
              data-testid="eqp-event"
              data-status={enumName(PreviewEventStatusSchema, e.status)}
            >
              <span className="grow eqp-file-name">
                {fmt.date(e.tradeDate)} · {ti(`event.${eventKindName(e.kind)}`)} ·{' '}
                {fmt.number(Number(e.quantity), 0)}
              </span>
              {num(e.amountEur) !== 0 && <span className="num">{fmt.money(amt(e.amountEur))}</span>}
            </li>
          ))}
        </ul>
      )}
      <div className="eqp-actions">
        <button
          type="button"
          className="btn pri"
          disabled={!canBook}
          data-testid="eqp-commit"
          onClick={() => commit.mutate({ date: shownDate, isin, taxPaid: taxShown })}
        >
          {t('eqp.book')}
        </button>
        <button
          type="button"
          className="btn"
          disabled={commit.isPending}
          onClick={() => onDone(null)}
        >
          {t('eqp.cancel')}
        </button>
      </div>
    </section>
  )
}

// PlanResult says what an EquatePlus allocations download, confirmation or «Completed
// transactions» export booked.
export function PlanResult({ plan }: { plan: PlanImportDetails }) {
  const t: TFunction<EqpKey> = useT(eqpMessages)
  const { fmt } = useLocale()
  const vestRow = (v: PlanVestDetails) => {
    if (!v.basisEur) {
      return t('eqp.done.skipped', {
        date: fmt.date(v.date),
        shares: fmt.number(Number(v.shares), 0),
      })
    }
    let text = t('eqp.done.vestRow', {
      date: fmt.date(v.date),
      shares: fmt.number(Number(v.shares), 0),
      basis: fmt.money(v.basisEur),
    })
    if (v.basis === VestBasis.PLAN) text += t('eqp.done.vestPlan')
    if (Number(v.soldShares) > 0 && v.saleEur)
      text += t('eqp.done.soldRow', {
        sold: fmt.number(Number(v.soldShares), 0),
        sale: fmt.money(v.saleEur),
      })
    if (v.movedFrom) text += t('eqp.done.moved', { from: fmt.date(v.movedFrom) })
    return text
  }
  return (
    <span data-testid="plan-result">
      {plan.vest &&
        t('eqp.done.vest', {
          date: fmt.date(plan.vest.date),
          shares: fmt.number(Number(plan.vest.shares), 0),
        })}
      {plan.vest &&
        Number(plan.vest.soldShares) > 0 &&
        ` ${t('eqp.done.sold', { sold: fmt.number(Number(plan.vest.soldShares), 0) })}`}
      {plan.vest?.basisEur &&
        ` ${t(plan.vest.basis === VestBasis.PLAN ? 'eqp.basisPlan' : 'eqp.basis', {
          value: fmt.money(plan.vest.basisEur),
        })}`}
      {plan.transfer &&
        t('eqp.done.transfer', {
          date: fmt.date(plan.transfer.date),
          shares: fmt.number(Number(plan.transfer.shares), 0),
        })}
      {plan.linked > 0 && ` ${t('eqp.done.linked')}`}
      {(plan.vests ?? []).map((v) => (
        <span
          key={`v-${v.reference ?? v.date}`}
          className="xsmall eqp-line"
          data-testid="plan-vest"
        >
          {vestRow(v)}
        </span>
      ))}
      {(plan.transfers ?? []).map((tr) => (
        <span
          key={`t-${tr.reference ?? tr.date}`}
          className="xsmall eqp-line"
          data-testid="plan-transfer"
        >
          {t('eqp.done.transferRow', {
            date: fmt.date(tr.date),
            shares: fmt.number(Number(tr.shares), 0),
          })}
          {tr.duplicate && t('eqp.done.transferDup')}
        </span>
      ))}
      {plan.notes.map((n) => (
        <span key={n} className="muted xsmall eqp-line">
          {t(`eqp.note.${n}` as EqpKey)}
        </span>
      ))}
    </span>
  )
}
