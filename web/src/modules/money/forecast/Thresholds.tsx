import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { ApiError } from '../../../api/client.ts'
import { useScope } from '../../../app/scope.tsx'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import s from './forecast.module.css'
import { accountLabel, currencyOf } from './format.ts'
import { messages } from './i18n.ts'
import {
  type AccountForecast,
  ForecastService,
  forecastInput,
  forecastKeys,
  thresholdAmount,
} from './queries.ts'

// What the form shows for a threshold the amount parser cannot read: the server's «check the
// input» answer, as the other money fields do.
const NOT_AN_AMOUNT = new ApiError({
  type: 'about:blank',
  title: 'Bad Request',
  status: 400,
  code: 'invalid',
})

// «⚙ Настроить → Пороги остатка» of «План и капитал»: each account's low-balance threshold, the
// caller's own (a shared account opened by the other member warns only at a threshold set here).
// The forecast page lists the accounts; their thresholds are set here.
export default function Thresholds() {
  const t = useT(messages)
  const { scope } = useScope()
  const q = useQuery(ForecastService.method.getForecast, forecastInput(scope, 30))
  if (q.isPending) return <Skeleton rows={3} label={t('loading')} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} inline />
  const accounts = q.data.accounts
  return (
    <section className={s.part} data-testid="forecast-thresholds">
      <p className={s.muted}>{t('acc.threshold.hint')}</p>
      {accounts.length === 0 ? (
        <p className={s.muted}>{t('thr.none')}</p>
      ) : (
        <ul className={s.thrList}>
          {accounts.map((a) => (
            <li key={a.id}>
              <ThresholdForm a={a} />
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function ThresholdForm({ a }: { a: AccountForecast }) {
  const t = useT(messages)
  const qc = useQueryClient()
  const errorText = useDescribeError()
  const threshold = a.threshold?.amount
  const [value, setValue] = useState(a.thresholdSet ? (threshold ?? '') : '')
  const [unreadable, setUnreadable] = useState(false)
  const save = useMutation(ForecastService.method.setThreshold, {
    onSuccess: () => qc.invalidateQueries({ queryKey: forecastKeys.all }),
  })
  // null goes back to the default; the amount is in the account's currency, as the page shows it.
  const send = (v: string | null) =>
    save.mutate({
      accountId: a.id,
      ...(v === null ? {} : { lowBalance: { amount: v, currency: currencyOf(a) } }),
    })
  function submit(e: FormEvent) {
    e.preventDefault()
    const v = value.trim()
    if (v === '') {
      setUnreadable(false)
      send(null)
      return
    }
    // The kit's amount parser decides what is an amount («,5», «+100», «1.234,56»); what it cannot
    // read («1.200», which Money.amount would take as 1.20 €, or «abc») is refused here, not sent.
    const amt = thresholdAmount(v)
    setUnreadable(amt === null)
    if (amt !== null) send(amt)
  }
  const label = accountLabel(a)
  const error = unreadable
    ? errorText(NOT_AN_AMOUNT)
    : save.isError
      ? errorText(save.error)
      : undefined
  return (
    <form className={s.thrForm} onSubmit={submit} data-testid={`forecast-threshold-form-${a.id}`}>
      <span className={s.thrName}>
        {label}
        {a.isShared && <Chip tone="info">{t('acc.shared')}</Chip>}
      </span>
      <span className={s.thrField}>
        <TextField
          label={t('acc.threshold.label', { name: label })}
          inputMode="decimal"
          placeholder={threshold ?? t('acc.threshold.none')}
          value={value}
          onChange={setValue}
          {...(error ? { errorMessage: error } : {})}
          data-testid={`forecast-threshold-${a.id}`}
        />
      </span>
      <span className={s.thrActions}>
        <Button type="submit" size="sm" isDisabled={save.isPending}>
          {save.isSuccess ? t('thr.saved') : t('acc.threshold.save')}
        </Button>
        {a.thresholdSet && (
          <Button
            size="sm"
            variant="ghost"
            isDisabled={save.isPending}
            onPress={() => {
              setValue('')
              setUnreadable(false)
              send(null)
            }}
          >
            {t('acc.threshold.reset')}
          </Button>
        )}
      </span>
    </form>
  )
}
