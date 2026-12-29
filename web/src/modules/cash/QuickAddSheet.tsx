import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useMemo, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useSearchParams } from 'react-router'
import {
  type CashReceipt,
  CashReceiptSource,
  CashService,
  CreateCashEntryRequestSchema,
} from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { CategoryKind } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { DatePicker } from '../../ui/kit/DatePicker.tsx'
import { MoneyInput } from '../../ui/kit/MoneyInput.tsx'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Sheet } from '../../ui/kit/Sheet.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { toast } from '../../ui/kit/Toast.tsx'
import { useCats } from '../money/queries.ts'
import { normalizeAmount, today } from './api.ts'
import { QueueNotice, receiptRef, UnrecordedReceipts } from './CashParts.tsx'
import { messages } from './i18n.ts'
import { invalidateCash } from './keys.ts'
import s from './QuickAddSheet.module.css'
import { newClientId } from './queue.ts'
import { useCashQueue } from './useQueue.ts'

export type Mode = 'spend' | 'withdrawal' | 'count'
const MODES: readonly Mode[] = ['spend', 'withdrawal', 'count']

// The cash sheet of «＋ Добавить» (mobile/mobile-capture.html «Наличные»; ?add=cash on any page,
// ?mode= and ?wallet= open a part of it): money spent or received in cash in a few taps — the
// amount, where, the category, when and whose wallet, with what is left in it — or a card
// withdrawal put into a wallet, or a count of what is in it. Entries go through the offline queue
// (useCashQueue), so the sheet works without a network and sends them once it is back.
export default function QuickAddSheet({ onClose }: { onClose: () => void }) {
  const t = useT(messages)
  const [params, setParams] = useSearchParams()
  const mode = (MODES as readonly string[]).includes(params.get('mode') ?? '')
    ? (params.get('mode') as Mode)
    : 'spend'
  const overview = useQuery(CashService.method.getCashOverview, {})
  const wallets = overview.data?.wallets ?? []
  const wanted = params.get('wallet')
  const [walletId, setWalletId] = useState<string | null>(null)
  const wallet =
    wallets.find((w) => w.id === (walletId ?? wanted)) ??
    wallets.find((w) => w.isMine) ??
    wallets[0]
  // ?receipt=mail:<id> or document:<id> (the review queue's «Записать наличные», or «Записать»
  // here): the form starts from that receipt and the entry is linked to it.
  const receipts = overview.data?.unrecordedReceipts ?? []
  const receipt = receipts.find((r) => receiptRef(r) === params.get('receipt')) ?? null
  const setReceipt = (r: CashReceipt | null) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        if (r) next.set('receipt', receiptRef(r))
        else next.delete('receipt')
        return next
      },
      { replace: true },
    )
  const setMode = (m: Mode) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        if (m === 'spend') next.delete('mode')
        else next.set('mode', m)
        return next
      },
      { replace: true },
    )
  return (
    <Sheet title={t('sheet.title')} isOpen onOpenChange={(open) => !open && onClose()}>
      {(close) => (
        <div className={s.sheet} data-testid="cash-sheet">
          <SegmentedControl
            label={t('mode.label')}
            block
            value={mode}
            onChange={setMode}
            options={MODES.map((m) => ({ value: m, label: t(`mode.${m}`) }))}
          />
          {overview.isPending ? (
            <p className={s.muted}>{t('page.lead')}</p>
          ) : !wallet ? (
            <p className={s.muted} data-testid="cash-sheet-no-wallet">
              {t('form.noWallet')}
            </p>
          ) : (
            <>
              {wallets.length > 1 && (
                <SegmentedControl
                  label={t('form.wallet')}
                  block
                  value={wallet.id}
                  onChange={setWalletId}
                  options={wallets.map((w) => ({ value: w.id, label: w.name }))}
                />
              )}
              {mode === 'spend' && (
                <>
                  {!receipt && (
                    <UnrecordedReceipts receipts={receipts} onPick={(r) => setReceipt(r)} />
                  )}
                  <SpendForm
                    key={receipt ? receiptRef(receipt) : 'new'}
                    walletId={wallet.id}
                    walletName={wallet.name}
                    balance={wallet.balance?.amount ?? '0'}
                    recent={overview.data?.recentCategories ?? []}
                    receipt={receipt}
                    onReceiptDone={() => setReceipt(null)}
                    onDone={close}
                  />
                </>
              )}
              {mode === 'withdrawal' && <Withdrawals wallets={wallets} />}
              {mode === 'count' && <CountForm walletId={wallet.id} onDone={close} />}
            </>
          )}
        </div>
      )}
    </Sheet>
  )
}

