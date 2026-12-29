import { type ReactNode, useEffect, useRef } from 'react'
import { NavLink, type To, useLocation } from 'react-router'
import './TabBar.css'

export interface TabBarItem {
  to: To
  label: string
  count?: number | undefined
  countTone?: 'muted' | 'amber'
  testId?: string
  end?: boolean
}

// Section tabs under the page title: underline tabs (links, so Back works), optional count badges,
// page actions on the right. On narrow screens the tabs scroll and keep the active one in view.
export function TabBar({
  label,
  items,
  actions,
  testId,
}: {
  label: string
  items: readonly TabBarItem[]
  actions?: ReactNode
  testId?: string
}) {
  const navRef = useRef<HTMLElement>(null)
  const { pathname } = useLocation()
  // biome-ignore lint/correctness/useExhaustiveDependencies: re-run when the route changes the active tab.
  useEffect(() => {
    const active = navRef.current?.querySelector<HTMLElement>('[aria-current="page"]')
    active?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [pathname])
  return (
    <div className="ui-tab-bar-bar">
      <nav ref={navRef} className="ui-tab-bar-tabs" aria-label={label} data-testid={testId}>
        {items.map((it) => (
          <NavLink
            key={it.testId ?? String(it.to)}
            to={it.to}
            end={it.end ?? false}
            className="ui-tab-bar-tab"
            data-testid={it.testId}
          >
            {it.label}
            {it.count ? (
              <span className="ui-tab-bar-count" data-tone={it.countTone}>
                {it.count}
              </span>
            ) : null}
          </NavLink>
        ))}
      </nav>
      {actions && <div className="ui-tab-bar-actions">{actions}</div>}
    </div>
  )
}
