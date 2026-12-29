import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { addHref } from '../../app/ModuleSheet.tsx'
import { CashService, type Wallet } from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ConfirmDialog, Dialog } from '../../ui/kit/Dialog.tsx'
import { MoneyInput } from '../../ui/kit/MoneyInput.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { useCats } from '../money/queries.ts'
import { normalizeAmount } from './api.ts'
import { QueueNotice, WalletEntries } from './CashParts.tsx'
import s from './CashWallets.module.css'
import { messages } from './i18n.ts'
import { invalidateCash } from './keys.ts'
import { useCashQueue } from './useQueue.ts'

// The cash wallets on Деньги → Счета (PLAN §3 Этап 3: «Счета» = accounts, feeds, bank logins,
// reconciliation and cash): each wallet's balance, the month in and out and the last count, with
// the cash sheet one press away (?add=cash&wallet=…, a count, the withdrawals waiting for a
// wallet), and the wallet's own settings.
export function CashWallets() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { pathname, search } = useLocation()
  const q = useQuery(CashService.method.getCashOverview, {})
  const withdrawals = useQuery(CashService.method.listCashWithdrawals, {})
  const [creating, setCreating] = useState(false)
  // A wallet whose latest entries are shown under it.
  const [openWallet, setOpenWallet] = useState<string | null>(null)
  const cats = useCats()
  // Entries saved offline wait here too: Счета sends them and shows what was refused.
  const queue = useCashQueue()
  const wallets = q.data?.wallets ?? []
  const waiting = (withdrawals.data?.items ?? []).filter(
    (w) => w.linkable && !w.walletId && !w.skipped,
  ).length
  const sheet = (more: Record<string, string>) => {
    const p = new URLSearchParams(search)
    for (const [k, v] of Object.entries(more)) p.set(k, v)
    return addHref(pathname, p.toString(), 'cash')
  }
  return (
    <section id="cash" className={s.wrap} aria-labelledby="cash-title" data-testid="cash-wallets">
      <Card
        title={<span id="cash-title">{t('wallets.title')}</span>}
        count={wallets.length}
        actions={
          <span className={s.head}>
            {waiting > 0 && (
              <Link className={s.link} to={sheet({ mode: 'withdrawal' })}>
                {t('wallets.withdrawals', { n: waiting })}
              </Link>
            )}
            <Button size="sm" data-testid="cash-wallet-new" onPress={() => setCreating(true)}>
              {t('wallets.add')}
            </Button>
          </span>
        }
        padding="none"
      >
        <div className={s.queue}>
          <QueueNotice queue={queue} />
        </div>
        {q.isPending ? (
          <Skeleton rows={2} />
        ) : q.isError ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : wallets.length === 0 ? (
          <p className={s.empty}>{t('wallets.none')}</p>
        ) : (
          <ul className={s.list}>
            {wallets.map((w) => (
              <li key={w.id} className={s.row} data-testid="cash-wallet">
                <span className={s.name}>
                  <b>{w.name}</b>
                  <Chip tone={w.visibility === Visibility.HOUSEHOLD ? 'info' : 'private'}>
                    {w.visibility === Visibility.HOUSEHOLD
                      ? t('wallet.shared')
                      : w.isMine
                        ? t('wallet.private')
                        : t('wallet.notMine')}
                  </Chip>
                  <span className={s.sub}>
                    {t('wallet.monthIn')}: {fmt.money(w.monthIn?.amount ?? '0')} ·{' '}
                    {t('wallet.monthOut')}: {fmt.money(w.monthOut?.amount ?? '0')}
                    {w.lastCount && (
                      <>
                        {' · '}
                        {t('wallet.lastCount', {
                          date: fmt.date(w.lastCount.countedOn),
                          counted: fmt.money(w.lastCount.counted?.amount ?? '0'),
                          diff: fmt.money(w.lastCount.difference?.amount ?? '0'),
                        })}
                      </>
                    )}
                  </span>
                </span>
                <span className={s.balance}>
                  <Amount value={w.balance?.amount ?? '0'} size="lg" tone="none" />
                </span>
                {w.isMine && (
                  <span className={s.actions}>
                    <Link
                      className="btn sm pri"
                      to={sheet({ wallet: w.id })}
                      data-testid="cash-wallet-spend"
                    >
                      {t('wallets.spend')}
                    </Link>
                    <Link
                      className="btn sm"
                      to={sheet({ mode: 'count', wallet: w.id })}
                      data-testid="cash-wallet-count"
                    >
                      {t('wallets.count')}
                    </Link>
                    <WalletSettings wallet={w} />
                  </span>
                )}
                <span className={s.actions}>
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-expanded={openWallet === w.id}
                    data-testid="cash-wallet-entries"
                    onPress={() => setOpenWallet(openWallet === w.id ? null : w.id)}
                  >
                    {t('wallets.recent')}
                  </Button>
                </span>
                {openWallet === w.id && (
                  <div className={s.entries}>
                    <WalletEntries walletId={w.id} cats={cats} />
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </Card>
      {creating && <NewWallet first={wallets.length === 0} onClose={() => setCreating(false)} />}
    </section>
  )
}

function useRefresh() {
  const queryClient = useQueryClient()
  return () => invalidateCash(queryClient)
}

function NewWallet({ first, onClose }: { first: boolean; onClose: () => void }) {
  const t = useT(messages)
  const errorText = useDescribeError()
  const refresh = useRefresh()
  const create = useMutation(CashService.method.createCashWallet)
  const [name, setName] = useState(first ? t('setup.defaultName') : '')
  const [shared, setShared] = useState(false)
  const [opening, setOpening] = useState('')
  const [feed, setFeed] = useState(first)
  const [error, setError] = useState<string | null>(null)
  const amount = opening.trim() ? normalizeAmount(opening) : undefined
  return (
    <Dialog
      title={t('setup.title')}
      isOpen
      onOpenChange={(open) => !open && onClose()}
      footer={(close) => (
        <>
          <Button variant="ghost" onPress={close}>
            {t('wallets.cancel')}
          </Button>
          <Button
            variant="pri"
            isDisabled={!name.trim() || amount === null || create.isPending}
            data-testid="cash-wallet-create"
            onPress={() =>
              create
                .mutateAsync({
                  name: name.trim(),
                  shared,
                  feed,
                  ...(amount ? { opening: amount } : {}),
                })
                .then(() => {
                  void refresh()
                  close()
                })
                .catch((err: unknown) => setError(errorText(err)))
            }
          >
            {t('setup.create')}
          </Button>
        </>
      )}
    >
      <div className={s.form}>
        <TextField
          label={t('setup.name')}
          value={name}
          onChange={setName}
          data-testid="cash-wallet-name"
        />
        <MoneyInput label={t('setup.opening')} value={opening} onChange={setOpening} />
        <Checkbox isSelected={shared} onChange={setShared}>
          {t('setup.shared')}
        </Checkbox>
        <Checkbox isSelected={feed} onChange={setFeed}>
          {t('setup.feed')}
        </Checkbox>
        {error && (
          <p className={s.error} role="alert">
            {error}
          </p>
        )}
      </div>
    </Dialog>
  )
}

function WalletSettings({ wallet: w }: { wallet: Wallet }) {
  const t = useT(messages)
  const errorText = useDescribeError()
  const refresh = useRefresh()
  const update = useMutation(CashService.method.updateCashWallet)
  const remove = useMutation(CashService.method.deleteCashWallet)
  const [open, setOpen] = useState<'edit' | 'delete' | null>(null)
  const [name, setName] = useState(w.name)
  const [shared, setShared] = useState(w.visibility === Visibility.HOUSEHOLD)
  const [feed, setFeed] = useState(w.feeds)
  const [error, setError] = useState<string | null>(null)
  return (
    <>
      <Button
        size="sm"
        variant="ghost"
        data-testid="cash-wallet-edit"
        onPress={() => setOpen('edit')}
      >
        {t('wallets.edit')}
      </Button>
      <Dialog
        title={t('wallets.editTitle', { name: w.name })}
        isOpen={open === 'edit'}
        onOpenChange={(o) => setOpen(o ? 'edit' : null)}
        footer={(close) => (
          <>
            <Button
              variant="danger-soft"
              data-testid="cash-wallet-delete"
              onPress={() => setOpen('delete')}
            >
              {t('wallet.delete')}
            </Button>
            <Button variant="ghost" onPress={close}>
              {t('wallets.cancel')}
            </Button>
            <Button
              variant="pri"
              isDisabled={!name.trim() || update.isPending}
              data-testid="cash-wallet-save"
              onPress={() =>
                update
                  .mutateAsync({ id: w.id, name: name.trim(), shared, feed })
                  .then(() => {
                    void refresh()
                    close()
                  })
                  .catch((err: unknown) => setError(errorText(err)))
              }
            >
              {t('wallets.save')}
            </Button>
          </>
        )}
      >
        <div className={s.form}>
          <TextField label={t('setup.name')} value={name} onChange={setName} />
          <Checkbox isSelected={shared} onChange={setShared}>
            {t('setup.shared')}
          </Checkbox>
          <Checkbox isSelected={feed} onChange={setFeed}>
            {t('setup.feed')}
          </Checkbox>
          {error && (
            <p className={s.error} role="alert">
              {error}
            </p>
          )}
        </div>
      </Dialog>
      <ConfirmDialog
        title={t('wallet.delete')}
        message={t('wallet.confirmDelete')}
        confirmLabel={t('entries.delete')}
        isOpen={open === 'delete'}
        onOpenChange={(o) => setOpen(o ? 'delete' : null)}
        onConfirm={() => remove.mutateAsync({ id: w.id }).then(() => refresh())}
      />
    </>
  )
}
