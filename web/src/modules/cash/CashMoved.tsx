import { Navigate, useLocation } from 'react-router'

// /money/cash (and /cash): the wallets are on Деньги → Счета now; ?new=1 opened the entry form,
// so it opens the cash sheet there.
export function CashMoved() {
  const { search } = useLocation()
  const params = new URLSearchParams(search)
  const add = params.has('new')
  params.delete('new')
  if (add) params.set('add', 'cash')
  const qs = params.toString()
  return (
    <Navigate
      replace
      to={{ pathname: '/money/accounts', search: qs ? `?${qs}` : '', hash: 'cash' }}
    />
  )
}
