import { ConnectError } from '@connectrpc/connect'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import {
  type Account,
  AccountKind,
  HiddenBy,
  type Transaction,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { toast } from '../../../ui/kit/Toast.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { hiddenFromMembers, hideMessages, namesOf, useOtherMembers } from '../hideMessages.ts'
import { messages } from '../i18n.ts'
import { isShared, TransactionService } from '../queries.ts'
import { useErrorText } from '../shared.tsx'
import s from './TxDrawer.module.css'

// «Скрыть от …» (§9.99) in the booking's drawer, under the category: the owner of a booking of a
// shared account hides it from the other members, or every booking to its payee (a rule of their
// own); a hidden booking shows its mark and «Показать снова». In a household of more than two the
// owner picks the members (ADR 0008 §3): all of them hides it from everyone, some leaves it to the
// others as the owner's private booking. A household of two sees exactly the section it saw before.
// Nothing for the other members' bookings, private accounts or cash wallets, and nothing in a
// household of one.
export function TxHide({ tx, account }: { tx: Transaction; account: Account | undefined }) {
  const t = useT(hideMessages)
  const tm = useT(messages)
  const { locale } = useLocale()
  const errorText = useErrorText(tm)
  const others = useOtherMembers()
  const queryClient = useQueryClient()
  const [error, setError] = useState('')
  // The members left unticked (default: hide from everyone), so a member who loads later is ticked.
  const [spared, setSpared] = useState<readonly string[]>([])
  const done = () => void invalidateFinance(queryClient)
  const setHidden = useMutation(TransactionService.method.setTransactionHidden, {
    onSettled: done,
  })
  const makeRule = useMutation(TransactionService.method.createHideRule, { onSettled: done })
  const hidden = tx.hiddenBy !== undefined && tx.hiddenBy !== HiddenBy.UNSPECIFIED
  if (others.length === 0 || !tx.isMine) return null
  if (!hidden && (!isShared(tx) || account?.kind === AccountKind.CASH)) return null
  const many = others.length > 1
  const chosen = others.filter((m) => !spared.includes(m.id))
  const all = chosen.length === others.length
  // From everyone else: no list, as before; from some: their ids.
  const hiddenFrom = all ? [] : chosen.map((m) => m.id)
  const target = namesOf(chosen, locale)
  const from = namesOf(hiddenFromMembers(others, tx), locale)
  const everyone = namesOf(others, locale)
  const who = tx.merchant || tx.displayName || tx.counterparty
  const busy = setHidden.isPending || makeRule.isPending
  const fail = (err: unknown) => {
    const raw = err instanceof ConnectError ? err.rawMessage : ''
    setError(
      raw.includes('intermediary')
        ? t('hide.intermediary')
        : t('hide.failed', { reason: errorText(err) }),
    )
  }
  const hide = async (on: boolean) => {
    setError('')
    try {
      await setHidden.mutateAsync({ id: tx.id, hidden: on, hiddenFrom: on ? hiddenFrom : [] })
      toast({
        message: on
          ? t('hide.done', { gen: target.gen })
          : t(many ? 'hide.shownAll' : 'hide.shown'),
      })
    } catch (err) {
      fail(err)
    }
  }
  const rule = async () => {
    setError('')
    try {
      const res = await makeRule.mutateAsync({ transactionId: tx.id, label: who, hiddenFrom })
      toast({ message: t('hide.ruleDone', { n: res.hidden }) })
    } catch (err) {
      fail(err)
    }
  }
  const toggle = (id: string, on: boolean) =>
    setSpared((cur) => (on ? cur.filter((x) => x !== id) : [...cur, id]))
  // One name takes the verb of one person; several the household-of-many wording.
  const hint =
    chosen.length > 1
      ? t('hide.hintMany', { name: target.name })
      : t('hide.hint', { name: target.name })

  return (
    <section className={s.section} aria-label={t('hide.title')} data-testid="tx-hide">
      {hidden ? (
        <div className="notice" data-testid="tx-hidden">
          <span className={s.grow}>
            <strong>
              {tx.hiddenBy === HiddenBy.RULE
                ? t('hide.hiddenRule', { gen: from.gen })
                : t('hide.hidden', { gen: from.gen })}
            </strong>
            <br />
            <span className={s.meta}>
              {!many
                ? t('hide.hiddenSub', { name: everyone.name })
                : tx.hiddenFrom.length > 0
                  ? t('hide.hiddenSubSome', { name: from.name })
                  : t('hide.hiddenSubAll')}
            </span>
          </span>
          <Button
            size="sm"
            isDisabled={busy}
            data-testid="tx-unhide"
            onPress={() => void hide(false)}
          >
            {t('hide.show')}
          </Button>
        </div>
      ) : (
        <>
          {many && (
            <fieldset className="chips" aria-label={t('hide.from')} data-testid="tx-hide-from">
              <span className={s.meta}>{t('hide.from')}:</span>
              {others.map((m) => (
                <Checkbox
                  key={m.id}
                  isSelected={!spared.includes(m.id)}
                  isDisabled={busy}
                  onChange={(on) => toggle(m.id, on)}
                  data-testid="tx-hide-member"
                >
                  {m.name}
                </Checkbox>
              ))}
            </fieldset>
          )}
          <div className={s.actions}>
            <Button
              size="sm"
              isDisabled={busy || chosen.length === 0}
              data-testid="tx-hide-one"
              onPress={() => void hide(true)}
            >
              {t('hide.button', { gen: target.gen })}
            </Button>
            {who && (
              <Button
                size="sm"
                variant="ghost"
                isDisabled={busy || chosen.length === 0}
                data-testid="tx-hide-rule"
                onPress={() => void rule()}
              >
                {t('hide.rule', { who })}
              </Button>
            )}
          </div>
          <p className={s.meta}>
            {chosen.length === 0 ? t('hide.noneChosen') : hint}
            {many && chosen.length > 0 && !all ? ` ${t('hide.hintSome')}` : ''}
          </p>
        </>
      )}
      {error && (
        <div className="notice error" role="alert" data-testid="tx-hide-error">
          {error}
        </div>
      )}
    </section>
  )
}
