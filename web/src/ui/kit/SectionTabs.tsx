import { type ReactNode, useLayoutEffect, useRef } from 'react'
import { Link, NavLink, type To, useLocation } from 'react-router'
import { useScrollHint } from './scrollHint.ts'
import './Tabs.css'

// SectionTabs lives apart from Tabs.tsx: it is plain links, and the shell shows it on every page,
// so it must not pull React Aria's tabs into the main bundle.

export function TabCount({
  n,
  attn,
}: {
  n: number | string | undefined
  attn: boolean | undefined
}) {
  if (n === undefined) return null
  return (
    <span className="kit-tabs-count" data-attn={attn ? '' : undefined}>
      {n}
    </span>
  )
}

export interface SectionTab {
  id: string
  label: ReactNode
  to: To
  // Active only on exactly this path (the hub's index tab).
  end?: boolean
  count?: number | string
  attn?: boolean
  // Set by a caller that knows better than the link's own path which section is current (a hub
  // tab that groups several pages); the link's path decides when absent.
  current?: boolean
  testId?: string
}

// The sections of a hub, each its own route (ds.css hub tabs): links in a nav, the current one
// marked aria-current="page". Links, not role=tab: each one is a page with its own address.
export function SectionTabs({
  label,
  items,
  size = 'md',
  end,
}: {
  label: string
  items: readonly SectionTab[]
  size?: 'sm' | 'md'
  end?: ReactNode
}) {
  const list = useRef<HTMLDivElement>(null)
  const { pathname } = useLocation()
  const currentId = items.find((x) => x.current)?.id
  // On a phone the strip scrolls: bring the current tab into it, or nothing on screen says which
  // page this is. When the page or the strip's width changes, so a re-render does not undo the
  // person's scroll.
  // biome-ignore lint/correctness/useExhaustiveDependencies: pathname and currentId are the trigger.
  useLayoutEffect(() => {
    const strip = list.current
    scrollToCurrent(strip)
    // The strip narrows once the end action (a lazy «Настроить») arrives: scroll again then.
    if (!strip || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => scrollToCurrent(strip))
    ro.observe(strip)
    return () => ro.disconnect()
  }, [pathname, currentId])
  useScrollHint(list, undefined, items.length)
  return (
    <nav aria-label={label} className="kit-tabs-bar" data-size={size}>
      <div className="kit-tabs-list" ref={list}>
        {items.map((item) =>
          item.current === undefined ? (
            <NavLink
              key={item.id}
              to={item.to}
              end={item.end ?? false}
              className="kit-tabs-tab"
              data-testid={item.testId}
            >
              {item.label}
              <TabCount n={item.count} attn={item.attn} />
            </NavLink>
          ) : (
            <Link
              key={item.id}
              to={item.to}
              aria-current={item.current ? 'page' : undefined}
              className="kit-tabs-tab"
              data-testid={item.testId}
            >
              {item.label}
              <TabCount n={item.count} attn={item.attn} />
            </Link>
          ),
        )}
      </div>
      {end && <div className="kit-tabs-end">{end}</div>}
    </nav>
  )
}

// scrollToCurrent scrolls the strip, and only the strip (scrollIntoView would move the page too),
// so the aria-current tab is wholly visible, centred when it was out of view.
export function scrollToCurrent(strip: HTMLElement | null) {
  const tab = strip?.querySelector<HTMLElement>('[aria-current="page"]')
  if (!strip || !tab) return
  const box = strip.getBoundingClientRect()
  const r = tab.getBoundingClientRect()
  if (r.left >= box.left && r.right <= box.right) return
  const left = strip.scrollLeft + (r.left - box.left) - (box.width - r.width) / 2
  strip.scrollLeft = Math.max(0, left)
}
