import { create } from '@bufbuild/protobuf'
import { createRouterTransport } from '@connectrpc/connect'
import { TransportProvider } from '@connectrpc/connect-query'
import type { Meta, StoryObj } from '@storybook/react-vite'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { expect, waitFor, within } from 'storybook/test'
import { ScopeProvider } from '../../../app/scope.tsx'
import { type Account, AccountSchema } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import {
  ListSavedViewsResponseSchema,
  SavedViewService,
} from '../../../gen/lifeholder/finance/v1/views_pb.ts'
import type { Categories } from '../shared.tsx'
import { useTxParams } from '../useTxParams.ts'
import { TxFilterBar } from './TxFilterBar.tsx'
import '../money.css'

// The filter bar of «Транзакции» at the widths it gets on a desktop with a record docked: the
// page's column is the window minus the 232px sidebar, the drawer (440px for a booking, up to 480px
// for other records, 400px for «Помощник») and the 2×32px padding of .main. The play checks what
// stage 3's screenshots showed broken: at 1280 the bar took four rows. It keeps to two, nothing
// leaves the page and no control overlaps another.

const accounts: Account[] = [
  create(AccountSchema, { id: 'a1', name: 'Musterbank Giro', iban: 'DE02120300000000202051' }),
  create(AccountSchema, { id: 'a2', name: 'Tagesgeld', iban: 'DE02500105170137075030' }),
]

const NAMES: Record<string, string> = {
  housing: 'Жильё',
  'housing.repair': 'Жильё · Ремонт',
  food: 'Еда',
}

const cats: Categories = {
  list: [
    { key: 'housing', name_de: 'Wohnen' },
    { key: 'housing.repair', parent: 'housing', name_de: 'Reparatur' },
    { key: 'food', name_de: 'Lebensmittel' },
  ],
  name: (k) => (k ? (NAMES[k] ?? k) : ''),
  german: () => '',
}

function Bar({ account }: { account?: boolean | undefined }) {
  const tp = useTxParams()
  const [help, setHelp] = useState(false)
  // Once, on mount: the setter is a new function after every write.
  const set = useRef(false)
  const { setFilter } = tp
  useEffect(() => {
    if (account && !set.current) {
      set.current = true
      setFilter('account', 'a1')
    }
  }, [account, setFilter])
  return (
    <TxFilterBar
      tp={tp}
      cats={cats}
      accounts={accounts}
      searchRef={() => {}}
      helpOpen={help}
      onHelpOpen={setHelp}
    />
  )
}

function Page({ width, account }: { width: number; account?: boolean | undefined }) {
  const [deps] = useState(() => ({
    queryClient: new QueryClient({ defaultOptions: { queries: { retry: false } } }),
    transport: createRouterTransport(({ service }) => {
      service(SavedViewService, {
        listSavedViews: () => create(ListSavedViewsResponseSchema, {}),
      })
    }),
  }))
  return (
    <QueryClientProvider client={deps.queryClient}>
      <TransportProvider transport={deps.transport}>
        <ScopeProvider>
          <div style={{ width, outline: '1px dashed var(--line)' }}>
            <div className="money-page" data-testid="money-column">
              <Bar account={account} />
            </div>
          </div>
        </ScopeProvider>
      </TransportProvider>
    </QueryClientProvider>
  )
}

const VIEWPORTS = { wide: { name: 'Desktop 1920', styles: { width: '1920px', height: '600px' } } }

const meta = {
  title: 'Money/Filter bar',
  component: Page,
  parameters: { layout: 'padded', viewport: { options: VIEWPORTS, defaultViewport: 'wide' } },
} satisfies Meta<typeof Page>

export default meta
type Story = StoryObj<typeof meta>

const SIDEBAR = 232
const PADDING = 64
const column = (window: number, drawer: number) => window - SIDEBAR - drawer - PADDING

