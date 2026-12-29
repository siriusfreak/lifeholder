import { useQuery } from '@connectrpc/connect-query'
import { Link } from 'react-router'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import s from './freshness.module.css'
import { messages } from './i18n.ts'
import { SOURCES_PATH } from './links.ts'
import {
  ago,
  SourceHealthService,
  SourceKey,
  Status,
  sourceName,
  statusName,
  tsDate,
} from './queries.ts'

// The integrations each money page is built from (§9.58 «as of» stamps): balances and bookings
// come from the banks, holdings from IBKR, every non-EUR amount from the ECB fixings (§9.53).
export const NETWORTH_SOURCES: readonly SourceKey[] = [
  SourceKey.BANK,
  SourceKey.IBKR,
  SourceKey.ECB,
]
export const FORECAST_SOURCES: readonly SourceKey[] = [SourceKey.BANK, SourceKey.ECB]
export const BUDGET_SOURCES: readonly SourceKey[] = [SourceKey.BANK, SourceKey.ECB]

// FreshnessStamps is one quiet line under a page's title: how fresh the integrations behind the
// page's figures are («Банки: 3 часа назад · Курсы ЕЦБ: вчера»), a stale or failing one marked,
// linking to «Источники». Only integrations in the caller's view are listed (the spouse's bank is
// never named); nothing is shown while loading, on an error or when none of them is in view.
export function FreshnessStamps({
  sources,
  now = new Date(),
}: {
  sources: readonly SourceKey[]
  now?: Date
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const q = useQuery(SourceHealthService.method.getSourceFreshness, {}, { staleTime: 60_000 })
  const items = (q.data?.items ?? [])
    .filter((f) => sources.includes(f.source) && f.status !== Status.IDLE)
    .sort((a, b) => sources.indexOf(a.source) - sources.indexOf(b.source))
  if (items.length === 0) return null
  return (
    <p className={s.stamps} data-testid="freshness-stamps">
      <span>{t('stamp.label')}</span>{' '}
      {items.map((f, i) => {
        const name = sourceName(f.source)
        const source = t(`source.${name}`)
        const status = statusName(f.status)
        const warn = status === 'failing' || status === 'stale'
        const last = tsDate(f.lastSuccessAt)
        return (
          <span
            key={name}
            className={warn ? s.stampWarn : undefined}
            data-testid={`freshness-${name}`}
            data-status={status}
          >
            {i > 0 && ' · '}
            {last
              ? t('stamp.when', { source, when: ago(last, now, locale) })
              : t('stamp.never', { source })}
            {warn && ` (${t(status === 'failing' ? 'stamp.failing' : 'stamp.stale')})`}
          </span>
        )
      })}{' '}
      · <Link to={SOURCES_PATH}>{t('stamp.link')}</Link>
    </p>
  )
}
