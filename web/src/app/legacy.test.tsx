import { screen, waitFor } from '@testing-library/react'
import { matchRoutes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { routes as visualRoutes } from '../../e2e/visual/routes.ts'
import { modules } from '../modules/registry.ts'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import { currentUrl, LEGACY_PREFIXES, legacyPathname } from './legacy.ts'
import { links } from './links.ts'
import { buildRoutes } from './routes.tsx'

setupMswServer()

// Every page address the app answered before the hubs (stage 1, commit 366796c): each module's
// routes, their sub-tabs, and the record links the server writes into Ref.url, notifications and
// citations. They must keep answering (ARCH-V2 §5.5: at least a year).
const BEFORE: readonly string[] = [
  '/',
  '/today',
  '/inbox',
  '/inbox/receipts',
  '/inbox/orders',
  '/inbox/offers',
  '/inbox/invoices',
  '/inbox/all',
  '/inbox/shipments',
  '/tasks',
  '/comments',
  '/deadlines',
  '/money',
  '/money/receipts',
  '/money/review',
  '/money/categories',
  '/money/stories',
  '/money/accounts',
  '/money/forecast',
  '/money/rules',
  '/money/views',
  '/cash',
  '/settle',
  '/budget',
  '/review',
  '/networth',
  '/receivables',
  '/fees',
  '/prices',
  '/subscriptions',
  '/subscriptions/contracts',
  '/rent',
  '/utilities',
  '/warranty',
  '/dunning',
  '/inventory',
  '/tax',
  '/nebenkosten',
  '/invest',
  '/pension',
  '/documents',
  '/documents/0b5c6a3e-1111-4222-8333-944445555666',
  '/capture',
  '/capture/share',
  '/cases',
  '/retention',
  '/share',
  '/papers/share',
  '/export',
  '/health',
  '/permits',
  '/emergency',
  '/chat',
  '/pipelines',
  '/pipelines/proposals',
  '/pipelines/runs',
  '/health-sources',
  '/llm-log',
  '/settings',
  // Record links the server builds (internal/*/resolver.go, tools.go, notify/texts.go).
  '/money?tx=t1',
  '/money/accounts',
  '/tasks?task=t1',
  '/cases?case=c1',
  '/subscriptions?sub=s1',
  '/documents?filter=payroll&doc=d1',
  '/tax?year=2025&finding=f1',
  '/tax?year=2025&view=items&item=i1',
  '/inbox/all?email=e1',
  '/inbox/receipts?extraction=x1',
  '/inbox/shipments?shipment=p1',
  '/warranty?return=r1',
  '/invest?account=a1',
  '/invest?view=events&event=e1',
  '/fees',
  '/dunning',
]

const tree = buildRoutes(modules)

interface Resolved {
  path: string
  hops: number
}

// Follows the redirects of the route tree from a path to the page that answers it; throws when
// the path ends on «not found» or loops.
function resolve(url: string): Resolved {
  let path = url.split(/[?#]/)[0] ?? url
  for (let hops = 0; hops < 5; hops++) {
    const matches = matchRoutes(tree, path)
    const leaf = matches?.at(-1)?.route
    if (!leaf) throw new Error(`${url}: no route`)
    if (leaf.path === '*') throw new Error(`${url}: not found at ${path}`)
    const handle = leaf.handle as { legacy?: boolean; hubRoot?: string } | undefined
    if (handle?.legacy) {
      const next = legacyPathname(path)
      if (next === null) throw new Error(`${url}: a redirect route without a target`)
      path = next
    } else if (handle?.hubRoot) path = handle.hubRoot
    else return { path, hops }
  }
  throw new Error(`${url}: redirect loop`)
}

describe('old addresses', () => {
  it('every path from before the hubs still opens a page', () => {
    const failures: string[] = []
    for (const p of BEFORE) {
      try {
        resolve(p)
      } catch (e) {
        failures.push(String(e))
      }
    }
    expect(failures).toEqual([])
  })

  it('every route of the screenshot run opens a page, in one redirect at most', () => {
    const list = visualRoutes('0b5c6a3e-1111-4222-8333-944445555666').filter(
      (r) => r.name !== 'not_found',
    )
    for (const r of list) expect(resolve(r.path).hops, r.path).toBeLessThanOrEqual(1)
  })

  it('maps the old prefixes, segment by segment, the longest first', () => {
    expect(legacyPathname('/today')).toBe('/')
    expect(legacyPathname('/status')).toBe('/')
    expect(legacyPathname('/review')).toBe('/money/analysis')
    expect(legacyPathname('/money/forecast')).toBe('/plan/forecast')
    expect(legacyPathname('/money/review')).toBeNull()
    expect(legacyPathname('/health-sources')).toBe('/system/sources')
    expect(legacyPathname('/health')).toBe('/papers/health')
    expect(legacyPathname('/healthy')).toBeNull()
    expect(legacyPathname('/documents/d1')).toBe('/papers/documents/d1')
    // The share links are a subpage of «Документы» since stage 6.
    expect(legacyPathname('/share')).toBe('/papers/documents/links')
    expect(legacyPathname('/papers/share')).toBe('/papers/documents/links')
    expect(legacyPathname('/pipelines/runs')).toBe('/system/automation/runs')
    expect(currentUrl('/tasks?task=t1#x')).toBe('/papers/tasks?task=t1#x')
    expect(currentUrl('/money?tx=t1')).toBe('/money?tx=t1')
    expect(currentUrl('https://example.de/tasks')).toBe('https://example.de/tasks')
    // Every old prefix is distinct and none is a page of its own today.
    const froms = LEGACY_PREFIXES.map(([f]) => f)
    expect(new Set(froms).size).toBe(froms.length)
  })

  it('redirects in the app, keeping the query, the hash and the history clean', async () => {
    const { router } = renderApp({ path: '/review?period=2026-10#top' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/money/analysis'))
    expect(router.state.location.search).toBe('?period=2026-10')
    expect(router.state.location.hash).toBe('#top')
    expect(router.state.historyAction).toBe('REPLACE')
    await waitFor(() =>
      expect(screen.getByTestId('hub-money')).toHaveAttribute('aria-current', 'page'),
    )
  })

  it('opens a hub root on its first tab', async () => {
    const { router } = renderApp({ path: '/plan?scope=mine' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/budget'))
    expect(router.state.location.search).toBe('?scope=mine')
  })

  // The payroll left the documents' filter for «План и капитал → Доходы» (stage 5): the old
  // filter, the server's payslip links (/documents?filter=payroll&doc=) and a payslip's ?open=
  // land there, with their year and scope.
  it('opens the old payroll filter and payslip links on «Доходы»', async () => {
    for (const [path, search] of [
      // ?doc= stays: «Доходы» opens the payslip of that document.
      ['/documents?filter=payroll&doc=d1&year=2025', '?year=2025&doc=d1'],
      ['/papers/documents?filter=payroll&year=2025', '?year=2025'],
    ] as const) {
      const { router, unmount } = renderApp({ path })
      await waitFor(() => expect(router.state.location.pathname).toBe('/plan/income'))
      expect(router.state.location.search).toBe(search)
      expect(router.state.historyAction).toBe('REPLACE')
      expect(await screen.findByTestId('income-page')).toBeInTheDocument()
      unmount()
    }
    const { router } = renderApp({ path: '/papers/documents?filter=payroll&scope=mine' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/income'))
    expect(router.state.location.search).toBe('?scope=mine')
    expect(links.record('payslip', 'p1')).toBe('/plan/income?open=payslip%3Ap1')
  })

  it('shows the hub «План и капитал» in its order, «Доходы» before «Расчёты между нами»', async () => {
    renderApp({ path: '/plan/income' })
    await screen.findByTestId('income-page')
    const bar = screen.getByRole('navigation', { name: /^Разделы: / })
    const names = Array.from(bar.querySelectorAll('a[data-testid^="hub-tab-"]')).map((a) =>
      a.textContent?.trim(),
    )
    expect(names).toEqual([
      'Бюджет',
      'Прогноз',
      'Капитал',
      'Инвестиции',
      'Пенсия',
      'Доходы',
      'Расчёты между нами',
    ])
  })

  it('opens a record from ?open=kind:id on its page', async () => {
    const { router } = renderApp({ path: '/papers/tax?open=broker_account:a1&scope=mine' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/invest'))
    const params = new URLSearchParams(router.state.location.search)
    expect(params.get('account')).toBe('a1')
    expect(params.get('scope')).toBe('mine')
    expect(params.has('open')).toBe(false)
  })
})
