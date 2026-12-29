import './money.css'
import { Navigate, Outlet, useLocation } from 'react-router'
import { MONEY_TABS, type MoneyTab, tabPath } from './links.ts'
import { MoneyHeader } from './MoneyHeader.tsx'

export { MONEY_TABS, type MoneyTab, tabPath } from './links.ts'

// ?view= means a saved view only on /money/views. Elsewhere in Money it is a link written for
// another page: a section name goes to that section, «overview» to the month overview (Анализ),
// and anything else is taken for a saved view's id. null: nothing to redirect.
export function legacyViewTarget(pathname: string, search: string): string | null {
  const params = new URLSearchParams(search)
  const view = params.get('view')
  if (!view || pathname.replace(/\/+$/, '') === '/money/views') return null
  params.delete('view')
  let path: string
  if (view === 'overview') path = '/money/analysis'
  else if ((MONEY_TABS as readonly string[]).includes(view)) path = tabPath(view as MoneyTab)
  else {
    path = tabPath('views')
    params.set('view', view)
  }
  const qs = params.toString()
  return `${path}${qs ? `?${qs}` : ''}`
}

// Money.dc.html: the header (title, «Добавить данные») above the sections, which are the hub's
// tabs in the shell. .money-page is a size container, so the table and filter layout follow the
// width the page really has (the sidebar and a docked drawer take part of the viewport).
export function MoneyLayout() {
  const { pathname, search } = useLocation()
  const legacy = legacyViewTarget(pathname, search)
  if (legacy !== null) return <Navigate to={legacy} replace />
  return (
    <div className="money-page">
      <MoneyHeader />
      <Outlet />
    </div>
  )
}
