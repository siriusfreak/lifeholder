import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { enumName } from '../../../api/restShape.ts'
import { useScope } from '../../../app/scope.tsx'
import {
  BrokerSchema,
  PairHintSchema,
  PairKind,
  PairKindSchema,
  PairOverride,
  PairOverrideSchema,
  PairRole,
  PairRoleSchema,
  type Transaction,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { LinkKind } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import { TransferMode } from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { messages } from '../i18n.ts'
import { bookingPeriod, moneyHref } from '../links.ts'
import { amountOf, isDebit, LinkService, TransactionService } from '../queries.ts'
import { useErrorText } from '../shared.tsx'
import s from './TxDrawer.module.css'

// Card issuers and wallets whose bookings may pair with another own account (internal/finance/kinds.go).
const PAYMENT_ACCOUNT =
  /american express|\bamex\b|paypal|klarna|barclaycard|hanseatic|advanzia|landesbank berlin|amazon visa/i

// The booking on another own account this one is paired with («Оплачено через PayPal: REWE»,
// «Погашение карты American Express», «Перевод на Tagesgeld»), the broker's record of a transfer, why a
// settlement or wallet payment has none, and the owner's decision: a transfer between own
// accounts, or spending.
export function TxPair({ tx }: { tx: Transaction }) {
  const t = useT(messages)
  const queryClient = useQueryClient()
  const { fmt } = useLocale()
  const { scope } = useScope()
  const errorText = useErrorText(t)
  // The hint comes with the single booking only (the list leaves it out): asked for bookings that
  // name a card issuer or wallet.
  const wantsHint =
    !tx.pair &&
    tx.pairOverride === undefined &&
    tx.isMine &&
    isDebit(tx) &&
    PAYMENT_ACCOUNT.test(`${tx.counterparty} ${tx.displayName} ${tx.purpose}`)
  const detail = useQuery(
    TransactionService.method.getTransaction,
    { id: tx.id },
    { enabled: wantsHint && tx.pairHint === undefined },
  )
  const hint = enumName(PairHintSchema, tx.pairHint ?? detail.data?.transaction?.pairHint)
  const settle = () => void invalidateFinance(queryClient)
  const set = useMutation(TransactionService.method.setTransactionTransfer, { onSettled: settle })
  // «Not linked»: the pair or broker link goes and is never made again (owner of the link only).
  const unlink = useMutation(LinkService.method.rejectLink, { onSettled: settle })
  const p = tx.pair
  const bl = tx.brokerLink
  const override = enumName(PairOverrideSchema, tx.pairOverride)
  if (!p && !bl && !hint && !tx.isMine && !override) return null
  const other = p ? p.bankName || p.accountName : ''
  const pa = p ? amountOf(p) : null
  return (
    <div className={s.block} data-testid="tx-pair-section">
      {p && pa && (
        <>
          <div className={s.row} data-testid="tx-pair">
            <span className={s.grow}>
              {t(
                `pair.${enumName(PairKindSchema, p.kind)}.${enumName(PairRoleSchema, p.role)}` as Parameters<
                  typeof t
                >[0],
                { account: other, name: p.name },
              )}
            </span>
            <Link
              to={moneyHref({ tx: p.transactionId, period: bookingPeriod(p.bookingDate) }, scope)}
              data-testid="tx-pair-open"
            >
              {t('pair.open')}
            </Link>
          </div>
          <div className={s.meta}>
            {fmt.date(p.bookingDate)} · {p.accountName} · {fmt.money(pa.amount, pa.currency)}
            {p.name ? ` · ${p.name}` : ''}
          </div>
          {p.kind === PairKind.WALLET_PURCHASE && p.role === PairRole.A && (
            <div className={s.meta}>{t('pair.counted', { account: other })}</div>
          )}
          {p.manual && (
            <div className={s.meta} data-testid="tx-pair-manual">
              {t('pair.manual')}
            </div>
          )}
          {tx.isMine && (
            <div className={s.actions}>
              <Button
                variant="ghost"
                size="sm"
                isDisabled={unlink.isPending}
                data-testid="tx-pair-unlink"
                onPress={() =>
                  unlink.mutate(
                    p.kind === PairKind.DUPLICATE
                      ? {
                          kind: LinkKind.DUPLICATE,
                          aId: p.role === PairRole.A ? tx.id : p.transactionId,
                          bId: p.role === PairRole.A ? p.transactionId : tx.id,
                        }
                      : { kind: LinkKind.PAIR, aId: tx.id, bId: p.transactionId },
                  )
                }
              >
                {p.kind === PairKind.DUPLICATE ? t('pair.unlinkDuplicate') : t('pair.unlink')}
              </Button>
            </div>
          )}
        </>
      )}
      {bl && (
        <>
          <div className={s.row} data-testid="tx-broker-link">
            <span className={s.grow}>
              {bl.broker
                ? t(isDebit(tx) ? 'pair.broker.deposit' : 'pair.broker.withdrawal', {
                    account:
                      bl.accountLabel ||
                      t(
                        `links.broker.${enumName(BrokerSchema, bl.broker)}` as Parameters<
                          typeof t
                        >[0],
                      ),
                  })
                : t('pair.broker.linked')}
            </span>
          </div>
          {bl.date && bl.amount && (
            <div className={s.meta}>
              {fmt.date(bl.date)} · {fmt.money(bl.amount.amount, bl.amount.currency)}
            </div>
          )}
          {bl.manual && <div className={s.meta}>{t('pair.manual')}</div>}
          {tx.isMine && (
            <div className={s.actions}>
              <Button
                variant="ghost"
                size="sm"
                isDisabled={unlink.isPending}
                data-testid="tx-broker-unlink"
                onPress={() =>
                  unlink.mutate({ kind: LinkKind.BROKER, aId: tx.id, bId: bl.eventId })
                }
              >
                {t('pair.broker.unlink')}
              </Button>
            </div>
          )}
        </>
      )}
      {hint && (
        <div className="notice" data-testid="tx-pair-hint">
          {t(`pair.hint.${hint}` as Parameters<typeof t>[0])}
        </div>
      )}
      {override && (
        <div className={s.meta} data-testid="tx-pair-override">
          {t(`pair.override.${override}` as Parameters<typeof t>[0])}
        </div>
      )}
      {tx.isMine && (
        <div className={s.actions}>
          {tx.pairOverride !== PairOverride.INTERNAL && (
            <Button
              size="sm"
              isDisabled={set.isPending}
              data-testid="tx-mark-internal"
              onPress={() => set.mutate({ id: tx.id, mode: TransferMode.INTERNAL })}
            >
              {t('pair.internal')}
            </Button>
          )}
          {tx.pairOverride !== PairOverride.SPENDING && (p || tx.isTransfer) && (
            <Button
              size="sm"
              isDisabled={set.isPending}
              data-testid="tx-mark-spending"
              onPress={() => set.mutate({ id: tx.id, mode: TransferMode.SPENDING })}
            >
              {t('pair.spending')}
            </Button>
          )}
          {override && (
            <Button
              variant="ghost"
              size="sm"
              isDisabled={set.isPending}
              data-testid="tx-mark-auto"
              onPress={() => set.mutate({ id: tx.id, mode: TransferMode.AUTO })}
            >
              {t('pair.auto')}
            </Button>
          )}
        </div>
      )}
      {(set.isError || unlink.isError) && (
        <div className="notice error" role="alert">
          {t('detail.failed', { reason: errorText(set.error ?? unlink.error) })}
        </div>
      )}
    </div>
  )
}