// The controls as laid out: the leaves under the bar's display: contents and flex wrappers (the
// end slot's views and density toggle count one each).
function controls(root: HTMLElement): HTMLElement[] {
  const out: HTMLElement[] = []
  const walk = (el: HTMLElement) => {
    for (const c of Array.from(el.children) as HTMLElement[]) {
      const cs = getComputedStyle(c)
      if (cs.display === 'none') continue
      const box = c.getBoundingClientRect()
      const wrapper = cs.display === 'contents' || c.classList.contains('ui-filter-bar-end')
      if (wrapper) walk(c)
      else if (box.width > 0 && box.height > 0) out.push(c)
    }
  }
  walk(root)
  return out
}

function rows(items: { r: DOMRect }[]): number {
  const sorted = [...items].sort((a, b) => a.r.top - b.r.top)
  let count = 0
  let bottom = Number.NEGATIVE_INFINITY
  for (const { r } of sorted) {
    if (r.top >= bottom - 1) {
      count++
      bottom = r.bottom
    } else bottom = Math.max(bottom, r.bottom)
  }
  return count
}

async function check(canvasElement: HTMLElement, maxRows: number) {
  const canvas = within(canvasElement)
  const slow = { timeout: 10_000 }
  await canvas.findByTestId('money-filters', {}, slow)
  await document.fonts.ready
  const page = canvas.getByTestId('money-column')
  const bar = canvas.getByTestId('money-filters')
  await waitFor(() => {
    const box = page.getBoundingClientRect()
    const items = controls(bar).map((el) => ({ el, r: el.getBoundingClientRect() }))
    expect(items.length).toBeGreaterThanOrEqual(5)
    const what = (el: HTMLElement) => el.outerHTML.slice(0, 100)
    for (const { el, r } of items) {
      expect(r.left, what(el)).toBeGreaterThanOrEqual(box.left - 0.5)
      expect(r.right, what(el)).toBeLessThanOrEqual(box.right + 0.5)
    }
    for (const [i, a] of items.entries()) {
      for (const b of items.slice(i + 1)) {
        const overlap =
          Math.min(a.r.right, b.r.right) - Math.max(a.r.left, b.r.left) > 0.5 &&
          Math.min(a.r.bottom, b.r.bottom) - Math.max(a.r.top, b.r.top) > 0.5
        expect(overlap, `${what(a.el)} × ${what(b.el)}`).toBe(false)
      }
    }
    const layout = items
      .map(
        ({ el, r }) =>
          `${el.className || el.tagName}@${Math.round(r.left - box.left)},${Math.round(r.top - box.top)} w${Math.round(r.width)}`,
      )
      .join(' | ')
    expect(rows(items), layout).toBeLessThanOrEqual(maxRows)
  }, slow)
}

// A booking docked (440px) at 1280, 1366 and 1440.
export const Docked1280: Story = {
  args: { width: column(1280, 440) },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

export const Docked1366: Story = {
  args: { width: column(1366, 440) },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

export const Docked1440: Story = {
  args: { width: column(1440, 440) },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

// The widest record drawer (480px) and «Помощник» (400px) at 1280.
export const DockedWide1280: Story = {
  args: { width: column(1280, 480) },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

export const Assistant1280: Story = {
  args: { width: column(1280, 400) },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

// A filter set: its chip stays in the row beside «Фильтры».
export const DockedFiltered1280: Story = {
  args: { width: column(1280, 440), account: true },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

export const DockedFiltered1440: Story = {
  args: { width: column(1440, 440), account: true },
  play: ({ canvasElement }) => check(canvasElement, 2),
}

// No drawer: the column of a 1280 and a 1440 window keeps the bar to one row.
export const Column1280: Story = {
  args: { width: column(1280, 0) },
  play: ({ canvasElement }) => check(canvasElement, 1),
}

export const Column1440: Story = {
  args: { width: column(1440, 0), account: true },
  play: ({ canvasElement }) => check(canvasElement, 1),
}
