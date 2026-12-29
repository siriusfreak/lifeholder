import { Navigate, useLocation } from 'react-router'

// An address Деньги had before its five tabs (PLAN §3 Этап 3) that now is a part of another page:
// the page with the parameters that open that part, the address's own query and hash kept.
export function MoveTo({
  pathname,
  set = {},
  hash,
}: {
  pathname: string
  set?: Readonly<Record<string, string>>
  hash?: string
}) {
  const location = useLocation()
  const params = new URLSearchParams(location.search)
  for (const [k, v] of Object.entries(set)) params.set(k, v)
  const search = params.toString()
  return (
    <Navigate
      replace
      to={{
        pathname,
        search: search ? `?${search}` : '',
        hash: hash ? `#${hash}` : location.hash,
      }}
    />
  )
}