interface SpendValues {
  amount: string
  inflow: boolean
  note: string
  category: string
  date: string
}

// §35a EStG wants the provider paid to an account (Abs. 5 Satz 3): a cash payment never counts.
function is35aTag(tag: string | undefined): boolean {
  return tag === 'haushaltsnah_35a' || tag === 'handwerker_35a'
}

function yesterday(): string {
  const d = new Date()
  d.setDate(d.getDate() - 1)
  return today(d)
}

function SpendForm({
  walletId,
  walletName,
  balance,
  recent,
  receipt,
  onReceiptDone,
  onDone,
}: {
  walletId: string
  walletName: string
  balance: string
  recent: readonly string[]
  // The receipt paid in cash this entry records: it fills the form and is linked on save.
  receipt: CashReceipt | null
  onReceiptDone: () => void
  onDone: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const id = useId()
  const errorText = useDescribeError()
  const cats = useCats()
  const queue = useCashQueue()
  const withdrawals = useQuery(CashService.method.listCashWithdrawals, {})
  const [whenOther, setWhenOther] = useState(false)
  const toRequest = (v: SpendValues) => ({
    walletId,
    amount: normalizeAmount(v.amount) ?? v.amount.trim(),
    inflow: v.inflow,
    category: v.category,
    note: v.note.trim(),
    date: v.date,
  })
  const form = useForm<SpendValues>({
    defaultValues: {
      amount: receipt?.total?.amount.replace(/^-/, '') ?? '',
      inflow: false,
      note: receipt?.merchant ?? '',
      category: recent[0] ?? '',
      date: receipt?.date || today(),
    },
    resolver: protoResolver(CreateCashEntryRequestSchema, toRequest),
  })
  const values = form.watch()
  const { errors, isSubmitting } = form.formState
  // Spending (or, money received, income too): never transfers or the bank side of a withdrawal.
  const choices = useMemo(
    () =>
      cats.list.filter((c) => {
        if (c.key === 'cash.withdrawal' || c.key.startsWith('transfers')) return false
        const kind = cats.kind?.(c.key)
        return values.inflow
          ? kind === CategoryKind.INCOME || kind === CategoryKind.EXPENSE
          : kind === undefined || kind === CategoryKind.EXPENSE
      }),
    [cats, values.inflow],
  )
  const last = (withdrawals.data?.items ?? []).find((w) => w.walletId === walletId)
  const save = (again: boolean) =>
    form.handleSubmit(async (v) => {
      const r = toRequest(v)
      try {
        const res = await queue.enqueue({
          client_id: newClientId(),
          body: {
            wallet_id: r.walletId,
            amount: r.amount,
            inflow: r.inflow,
            category: r.category,
            note: r.note,
            date: r.date,
            ...(receipt?.source === CashReceiptSource.MAIL ? { receipt_mail_id: receipt.id } : {}),
          },
          ...(receipt?.source === CashReceiptSource.DOCUMENT
            ? { receipt_document_id: receipt.id }
            : {}),
          photo_visibility: 'private',
          queued_at: Date.now(),
          attempts: 0,
        })
        if (res.state === 'rejected') {
          form.setError('root', { type: 'server', message: res.error })
          return
        }
        toast({
          message:
            res.state === 'sent'
              ? t('form.saved', { amount: fmt.money(r.amount) })
              : t('form.queued'),
          tone: 'ok',
        })
        if (receipt) onReceiptDone()
        if (again) form.reset({ ...v, amount: '', note: '' })
        else onDone()
      } catch (err) {
        form.setError('root', { type: 'server', message: errorText(err) })
      }
    })
  return (
    <form
      className={s.form}
      noValidate
      data-testid="cash-spend"
      onSubmit={(e) => void save(false)(e)}
    >
      <QueueNotice queue={queue} />
      {receipt && (
        <div className="notice" data-testid="cash-prefill">
          <span className={s.grow}>{t('form.fromReceipt', { merchant: receipt.merchant })}</span>
          <Button size="sm" variant="ghost" onPress={onReceiptDone}>
            {t('form.cancelReceipt')}
          </Button>
        </div>
      )}
      <Controller
        control={form.control}
        name="inflow"
        render={({ field }) => (
          <SegmentedControl
            label={t('form.direction')}
            block
            value={field.value ? 'in' : 'out'}
            onChange={(v) => field.onChange(v === 'in')}
            options={[
              { value: 'out', label: t('form.out') },
              { value: 'in', label: t('form.in') },
            ]}
          />
        )}
      />
      <Controller
        control={form.control}
        name="amount"
        render={({ field }) => (
          <MoneyInput
            label={t('form.amount')}
            value={field.value}
            onChange={field.onChange}
            autoFocus
            errorMessage={errors.amount ? t('form.badAmount') : undefined}
            data-testid="cash-amount"
          />
        )}
      />
      <Controller
        control={form.control}
        name="note"
        render={({ field }) => (
          <TextField
            label={t('form.where')}
            value={field.value}
            onChange={field.onChange}
            data-testid="cash-note"
          />
        )}
      />
      <label className={s.field} htmlFor={`${id}-category`}>
        <span className={s.label}>{t('form.category')}</span>
        <select
          id={`${id}-category`}
          className="fld"
          data-testid="cash-category"
          aria-invalid={errors.category ? true : undefined}
          {...form.register('category')}
        >
          <option value="">{t('form.pickCategory')}</option>
          {recent.length > 0 && (
            <optgroup label={t('form.recent')}>
              {recent.map((k) => (
                <option key={`r-${k}`} value={k}>
                  {cats.name(k)}
                </option>
              ))}
            </optgroup>
          )}
          <optgroup label={t('form.otherCategory')}>
            {choices.map((c) => (
              <option key={c.key} value={c.key}>
                {cats.name(c.key)}
              </option>
            ))}
          </optgroup>
        </select>
      </label>
      {errors.category && (
        <p className={s.error} role="alert">
          {t('form.pickCategory')}
        </p>
      )}
      {!values.inflow && is35aTag(cats.defaultTag?.(values.category)) && (
        <p className={`notice ${s.warnBox}`} data-testid="cash-35a">
          {t('form.35a')}
        </p>
      )}
      <div className={s.field}>
        <span className={s.label} id={`${id}-when`}>
          {t('form.when')}
        </span>
        {/* biome-ignore lint/a11y/useSemanticElements: a group of toggle buttons, not a fieldset */}
        <div className={s.chips} role="group" aria-labelledby={`${id}-when`}>
          {(
            [
              ['today', today()],
              ['yesterday', yesterday()],
            ] as const
          ).map(([k, d]) => (
            <button
              key={k}
              type="button"
              className={s.chip}
              aria-pressed={!whenOther && values.date === d}
              onClick={() => {
                setWhenOther(false)
                form.setValue('date', d)
              }}
            >
              {t(`when.${k}`)}
            </button>
          ))}
          <button
            type="button"
            className={s.chip}
            aria-pressed={whenOther}
            onClick={() => setWhenOther(true)}
          >
            {t('when.other')}
          </button>
        </div>
        {whenOther && (
          <Controller
            control={form.control}
            name="date"
            render={({ field }) => (
              <DatePicker
                label={t('form.date')}
                value={field.value}
                onChange={field.onChange}
                max={today()}
              />
            )}
          />
        )}
      </div>
      <p className={s.hint} data-testid="cash-left">
        {last?.amount && (
          <>
            {t('form.fromWithdrawal', {
              amount: fmt.money(last.amount.amount.replace(/^-/, ''), last.amount.currency),
              date: fmt.date(last.date),
            })}
            <br />
          </>
        )}
        {t('form.left', { wallet: walletName, amount: fmt.money(balance) })}
      </p>
      {errors.root && (
        <div className="notice error" role="alert">
          {errors.root.message}
        </div>
      )}
      <div className={s.foot}>
        <Button
          isDisabled={isSubmitting}
          data-testid="cash-another"
          onPress={() => void save(true)()}
        >
          {t('form.another')}
        </Button>
        <Button type="submit" variant="pri" isDisabled={isSubmitting} data-testid="cash-save">
          {t('form.save')}
        </Button>
      </div>
    </form>
  )
}

function Withdrawals({ wallets }: { wallets: readonly { id: string; name: string }[] }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const queryClient = useQueryClient()
  const q = useQuery(CashService.method.listCashWithdrawals, {})
  const link = useMutation(CashService.method.linkCashWithdrawal)
  const unlink = useMutation(CashService.method.unlinkCashWithdrawal)
  const open = (q.data?.items ?? []).filter((w) => w.linkable && !w.walletId && !w.skipped)
  // Those already in a wallet, the person's own: one put in the wrong wallet is taken out here.
  const linked = (q.data?.items ?? []).filter((w) => w.walletId && w.isMine)
  return (
    <section className={s.form} data-testid="cash-withdrawals">
      <p className={s.muted}>{t('withdrawals.pick')}</p>
      {open.length === 0 ? (
        <p className={s.muted}>{t('withdrawals.empty')}</p>
      ) : (
        <ul className={s.list}>
          {open.map((w) => (
            <li key={w.transactionId} className={s.row} data-testid="cash-withdrawal">
              <span className={s.grow}>
                {w.name || w.accountName}
                <span className={s.muted}>
                  {' '}
                  · {fmt.date(w.date)} · {w.accountName}
                </span>
              </span>
              <span className={s.amount}>
                {fmt.money((w.amount?.amount ?? '0').replace(/^-/, ''), w.amount?.currency)}
              </span>
              <span className={s.actions}>
                {wallets.map((wallet) => (
                  <Button
                    key={wallet.id}
                    size="sm"
                    isDisabled={link.isPending}
                    data-testid="cash-withdrawal-link"
                    onPress={() =>
                      link
                        .mutateAsync({ id: w.transactionId, walletId: wallet.id })
                        .then(() =>
                          toast({
                            message: t('form.saved', {
                              amount: fmt.money((w.amount?.amount ?? '0').replace(/^-/, '')),
                            }),
                            tone: 'ok',
                          }),
                        )
                        .catch((err: unknown) => toast({ message: errorText(err), tone: 'danger' }))
                        .finally(() => {
                          void invalidateCash(queryClient)
                        })
                    }
                  >
                    {t('withdrawals.to', { wallet: wallet.name })}
                  </Button>
                ))}
              </span>
            </li>
          ))}
        </ul>
      )}
      {linked.length > 0 && (
        <>
          <p className={s.muted}>{t('withdrawals.title')}</p>
          <ul className={s.list}>
            {linked.map((w) => (
              <li key={w.transactionId} className={s.row} data-testid="cash-withdrawal-linked">
                <span className={s.grow}>
                  {w.name || w.accountName}
                  <span className={s.muted}>
                    {' '}
                    · {fmt.date(w.date)} · {t('withdrawals.in', { wallet: w.walletName ?? '' })}
                  </span>
                </span>
                <span className={s.amount}>
                  {fmt.money((w.amount?.amount ?? '0').replace(/^-/, ''), w.amount?.currency)}
                </span>
                <span className={s.actions}>
                  <Button
                    size="sm"
                    variant="ghost"
                    isDisabled={unlink.isPending}
                    data-testid="cash-withdrawal-unlink"
                    onPress={() =>
                      unlink
                        .mutateAsync({ id: w.transactionId })
                        .catch((err: unknown) => toast({ message: errorText(err), tone: 'danger' }))
                        .finally(() => void invalidateCash(queryClient))
                    }
                  >
                    {t('withdrawals.unlink')}
                  </Button>
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}

function CountForm({ walletId, onDone }: { walletId: string; onDone: () => void }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const queryClient = useQueryClient()
  const [counted, setCounted] = useState('')
  const count = useMutation(CashService.method.countCash)
  const amount = normalizeAmount(counted) ?? (counted.trim() === '0' ? '0' : null)
  return (
    <form
      className={s.form}
      noValidate
      data-testid="cash-count"
      onSubmit={(e) => {
        e.preventDefault()
        if (amount === null) return
        count
          .mutateAsync({ id: walletId, counted: amount })
          .then((res) => {
            const diff = res.count?.difference?.amount ?? '0'
            toast({
              message:
                Number(diff) === 0
                  ? t('count.ok', { counted: fmt.money(amount) })
                  : t('count.diff', { diff: fmt.money(diff) }),
              tone: Number(diff) === 0 ? 'ok' : 'info',
            })
            onDone()
          })
          .catch((err: unknown) => toast({ message: errorText(err), tone: 'danger' }))
          .finally(() => {
            void invalidateCash(queryClient)
          })
      }}
    >
      <MoneyInput
        label={t('count.counted')}
        value={counted}
        onChange={setCounted}
        autoFocus
        data-testid="cash-counted"
      />
      <div className={s.foot}>
        <Button
          type="submit"
          variant="pri"
          isDisabled={amount === null || count.isPending}
          data-testid="cash-count-save"
        >
          {t('count.save')}
        </Button>
      </div>
    </form>
  )
}
