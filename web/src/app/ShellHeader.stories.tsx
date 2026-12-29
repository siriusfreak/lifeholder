import { create } from '@bufbuild/protobuf'
import { createRouterTransport } from '@connectrpc/connect'
import { TransportProvider } from '@connectrpc/connect-query'
import type { Meta, StoryObj } from '@storybook/react-vite'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState } from 'react'
import { expect, waitFor, within } from 'storybook/test'
import {
  IdentityService,
  Locale,
  MeSchema,
  Role,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { defineMessages } from '../i18n/messages.ts'
import { SearchPaletteProvider } from '../modules/search/SearchPalette.tsx'
import { AssistantProvider } from './assistant.tsx'
import { defineModule } from './module.ts'
import { NavProvider } from './nav.tsx'
import { PrivacyProvider } from './privacy.tsx'
import { ShellHeader } from './ShellHeader.tsx'
import { ScopeProvider } from './scope.tsx'

// The shell header at the widths it gets on a desktop: the whole column, and the column beside a
// docked panel (ui/Drawer.tsx docks from 1280px; the column is the window minus the 232px sidebar
// minus the drawer, 400px for «Помощник», up to 480px for a record). The play checks what the
// screenshots of stage 2 showed broken: the current page's name is not cut («Т…») and no control
// overlaps the next one («Добавить» over the profile).

const me = create(MeSchema, {
  id: '00000000-0000-0000-0000-000000000001',
  email: 'anna@example.test',
  displayName: 'Anna',
  locale: Locale.RU,
  role: Role.OWNER,
  household: {
    id: '00000000-0000-0000-0000-0000000000aa',
    name: 'Muster',
    historyStart: '2025-01-01',
    members: [
      {
        id: '00000000-0000-0000-0000-000000000001',
        email: 'anna@example.test',
        displayName: 'Anna',
        role: Role.OWNER,
        isMe: true,
      },
    ],
  },
})

// «Деньги › Транзакции» with the Мои / Общие / Все switcher: the widest header there is.
const money = defineModule({
  id: 'money',
  messages: defineMessages({ ru: { t: 'Транзакции' }, en: { t: 'Transactions' } }),
  navLabelKey: 't',
  icon: 'wallet',
  hub: 'money',
  order: 10,
  path: '/',
  scope: 'scoped',
  tabs: [{ id: 'tx', labelKey: 't', path: '/', end: true }],
  routes: [],
  eventKinds: {},
})

// «План и капитал › Анализ › Комиссии и проценты»: the longest trail, a group's section.
const fees = defineModule({
  id: 'fees',
  messages: defineMessages({
    ru: { t: 'Комиссии и проценты', x: 'Цены' },
    en: { t: 'Fees and interest', x: 'Prices' },
  }),
  navLabelKey: 't',
  icon: 'plan',
  hub: 'plan',
  order: 10,
  path: '/',
  scope: 'scoped',
  tabs: [
    { id: 'fees', labelKey: 't', path: '/', end: true, group: 'analysis' },
    { id: 'prices', labelKey: 'x', path: '/prices', group: 'analysis' },
  ],
  routes: [],
  eventKinds: {},
})

const TRAILS = { short: [money], long: [fees] } as const
const CURRENT = { short: 'Транзакции', long: 'Комиссии и проценты' } as const

function Shell({ width, trail = 'short' }: { width: number; trail?: keyof typeof TRAILS }) {
  const [deps] = useState(() => ({
    queryClient: new QueryClient({ defaultOptions: { queries: { retry: false } } }),
    transport: createRouterTransport((router) =>
      router.service(IdentityService, {
        getMe: () => ({ me }),
        getShellPrefs: () => ({ shellPrefs: { pinned: [], hidden: [], saved: false } }),
      }),
    ),
  }))
  return (
    <QueryClientProvider client={deps.queryClient}>
      <TransportProvider transport={deps.transport}>
        <PrivacyProvider>
          {() => (
            <ScopeProvider>
              <NavProvider modules={TRAILS[trail]}>
                <AssistantProvider>
                  <SearchPaletteProvider>
                    <div style={{ width, outline: '1px dashed var(--line)' }}>
                      <ShellHeader />
                    </div>
                  </SearchPaletteProvider>
                </AssistantProvider>
              </NavProvider>
            </ScopeProvider>
          )}
        </PrivacyProvider>
      </TransportProvider>
    </QueryClientProvider>
  )
}

// Wide enough for every column below; above 760px, so the phone header (Shell.module.css) is off.
const VIEWPORTS = { wide: { name: 'Desktop 1920', styles: { width: '1920px', height: '900px' } } }

const meta = {
  title: 'Shell/Header',
  component: Shell,
  parameters: { layout: 'fullscreen', viewport: { options: VIEWPORTS, defaultViewport: 'wide' } },
} satisfies Meta<typeof Shell>

export default meta
type Story = StoryObj<typeof meta>

// The header's controls as laid out: its row's children and those of its display: contents slots,
// the hidden and empty ones (the phone title, the spacer) left out.
function laidOut(header: HTMLElement): HTMLElement[] {
  const out: HTMLElement[] = []
  const walk = (el: HTMLElement) => {
    for (const c of Array.from(el.children) as HTMLElement[]) {
      const cs = getComputedStyle(c)
      if (cs.display === 'contents') walk(c)
      else if (cs.display !== 'none' && c.getBoundingClientRect().width > 0 && c.childNodes.length)
        out.push(c)
    }
  }
  walk(header.firstElementChild as HTMLElement)
  return out
}

async function check(
  canvasElement: HTMLElement,
  compact: boolean,
  trail: keyof typeof TRAILS = 'short',
  folded?: string,
) {
  const canvas = within(canvasElement)
  const header = canvas.getByTestId('shell-header')
  // The lazy controls are in: quick add, the scope switcher and the profile (once «me» answers).
  // (Generous bounds: the whole storybook project runs in parallel with the unit tests.)
  const slow = { timeout: 10_000 }
  const add = await canvas.findByRole('button', { name: 'Быстро добавить' }, slow)
  await canvas.findByTestId('scope-switcher', {}, slow)
  await canvas.findByRole('button', { name: /Anna/ }, slow)
  await document.fonts.ready
  await waitFor(() => {
    const box = header.getBoundingClientRect()
    const items = laidOut(header)
      .map((el) => ({ el, r: el.getBoundingClientRect() }))
      .sort((a, b) => a.r.left - b.r.left)
    expect(items.length).toBeGreaterThanOrEqual(7)
    for (const [i, { el, r }] of items.entries()) {
      expect(r.left, el.outerHTML.slice(0, 80)).toBeGreaterThanOrEqual(box.left - 0.5)
      expect(r.right, el.outerHTML.slice(0, 80)).toBeLessThanOrEqual(box.right + 0.5)
      const next = items[i + 1]
      if (next) expect(r.right, el.outerHTML.slice(0, 80)).toBeLessThanOrEqual(next.r.left + 0.5)
    }
  }, slow)
  // The place's name is whole, not «Т…».
  // (The text's own width against its box: scrollWidth rounds a cut of a fraction of a pixel away,
  // and that fraction is enough for the ellipsis.)
  const current = within(header).getByText(CURRENT[trail])
  const text = document.createRange()
  text.selectNodeContents(current)
  expect(text.getBoundingClientRect().width).toBeLessThanOrEqual(
    current.getBoundingClientRect().width + 0.01,
  )
  // No crumb is cut either: a trail too long for the row folds into «…» (first the sections
  // between the hub and the page, then the hub too), whose tooltip names what it hides.
  const fold = within(header).queryByTestId('crumbs-fold')
  for (const el of Array.from(header.querySelectorAll<HTMLElement>('nav [title]'))) {
    if (el === fold || el.getBoundingClientRect().width === 0) continue
    const r = document.createRange()
    r.selectNodeContents(el)
    expect(r.getBoundingClientRect().width, el.title).toBeLessThanOrEqual(
      el.getBoundingClientRect().width + 0.01,
    )
  }
  if (folded === undefined) expect(fold).toBeNull()
  else {
    expect(fold).toBeVisible()
    expect(fold).toHaveAttribute('title', folded)
    expect(fold).toHaveTextContent(folded)
  }
  // Search and «Добавить» turn into icons, still named.
  const search = canvas.getByRole('button', { name: /^Поиск или вопрос агенту/ })
  const searchText = within(search).getByText('Поиск или вопрос агенту')
  const addText = within(add).getByText('Добавить')
  if (compact) {
    expect(searchText).not.toBeVisible()
    expect(addText).not.toBeVisible()
    // Icon buttons: about square.
    expect(add.getBoundingClientRect().width).toBeLessThanOrEqual(36)
    expect(search.getBoundingClientRect().width).toBeLessThanOrEqual(36)
  } else {
    expect(searchText).toBeVisible()
    expect(addText).toBeVisible()
  }
}

// No panel: the column of a 1440px window.
export const FullColumn: Story = {
  args: { width: 1440 - 232 },
  play: ({ canvasElement }) => check(canvasElement, false),
}

// The column of a 1280px window without a panel: the widest header still fits as it is.
export const Column1280: Story = {
  args: { width: 1280 - 232 },
  play: ({ canvasElement }) => check(canvasElement, false),
}

// «Помощник» docked at 1920 and 1680.
export const Docked1920: Story = {
  args: { width: 1920 - 232 - 400 },
  play: ({ canvasElement }) => check(canvasElement, false),
}

export const Docked1680: Story = {
  args: { width: 1680 - 232 - 400 },
  play: ({ canvasElement }) => check(canvasElement, false),
}

// At 1440 and below the search and «Добавить» are icons.
export const Docked1440: Story = {
  args: { width: 1440 - 232 - 400 },
  play: ({ canvasElement }) => check(canvasElement, true),
}

export const Docked1366: Story = {
  args: { width: 1366 - 232 - 400 },
  play: ({ canvasElement }) => check(canvasElement, true),
}

export const Docked1280: Story = {
  args: { width: 1280 - 232 - 400 },
  play: ({ canvasElement }) => check(canvasElement, true),
}

// The widest record drawer (480px) docked in the narrowest window that docks.
export const DockedRecord1280: Story = {
  args: { width: 1280 - 232 - 480 },
  play: ({ canvasElement }) => check(canvasElement, true),
}

// The longest trail: whole in a free column and beside «Помощник» at 1440; in a column where the
// hub and the page fit but not the section between, that section folds into «…»; beside
// «Помощник» at 1280 the hub folds in too, and the page keeps its whole name. A «…» names what it
// hides in its tooltip.
export const LongTrail: Story = {
  args: { width: 1920 - 232, trail: 'long' },
  play: ({ canvasElement }) => check(canvasElement, false, 'long'),
}

export const LongTrailDocked1440: Story = {
  args: { width: 1440 - 232 - 400, trail: 'long' },
  play: ({ canvasElement }) => check(canvasElement, true, 'long'),
}

export const LongTrailFoldsSection: Story = {
  args: { width: 750, trail: 'long' },
  play: ({ canvasElement }) => check(canvasElement, true, 'long', 'Анализ'),
}

export const LongTrailDocked1280: Story = {
  args: { width: 1280 - 232 - 400, trail: 'long' },
  play: ({ canvasElement }) => check(canvasElement, true, 'long', 'План и капитал › Анализ'),
}
