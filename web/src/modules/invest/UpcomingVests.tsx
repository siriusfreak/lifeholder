import { useQuery } from '@connectrpc/connect-query'
import { UpcomingValueSource } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { messages } from './i18n.ts'
import { amt, InvestService } from './queries.ts'

// How many vests the card lists before «и ещё N».
const SHOWN = 6

// «Предстоящие вестинги» (§9.75): the owner's unvested schedule from the plan's «Upcoming asset
// availability» CSV, valued at the latest price of the employer's security (else the file's value).
// Not shares yet: never part of «Стоимость». Nothing is shown without a schedule.
export function UpcomingVestsCard() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const q = useQuery(InvestService.method.getUpcomingVests, {})
  const u = q.data?.schedule
  if (!u || u.items.length === 0) return null
  const shown = u.items.slice(0, SHOWN)
  const priced = u.items.some((v) => v.valueSource === UpcomingValueSource.PRICE)
  return (
    <section className="card" aria-labelledby="inv-upcoming" data-testid="invest-upcoming">
      <h2 id="inv-upcoming">{t('upcoming.title')}</h2>
      <p className="muted xsmall" data-testid="upcoming-note">
        {t('upcoming.note')}
      </p>
      <ul className="uploads">
        {shown.map((v) => (
          <li key={`${v.date}-${v.shares}`} className="row" data-testid="upcoming-row">
            <span className="grow">{fmt.date(v.date)}</span>
            <span className="muted small">
              {t('upcoming.shares', { n: fmt.number(Number(v.shares), 0) })}
            </span>
            <span className="num">{v.valueEur ? fmt.money(amt(v.valueEur)) : '—'}</span>
          </li>
        ))}
        {u.items.length > SHOWN && (
          <li className="row muted xsmall" data-testid="upcoming-more">
            {t('upcoming.more', { n: u.items.length - SHOWN })}
          </li>
        )}
        <li className="row" data-testid="upcoming-total">
          <b className="grow">{t('upcoming.total')}</b>
          <span className="muted small">
            {t('upcoming.shares', { n: fmt.number(Number(u.shares), 0) })}
          </span>
          <b className="num">{fmt.money(amt(u.valueEur))}</b>
        </li>
      </ul>
      <p className="muted xsmall" data-testid="upcoming-basis">
        {priced && u.priceEur && u.priceDate
          ? t('upcoming.atPrice', {
              price: fmt.money(amt(u.priceEur)),
              date: fmt.date(u.priceDate),
            })
          : t('upcoming.atFile')}
        {u.unvalued > 0 && ` · ${t('upcoming.unvalued', { n: u.unvalued })}`}
      </p>
    </section>
  )
}
