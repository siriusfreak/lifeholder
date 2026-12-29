import { Navigate, useLocation, useParams } from 'react-router'
import { useT } from '../../i18n/I18nProvider.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { messages } from './i18n.ts'
import { defaultYear, legacyTarget } from './paths.ts'
import { useTaxYears } from './rpc.ts'

// /papers/tax, /papers/tax/:year, the old ?view= addresses (/tax?year=2025&view=items&item=…, which
// app/legacy.ts brings here) and /nebenkosten: once the years are known, the page they mean.
export function TaxRedirect() {
  const t = useT(messages)
  const { year } = useParams()
  const { pathname, search, hash, state } = useLocation()
  const years = useTaxYears()
  if (years.isPending) return <Skeleton rows={6} label={t('load.loading')} />
  if (years.isError) return <ErrorState error={years.error} onRetry={() => void years.refetch()} />
  const list = years.data.years
  const fallback = defaultYear(list)
  if (fallback === undefined) {
    return <EmptyState title={t('years.none')} message={t('years.noneHint')} />
  }
  const p = new URLSearchParams(search)
  if (year && !p.has('year')) p.set('year', year)
  if (pathname === '/nebenkosten' && !p.has('view')) p.set('view', 'nebenkosten')
  const to = legacyTarget(
    p.toString(),
    list.map((y) => y.year),
    fallback,
  )
  return <Navigate replace to={`${to}${hash}`} state={state} />
}
