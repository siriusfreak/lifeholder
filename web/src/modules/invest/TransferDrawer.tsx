import type { MessageInitShape } from '@bufbuild/protobuf'
import { skipToken, useQuery } from '@connectrpc/connect-query'
import { useMutation } from '@tanstack/react-query'
import { type FormEvent, useEffect, useId, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import {
  EventKind,
  type LotInputSchema,
  type LotSuggestion,
  type Transfer,
  type TransferLot,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { DateInput } from '../../ui/DateInputs.tsx'
import { Drawer } from '../../ui/Drawer.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import { messages } from './i18n.ts'
import {
  amt,
  formatQty,
  InvestService,
  normDecimal,
  num,
  parseQty,
  quantityDigits,
  useInvalidateInvest,
} from './queries.ts'

// An acquisition lot as the request takes it.
export type LotInput = MessageInitShape<typeof LotInputSchema>

import './invest.css'

// What the drawer works on: the purchases behind an existing incoming transfer, or a new transfer
// entered by hand.
export type TransferTarget = { kind: 'edit'; eventId: string } | { kind: 'new' }

type Mode = 'price' | 'total' | 'unknown'

export interface LotDraft {
  key: number
  acquiredOn: string
  quantity: string
  mode: Mode
  amount: string
  currency: string
  fxMode: 'rate' | 'eur'
  fx: string
  costEur: string
  fees: string
  note: string
  // The payslip whose RSU/ESPP value is the lot's cost ('' = entered otherwise).
  payslipId: string
  inferred: boolean
  // RSU: the geldwerter Vorteil of the whole vest (sell-to-cover shares included) and the number
  // of shares vested; price per share = value ÷ vested ('' = not from a payslip).
  vestValue: string
  vested: string
  // ESPP: the payslip's benefit is only the discount; the owner enters the market price.
  purchase: boolean
  // RSU with a «Sell to Cover» line: the value of the delivered shares (vest value − sell-to-cover)
  // and the number of shares the vest delivered; price per share = delivered ÷ deliveredShares, so a
  // lot holding only part of them costs only its part ('' = not known).
  delivered: string
  deliveredShares: string
  soldToCover: string
  // Shares of this vest the owner's other transfers already hold ('' = none).
  taken: string
}

let nextKey = 1

export function emptyLot(over: Partial<LotDraft> = {}): LotDraft {
  return {
    key: nextKey++,
    acquiredOn: '',
    quantity: '',
    mode: 'price',
    amount: '',
    currency: 'EUR',
    fxMode: 'rate',
    fx: '',
    costEur: '',
    fees: '',
    note: '',
    payslipId: '',
    inferred: false,
    vestValue: '',
    vested: '',
    purchase: false,
    delivered: '',
    deliveredShares: '',
    soldToCover: '',
    taken: '',
    ...over,
  }
}

function draftOf(l: TransferLot): LotDraft {
  const mode: Mode = !l.costKnown ? 'unknown' : l.price ? 'price' : 'total'
  return emptyLot({
    acquiredOn: l.acquiredOn,
    quantity: l.quantity,
    mode,
    amount: (mode === 'price' ? l.price : l.total) ?? '',
    currency: l.currency,
    fx: l.currency === 'EUR' ? '' : l.fxRate,
    fees: num(l.fees) === 0 ? '' : amt(l.fees),
    note: l.note,
    payslipId: l.sourcePayslipId ?? '',
  })
}

// A payslip suggestion as a lot, priced per share: the geldwerter Vorteil covers every vested
// share, also those sold at vest to pay the tax (sell-to-cover), while only the rest reach the
// broker. The cost of a delivered share is the market value at vest, so the lot takes that price
// (value ÷ vested shares) and the owner enters the delivered quantity. For an ESPP purchase the
// benefit is only the discount: the price is the market price at purchase.
//
// When the payslip prints the «Sell to Cover» credit, the delivered shares' value is known (vest
// value − sell-to-cover). It is priced per delivered share too (delivered ÷ shares delivered), never
// taken as the lot's total: a transfer may hold only part of the delivery. The shares delivered are
// the server's estimate (or the transferred quantity for a single vest); without one the owner
// enters them, and the lot stays incomplete until then. Shares another transfer already took from
// the vest are left out of the quantity.
export function draftOfSuggestion(s: LotSuggestion): LotDraft {
  const taken = s.takenElsewhere ?? ''
  if (!s.purchase && s.deliveredEur) {
    const delivered = amt(s.deliveredEur)
    const shares = s.quantity ?? ''
    return emptyLot({
      acquiredOn: s.acquiredOn,
      quantity: shares ? remainder(shares, taken) : '',
      mode: 'price',
      amount: shares ? vestPrice(delivered, shares) : '',
      currency: 'EUR',
      note: s.note,
      payslipId: s.payslipId,
      inferred: s.inferred,
      delivered,
      deliveredShares: shares,
      soldToCover: s.soldToCover ? amt(s.soldToCover) : '',
      taken,
    })
  }
  const vested = !s.purchase && s.quantity ? s.quantity : ''
  return emptyLot({
    acquiredOn: s.acquiredOn,
    quantity: vested,
    mode: 'price',
    amount: s.purchase ? (s.priceEur ?? '') : vested ? vestPrice(amt(s.costEur), vested) : '',
    currency: 'EUR',
    note: s.note,
    payslipId: s.payslipId,
    inferred: s.inferred,
    vestValue: s.purchase ? '' : amt(s.costEur),
    vested,
    purchase: s.purchase,
    taken,
  })
}

// remainder is shares − taken ('' when nothing is left or a figure does not read).
function remainder(shares: string, taken: string): string {
  const q = parseQty(shares)
  if (q === null) return ''
  if (!taken) return formatQty(q)
  const t = parseQty(taken)
  if (t === null || q - t <= 0n) return ''
  return formatQty(q - t)
}

// vestPrice is the market value per share at vest: value ÷ vested shares ('' when not computable).
export function vestPrice(value: string, vested: string): string {
  const v = Number(normDecimal(value, 2))
  const q = parseQty(vested)
  if (!v || q === null || q <= 0n) return ''
  const n = Number(formatQty(q))
  if (!(n > 0)) return ''
  return (v / n).toFixed(8).replace(/\.?0+$/, '')
}

// mergeSuggestions adds payslip lots to the drafts: empty drafts give way, lots already taken from
// a payslip are not added twice, and what the owner entered stays. Vests another transfer already
// took from are only added when asked for (all: true), from the list under the result.
export function mergeSuggestions(
  drafts: LotDraft[],
  sugg: LotSuggestion[],
  all = false,
): LotDraft[] {
  const kept = drafts.filter((d) => d.acquiredOn || d.quantity || d.amount || d.payslipId)
  const have = new Set(kept.map((d) => d.payslipId).filter(Boolean))
  return [
    ...kept,
    ...sugg
      .filter((s) => !have.has(s.payslipId) && (all || !s.takenElsewhere))
      .map(draftOfSuggestion),
  ]
}

const today = () => todayLocalIso()

// toInput checks one draft against the transfer date; null when it is not complete or not valid.
export function toInput(d: LotDraft, receivedOn: string): LotInput | null {
  const q = parseQty(d.quantity)
  if (!d.acquiredOn || d.acquiredOn > today() || (receivedOn && d.acquiredOn > receivedOn))
    return null
  if (q === null || q <= 0n) return null
  const base: LotInput = { acquiredOn: d.acquiredOn, quantity: formatQty(q) }
  if (d.note.trim()) base.note = d.note.trim()
  if (d.payslipId) base.payslipId = d.payslipId
  if (d.mode === 'unknown') return { ...base, unknownCost: true }
  const amount = normDecimal(d.amount, d.mode === 'price' ? 8 : 2)
  if (amount === null || Number(amount) <= 0) return null
  const out: LotInput = { ...base, currency: d.currency }
  if (d.mode === 'price') out.price = amount
  else out.total = amount
  if (d.fees.trim()) {
    const fees = normDecimal(d.fees, 2)
    if (fees === null) return null
    out.fees = fees
  }
  if (d.currency !== 'EUR') {
    if (d.fxMode === 'rate') {
      const fx = normDecimal(d.fx, 10)
      if (fx === null || Number(fx) <= 0) return null
      out.fxRate = fx
    } else {
      const eur = normDecimal(d.costEur, 2)
      if (eur === null || Number(eur) <= 0) return null
      out.costEur = eur
    }
  }
  return out
}

// The lot's cost in EUR for the preview (display only: the server computes the stored value).
function previewEur(i: LotInput | null): number | null {
  if (!i || i.unknownCost) return null
  if (i.costEur) return Number(i.costEur)
  const gross = i.price ? Number(i.price) * Number(i.quantity) : Number(i.total)
  const native = gross + Number(i.fees ?? 0)
  return i.currency === 'EUR' ? native : native * Number(i.fxRate)
}

const ISIN = /^[A-Z]{2}[A-Z0-9]{9}[0-9]$/

export function TransferDrawer({
  target,
  onClose,
}: {
  target: TransferTarget | null
  onClose: () => void
}) {
  const t = useT(messages)
  const titleId = useId()
  const editId = target?.kind === 'edit' ? target.eventId : null
  const existing = useQuery(
    InvestService.method.getTransfer,
    editId !== null ? { id: editId } : skipToken,
  )
  const errorText = useDescribeError(messages)
  const isNew = target?.kind === 'new'
  return (
    <Drawer
      open={target !== null}
      onClose={onClose}
      labelledBy={titleId}
      width={480}
      mode="overlay"
      testId="transfer-drawer"
      closeTestId="transfer-close"
      header={<h2 id={titleId}>{t(isNew ? 'transfer.newTitle' : 'transfer.title')}</h2>}
    >
      {isNew ? (
        <TransferForm key="new" transfer={null} onDone={onClose} />
      ) : existing.isPending || !existing.data?.transfer ? (
        <p className="muted small" role="status">
          {t('transfer.loading')}
        </p>
      ) : existing.isError ? (
        <div className="notice error" role="alert">
          {t('transfer.loadFailed', { reason: errorText(existing.error) })}
        </div>
      ) : (
        <TransferForm
          key={existing.data.transfer.event?.id}
          transfer={existing.data.transfer}
          onDone={onClose}
        />
      )}
    </Drawer>
  )
}

function TransferForm({ transfer, onDone }: { transfer: Transfer | null; onDone: () => void }) {
  const t = useT(messages)
  const formId = useId()
  const { fmt } = useLocale()
  const client = useRpcClient(InvestService)
  const invalidate = useInvalidateInvest()
  const errorText = useDescribeError(messages)
  const accountsQ = useQuery(
    InvestService.method.listBrokerAccounts,
    transfer === null ? { scope: listScope.mine } : skipToken,
  )
  const accounts = { data: accountsQ.data?.items }
  const ev = transfer?.event
  const editable = transfer === null || transfer.editable
  const manual = transfer === null || transfer.manual
  const currencies = transfer?.currencies ?? ['EUR', 'USD']
  const [lots, setLots] = useState<LotDraft[]>(() =>
    transfer && transfer.lots.length > 0 ? transfer.lots.map(draftOf) : [emptyLot()],
  )
  const [accountId, setAccountId] = useState('')
  const [isin, setIsin] = useState('')
  const [name, setName] = useState('')
  const [from, setFrom] = useState('')
  const [receivedOn, setReceivedOn] = useState(ev?.tradeDate ?? today())
  const [confirming, setConfirming] = useState(false)
  const [touched, setTouched] = useState(false)
  useEffect(() => {
    const first = accounts.data?.[0]
    if (!accountId && first) setAccountId(first.id)
  }, [accounts.data, accountId])

  const limit = ev?.tradeDate ?? receivedOn
  const inputs = lots.map((l) => toInput(l, limit))
  const sum = lots.reduce((acc, l) => acc + (parseQty(l.quantity) ?? 0n), 0n)
  const total = ev?.quantity ? parseQty(ev.quantity) : null
  const sumOk = manual || (total !== null && sum === total)
  const isinNorm = isin.trim().toUpperCase()
  const headOk = transfer !== null || (accountId !== '' && ISIN.test(isinNorm) && receivedOn !== '')
  const allValid = inputs.every((i) => i !== null)
  const canSave = editable && headOk && allValid && sumOk && lots.length > 0

  const done = () => {
    void invalidate()
    onDone()
  }
  const save = useMutation({
    mutationFn: async () => {
      const body = inputs.filter((i): i is LotInput => i !== null)
      if (transfer) {
        await client.setTransferLots({ id: transfer.event?.id ?? '', lots: body })
        return
      }
      await client.createTransfer({
        accountId,
        isin: isinNorm,
        receivedOn,
        lots: body,
        ...(name.trim() ? { name: name.trim() } : {}),
        ...(from.trim() ? { from: from.trim() } : {}),
      })
    },
    onSuccess: done,
  })
  const remove = useMutation({
    mutationFn: () => client.deleteTransferLots({ id: transfer?.event?.id ?? '' }),
    onSuccess: done,
  })
  // RSU/ESPP: lots from the owner's payslips join the drafts; the owner reviews and saves.
  const suggest = useMutation({
    mutationFn: () => client.suggestTransferLots({ id: transfer?.event?.id ?? '' }),
    onSuccess: (r) => {
      if (r.lots.length > 0) setLots((ls) => mergeSuggestions(ls, r.lots))
    },
  })
  const canSuggest = transfer !== null && editable && !transfer.internal
  // A transfer out of a share plan whose lots the owner entered: those win over the vests' lots
  // until the owner removes them (the server allows it for a plan transfer only).
  const planOwn =
    transfer?.internal === true &&
    transfer.fromPlan === true &&
    transfer.lots.some((l) => !l.inherited)

  function update(key: number, patch: Partial<LotDraft>) {
    setLots((ls) => ls.map((l) => (l.key === key ? { ...l, ...patch } : l)))
  }
  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (canSave) save.mutate()
  }

  const firstBad = inputs.indexOf(null)
  const diff = total !== null ? total - sum : 0n
  const qtyText = (v: bigint) => {
    const s = formatQty(v)
    return fmt.number(Number(s), quantityDigits(s))
  }

  return (
    <form className="tr-form" onSubmit={submit} data-testid="transfer-form" noValidate>
      {ev ? (
        <div>
          <b>{ev.instrument?.name || ev.instrument?.isin}</b>
          <div className="muted num xsmall">{ev.instrument?.isin}</div>
          <div className="small" data-testid="transfer-received">
            {t('transfer.received', {
              date: fmt.date(ev.tradeDate),
              qty: qtyText(total ?? 0n),
            })}
          </div>
        </div>
      ) : (
        <>
          {accounts.data && accounts.data.length === 0 ? (
            <div className="notice" role="status">
              {t('transfer.noAccounts')}
            </div>
          ) : (
            <label>
              <span>{t('transfer.account')}</span>
              <select
                className="fld"
                value={accountId}
                data-testid="transfer-account"
                onChange={(e) => setAccountId(e.target.value)}
              >
                {(accounts.data ?? []).map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.label}
                  </option>
                ))}
              </select>
            </label>
          )}
          <div className="tr-grid">
            <label>
              <span>{t('transfer.isin')}</span>
              <input
                className="fld num"
                value={isin}
                maxLength={12}
                autoCapitalize="characters"
                data-testid="transfer-isin"
                aria-invalid={isin !== '' && !ISIN.test(isinNorm)}
                onChange={(e) => setIsin(e.target.value)}
              />
              {isin !== '' && !ISIN.test(isinNorm) && (
                <span className="muted xsmall">{t('transfer.isinBad')}</span>
              )}
            </label>
            <label htmlFor={`${formId}-received`}>
              <span>{t('transfer.receivedOn')}</span>
              <DateInput
                id={`${formId}-received`}
                className="fld"
                value={receivedOn}
                max={today()}
                data-testid="transfer-received-on"
                onChange={(e) => setReceivedOn(e.target.value)}
              />
            </label>
            <label>
              <span>{t('transfer.name')}</span>
              <input
                className="fld"
                value={name}
                maxLength={200}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <label>
              <span>{t('transfer.from')}</span>
              <input
                className="fld"
                value={from}
                maxLength={80}
                data-testid="transfer-from"
                onChange={(e) => setFrom(e.target.value)}
              />
            </label>
          </div>
        </>
      )}

      {transfer?.internal && ev?.internalTransfer ? (
        <div className="notice" role="status" data-testid="transfer-internal">
          <span className="tr-row-text">
            {t(
              ev.kind === EventKind.TRANSFER_OUT ? 'transfer.internalTo' : 'transfer.internalFrom',
              {
                label: ev.internalTransfer.counterpartLabel,
              },
            )}{' '}
            {planOwn ? t('transfer.planOwn') : t('transfer.internalHint')}
          </span>
        </div>
      ) : (
        <p className="muted small tr-note">{t('transfer.intro')}</p>
      )}
      {ev && !transfer?.internal && !ev.lotsSummary && num(ev.amountEur) !== 0 && (
        <p className="muted small tr-note" data-testid="transfer-broker-cost">
          {t('transfer.brokerCost', { amount: fmt.money(amt(ev.amountEur)) })}
        </p>
      )}
      {!editable && !transfer?.internal && (
        <div className="notice" role="status">
          {t('transfer.readOnly')}
        </div>
      )}

      {transfer?.internal ? (
        <ul className="muted small tr-note" data-testid="transfer-inherited">
          {transfer.lots.map((l) => (
            <li key={l.id} data-testid="transfer-inherited-lot">
              {t('transfer.inheritedLot', {
                qty: fmt.number(Number(l.quantity), quantityDigits(l.quantity)),
                date: fmt.date(l.acquiredOn),
                cost: l.costEur ? fmt.money(amt(l.costEur)) : t('transfer.inheritedUnknown'),
              })}
            </li>
          ))}
        </ul>
      ) : null}

      {planOwn && (
        <div className="tr-actions" data-testid="plan-own">
          <span className="spacer" />
          {confirming ? (
            <button
              type="button"
              className="btn"
              data-testid="plan-own-delete-confirm"
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
            >
              {t('transfer.confirmDelete')}
            </button>
          ) : (
            <button
              type="button"
              className="btn ghost"
              data-testid="plan-own-delete"
              onClick={() => setConfirming(true)}
            >
              {t('transfer.planOwnDelete')}
            </button>
          )}
        </div>
      )}

      {canSuggest && (
        <div className="tr-actions" data-testid="payroll-suggest-box">
          <button
            type="button"
            className="btn"
            data-testid="payroll-suggest"
            disabled={suggest.isPending}
            onClick={() => suggest.mutate()}
          >
            {suggest.isPending ? t('payroll.loading') : t('payroll.suggest')}
          </button>
        </div>
      )}
      {suggest.isError && (
        <div className="notice error" role="alert">
          {t('payroll.failed', { reason: errorText(suggest.error) })}
        </div>
      )}
      {suggest.data && (
        <div className="notice" role="status" data-testid="payroll-suggest-result">
          <span className="tr-row-text">
            {!suggest.data.available
              ? t('payroll.unavailable')
              : suggest.data.lots.length === 0
                ? t('payroll.none')
                : t('payroll.applied', {
                    n: suggest.data.lots.filter((s) => !s.takenElsewhere).length,
                  })}
            {suggest.data.unestimated > 0 &&
              ` ${t('payroll.noQty', { n: suggest.data.unestimated })}`}
          </span>
        </div>
      )}
      {suggest.data?.lots
        .filter((s) => s.takenElsewhere && !lots.some((l) => l.payslipId === s.payslipId))
        .map((s) => (
          <div className="tr-actions" key={s.payslipId} data-testid="payroll-taken">
            <span className="muted xsmall tr-row-text">
              {t('payroll.takenOffer', {
                month: s.period.slice(0, 7),
                taken: s.takenElsewhere ?? '',
              })}
            </span>
            <button
              type="button"
              className="btn"
              data-testid="payroll-taken-add"
              onClick={() => setLots((ls) => mergeSuggestions(ls, [s], true))}
            >
              {t('payroll.takenAdd')}
            </button>
          </div>
        ))}

      {!transfer?.internal &&
        lots.map((l, i) => (
          <LotEditor
            key={l.key}
            n={i + 1}
            lot={l}
            input={inputs[i] ?? null}
            maxDate={[limit, today()].sort()[0] ?? limit}
            currencies={currencies}
            disabled={!editable}
            canRemove={lots.length > 1}
            onChange={(p) => update(l.key, p)}
            onRemove={() => setLots((ls) => ls.filter((x) => x.key !== l.key))}
          />
        ))}

      {editable && (
        <div className="tr-actions">
          <button
            type="button"
            className="btn"
            data-testid="lots-add"
            onClick={() => setLots((ls) => [...ls, emptyLot({ currency: 'EUR' })])}
          >
            {t('transfer.addLot')}
          </button>
          {!manual && diff > 0n && (
            <button
              type="button"
              className="btn ghost"
              data-testid="lots-remainder"
              onClick={() =>
                setLots((ls) => [
                  ...ls,
                  emptyLot({
                    mode: 'unknown',
                    quantity: formatQty(diff),
                    acquiredOn: limit,
                  }),
                ])
              }
            >
              {t('transfer.remainder', { q: qtyText(diff) })}
            </button>
          )}
        </div>
      )}

      <div
        hidden={transfer?.internal}
        className={`tr-sum num${sumOk ? '' : ' bad'}`}
        role="status"
        aria-live="polite"
        data-testid="lots-sum"
      >
        {manual
          ? t('transfer.sum.manual', { sum: qtyText(sum) })
          : diff === 0n
            ? t('transfer.sum.ok', {
                sum: qtyText(sum),
                total: qtyText(total ?? 0n),
              })
            : diff > 0n
              ? t('transfer.sum.short', {
                  sum: qtyText(sum),
                  total: qtyText(total ?? 0n),
                  diff: qtyText(diff),
                })
              : t('transfer.sum.over', {
                  sum: qtyText(sum),
                  total: qtyText(total ?? 0n),
                  diff: qtyText(-diff),
                })}
      </div>
      {touched && firstBad >= 0 && (
        <div className="notice error" role="alert" data-testid="lots-invalid">
          {t('transfer.invalid', { n: firstBad + 1 })}
        </div>
      )}
      {(save.isError || remove.isError) && (
        <div className="notice error" role="alert" data-testid="transfer-error">
          {t('transfer.failed', {
            reason: errorText(save.error ?? remove.error),
          })}
        </div>
      )}

      {editable && (
        <div className="tr-actions">
          <button
            type="submit"
            className="btn pri"
            disabled={!canSave || save.isPending}
            data-testid="transfer-save"
          >
            {save.isPending ? t('transfer.saving') : t('transfer.save')}
          </button>
          <button type="button" className="btn ghost" onClick={onDone}>
            {t('transfer.cancel')}
          </button>
          <span className="spacer" />
          {transfer &&
            (transfer.lots.length > 0 || transfer.manual) &&
            (confirming ? (
              <button
                type="button"
                className="btn"
                data-testid="transfer-delete-confirm"
                disabled={remove.isPending}
                onClick={() => remove.mutate()}
              >
                {t('transfer.confirmDelete')}
              </button>
            ) : (
              <button
                type="button"
                className="btn ghost"
                data-testid="transfer-delete"
                title={transfer.manual ? undefined : t('transfer.deleteHint')}
                onClick={() => setConfirming(true)}
              >
                {transfer.manual ? t('transfer.deleteTransfer') : t('transfer.deleteLots')}
              </button>
            ))}
        </div>
      )}
    </form>
  )
}

