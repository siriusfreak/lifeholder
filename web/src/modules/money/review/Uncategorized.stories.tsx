import { create } from '@bufbuild/protobuf'
import { createRouterTransport } from '@connectrpc/connect'
import { TransportProvider } from '@connectrpc/connect-query'
import type { Meta, StoryObj } from '@storybook/react-vite'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState } from 'react'
import { expect, waitFor, within } from 'storybook/test'
import { TransactionSchema } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import type { Categories } from '../shared.tsx'
import '../money.css'
import { type Decide, Uncategorized } from './Uncategorized.tsx'

// «Без категории» of «На проверке» at the widths a desktop gives it. The play checks what stage 3's
// review found: the date ran into the name («26.11.25Erika»: last year's dates carry the year) and
// the suggestion started at a different x on every row, pushed by that row's amount and buttons.

const NAMES: Record<string, string> = { food: 'Еда', 'housing.repair': 'Жильё · Ремонт' }

const cats: Categories = {
  list: [
    { key: 'food', name_de: 'Lebensmittel' },
    { key: 'housing', name_de: 'Wohnen' },
    { key: 'housing.repair', parent: 'housing', name_de: 'Reparatur' },
  ],
  name: (k) => (k ? (NAMES[k] ?? k) : ''),
  german: () => '',
}

const tx = (id: string, date: string, name: string, amount: string, suggestion?: string) =>
  create(TransactionSchema, {
    id,
    bookingDate: date,
    counterparty: name,
    accountName: 'Musterbank Giro',
    amount: { amount, currency: 'EUR' },
    needsReview: true,
    ...(suggestion ? { suggestedCategory: suggestion } : {}),
  })

// Last year's dates, so the short date carries its year; amounts and buttons of every width.
const items = [
  tx('t1', '2025-11-26', 'Erika Mustermann', '-4.20', 'food'),
  tx('t2', '2025-11-26', 'Muster GmbH', '-12345.67'),
  tx('t3', '2025-11-25', 'Anna', '1200.00', 'housing.repair'),
  tx('t4', '2025-11-24', 'Boris', '-89.90'),
]

const decide = { accept: async () => {}, set: async () => {}, busy: false } as unknown as Decide

function List({ width }: { width: number }) {
  const [deps] = useState(() => ({
    queryClient: new QueryClient({ defaultOptions: { queries: { retry: false } } }),
    transport: createRouterTransport(() => undefined),
  }))
  return (
    <QueryClientProvider client={deps.queryClient}>
      <TransportProvider transport={deps.transport}>
        <div style={{ width }}>
          <div className="money-page">
            <Uncategorized
              items={items}
              total={items.length}
              cats={cats}
              cursorId={null}
              selected={new Set()}
              onToggle={() => {}}
              onOpen={() => {}}
              onCursor={() => {}}
              onSkip={() => {}}
              onClear={() => {}}
              more={{ has: false, loading: false, load: () => {} }}
              decide={decide}
            />
          </div>
        </div>
      </TransportProvider>
    </QueryClientProvider>
  )
}

const VIEWPORTS = { wide: { name: 'Desktop 1920', styles: { width: '1920px', height: '700px' } } }

const meta = {
  title: 'Money/Review rows',
  component: List,
  parameters: { layout: 'padded', viewport: { options: VIEWPORTS, defaultViewport: 'wide' } },
} satisfies Meta<typeof List>

export default meta
type Story = StoryObj<typeof meta>

async function check(canvasElement: HTMLElement, withDate: boolean) {
  const canvas = within(canvasElement)
  const rows = await canvas.findAllByTestId('queue-row', {}, { timeout: 10_000 })
  await document.fonts.ready
  await waitFor(() => {
    expect(rows).toHaveLength(items.length)
    const lefts = new Set<number>()
    const amountRights = new Set<number>()
    for (const row of rows) {
      const cells = Array.from(row.children) as HTMLElement[]
      const [, date, name, suggestion, amount] = cells
      if (!date || !name || !suggestion || !amount) throw new Error('row cells')
      const nameBox = name.getBoundingClientRect()
      if (withDate) {
        // The date's text, not its box: a box narrower than its text lets the text run on.
        const text = document.createRange()
        text.selectNodeContents(date)
        expect(nameBox.left - text.getBoundingClientRect().right).toBeGreaterThanOrEqual(8)
      } else {
        expect(getComputedStyle(date).display).toBe('none')
      }
      lefts.add(Math.round(suggestion.getBoundingClientRect().left))
      amountRights.add(Math.round(amount.getBoundingClientRect().right))
    }
    // Every row's suggestion starts, and its amount ends, where the others' do.
    expect([...lefts]).toHaveLength(1)
    expect([...amountRights]).toHaveLength(1)
  })
}

// The page's column at 1440 and 1280 without a drawer, and at 1440 with one docked (the date
// column gives way below 900px).
export const Column1440: Story = {
  args: { width: 1440 - 232 - 64 },
  play: ({ canvasElement }) => check(canvasElement, true),
}

export const Column1280: Story = {
  args: { width: 1280 - 232 - 64 },
  play: ({ canvasElement }) => check(canvasElement, true),
}

export const Docked1440: Story = {
  args: { width: 1440 - 232 - 440 - 64 },
  play: ({ canvasElement }) => check(canvasElement, false),
}
