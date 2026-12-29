import type { GetSubscriptionResponse } from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useLocale } from '../../../i18n/I18nProvider.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import type { T } from '../parts.tsx'
import { moneyOf, priceHistory } from '../queries.ts'
import s from './drawer.module.css'

const SHOWN = 24

// «Платежи»: the price over time (one step per change, a rise marked) and the charges, newest
// first.
export function PaymentsTab({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const { fmt } = useLocale()
  const currency = d.subscription?.currency || 'EUR'
  const steps = priceHistory(d.charges)
  const recent = [...d.charges].sort((a, b) => b.chargedOn.localeCompare(a.chargedOn))
  const shown = recent.slice(0, SHOWN)
  if (steps.length === 0) {
    return (
      <p className={s.muted} data-testid="subs-history">
        {t('charges.none')}
      </p>
    )
  }
  return (
    <div className={s.tab} data-testid="subs-history">
      <section className={s.sec} aria-label={t('sec.history')}>
        <h3 className={s.secTitle}>{t('sec.history')}</h3>
        <ul className={s.plainList}>
          {steps.map((p, i) => (
            <li
              key={`${p.from}-${p.amount}`}
              className={s.step}
              data-up={i > 0 && Number(p.amount) > Number(steps[i - 1]?.amount) ? '' : undefined}
            >
              {t('hist.step', {
                amount: fmt.money(p.amount, currency),
                from: fmt.date(p.from),
                to: fmt.date(p.to),
                n: p.count,
              })}
            </li>
          ))}
        </ul>
      </section>
      <section className={s.sec} aria-label={t('sec.charges')}>
        <h3 className={s.secTitle}>{t('sec.charges')}</h3>
        <ul className={s.plainList}>
          {shown.map((c) => {
            const a = moneyOf(c.amount, currency)
            return (
              <li key={c.id} className={s.line} data-testid="subs-charge">
                <span className={`${s.mono} ${s.grow}`}>{fmt.date(c.chargedOn)}</span>
                <Amount value={a.amount} currency={a.currency} tone="none" />
              </li>
            )
          })}
        </ul>
        {recent.length > shown.length && (
          <p className={s.muted}>{t('charges.more', { n: recent.length - shown.length })}</p>
        )}
      </section>
    </div>
  )
}