function LotEditor({
  n,
  lot,
  input,
  maxDate,
  currencies,
  disabled,
  canRemove,
  onChange,
  onRemove,
}: {
  n: number
  lot: LotDraft
  input: LotInput | null
  maxDate: string
  currencies: readonly string[]
  disabled: boolean
  canRemove: boolean
  onChange: (p: Partial<LotDraft>) => void
  onRemove: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const eur = previewEur(input)
  const foreign = lot.currency !== 'EUR'
  const lotId = useId()
  const options = currencies.includes(lot.currency) ? currencies : [...currencies, lot.currency]
  return (
    <fieldset className="tr-lot" data-testid="lot" disabled={disabled}>
      <div className="tr-lot-head">
        <b className="small">{t('transfer.lot', { n })}</b>
        {lot.payslipId && (
          <span className="chip teal" data-testid="lot-payslip">
            {t('payroll.source')}
            {!disabled && (
              <button
                type="button"
                className="btn icon ghost tr-unlink"
                aria-label={t('payroll.unlink')}
                title={t('payroll.unlink')}
                data-testid="lot-unlink"
                onClick={() =>
                  onChange({
                    payslipId: '',
                    inferred: false,
                    vestValue: '',
                    purchase: false,
                    delivered: '',
                    deliveredShares: '',
                    soldToCover: '',
                    taken: '',
                  })
                }
              >
                ✕
              </button>
            )}
          </span>
        )}
        {lot.inferred && <span className="chip amber">{t('payroll.inferred')}</span>}
        {canRemove && !disabled && (
          <button
            type="button"
            className="btn icon ghost"
            aria-label={t('transfer.remove', { n })}
            title={t('transfer.remove', { n })}
            data-testid="lot-remove"
            onClick={onRemove}
          >
            ✕
          </button>
        )}
      </div>
      <div className="tr-grid">
        <label htmlFor={`${lotId}-date`}>
          <span>{t('transfer.date')}</span>
          <DateInput
            id={`${lotId}-date`}
            className="fld"
            value={lot.acquiredOn}
            max={maxDate}
            data-testid="lot-date"
            onChange={(e) => onChange({ acquiredOn: e.target.value })}
          />
        </label>
        <label>
          <span>{t('transfer.quantity')}</span>
          <input
            className="fld num"
            inputMode="decimal"
            value={lot.quantity}
            data-testid="lot-quantity"
            onChange={(e) => onChange({ quantity: e.target.value })}
          />
        </label>
      </div>
      {lot.vestValue && (
        <div className="tr-grid" data-testid="lot-vest">
          <label>
            <span>{t('payroll.vested')}</span>
            <input
              className="fld num"
              inputMode="decimal"
              value={lot.vested}
              data-testid="lot-vested"
              onChange={(e) => {
                const price = vestPrice(lot.vestValue, e.target.value)
                onChange(
                  price
                    ? {
                        vested: e.target.value,
                        mode: 'price',
                        amount: price,
                        currency: 'EUR',
                      }
                    : { vested: e.target.value },
                )
              }}
            />
          </label>
          <p className="muted xsmall tr-note">
            {t('payroll.vestHint', { value: fmt.money(lot.vestValue) })}
          </p>
        </div>
      )}
      {lot.delivered && (
        <div className="tr-grid" data-testid="lot-delivered">
          <label>
            <span>{t('payroll.deliveredShares')}</span>
            <input
              className="fld num"
              inputMode="decimal"
              value={lot.deliveredShares}
              data-testid="lot-delivered-shares"
              onChange={(e) => {
                const price = vestPrice(lot.delivered, e.target.value)
                const quantity = lot.quantity || remainder(e.target.value, lot.taken)
                onChange(
                  price
                    ? {
                        deliveredShares: e.target.value,
                        quantity,
                        mode: 'price',
                        amount: price,
                        currency: 'EUR',
                      }
                    : { deliveredShares: e.target.value },
                )
              }}
            />
          </label>
          <p className="muted xsmall tr-note">
            {t('payroll.deliveredHint', {
              value: fmt.money(lot.delivered),
              sold: fmt.money(lot.soldToCover || '0'),
            })}
          </p>
        </div>
      )}
      {lot.taken && (
        <p className="muted xsmall tr-note" data-testid="lot-taken">
          {t('payroll.takenHint', { taken: lot.taken })}
        </p>
      )}
      {lot.purchase && (
        <p className="muted xsmall tr-note" data-testid="lot-espp">
          {t('payroll.esppHint')}
        </p>
      )}
      <SegmentedControl
        label={t('transfer.mode')}
        size="sm"
        options={(['price', 'total', 'unknown'] as const).map((m) => ({
          value: m,
          label: t(`transfer.mode.${m}`),
          testId: `lot-mode-${m}`,
        }))}
        value={lot.mode}
        onChange={(m) => onChange({ mode: m })}
      />
      {lot.mode === 'unknown' ? (
        <p className="muted xsmall tr-note" data-testid="lot-unknown-hint">
          {t('transfer.unknownHint')}
        </p>
      ) : (
        <>
          <div className="tr-grid">
            <label>
              <span>{lot.mode === 'price' ? t('transfer.price') : t('transfer.total')}</span>
              <input
                className="fld num"
                inputMode="decimal"
                value={lot.amount}
                data-testid="lot-amount"
                onChange={(e) => onChange({ amount: e.target.value })}
              />
            </label>
            <label>
              <span>{t('transfer.currency')}</span>
              <select
                className="fld"
                value={lot.currency}
                data-testid="lot-currency"
                onChange={(e) => onChange({ currency: e.target.value })}
              >
                {options.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </label>
            <label>
              <span>{t('transfer.fees')}</span>
              <input
                className="fld num"
                inputMode="decimal"
                value={lot.fees}
                data-testid="lot-fees"
                onChange={(e) => onChange({ fees: e.target.value })}
              />
            </label>
          </div>
          {foreign && (
            <>
              <SegmentedControl
                label={t('transfer.fxMode')}
                size="sm"
                options={(['rate', 'eur'] as const).map((m) => ({
                  value: m,
                  label: t(`transfer.fxMode.${m}`),
                  testId: `lot-fxmode-${m}`,
                }))}
                value={lot.fxMode}
                onChange={(m) => onChange({ fxMode: m })}
              />
              {lot.fxMode === 'rate' ? (
                <label>
                  <span>{t('transfer.fx', { cur: lot.currency })}</span>
                  <input
                    className="fld num"
                    inputMode="decimal"
                    value={lot.fx}
                    data-testid="lot-fx"
                    onChange={(e) => onChange({ fx: e.target.value })}
                  />
                </label>
              ) : (
                <label>
                  <span>{t('transfer.costEur')}</span>
                  <input
                    className="fld num"
                    inputMode="decimal"
                    value={lot.costEur}
                    data-testid="lot-cost-eur"
                    onChange={(e) => onChange({ costEur: e.target.value })}
                  />
                </label>
              )}
            </>
          )}
          {eur !== null && (
            <div className="muted xsmall num" data-testid="lot-eur">
              {t('transfer.lotCost', { amount: fmt.money(eur.toFixed(2)) })}
            </div>
          )}
        </>
      )}
      <label>
        <span>{t('transfer.note')}</span>
        <input
          className="fld"
          value={lot.note}
          maxLength={200}
          data-testid="lot-note"
          onChange={(e) => onChange({ note: e.target.value })}
        />
      </label>
    </fieldset>
  )
}
