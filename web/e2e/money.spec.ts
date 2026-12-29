import { expect, type Page, test } from '@playwright/test'

// Деньги against a running instance (make visual with VISUAL_KEEP=1, or make run-dev with the demo
// seed): Транзакции's filters write the URL and narrow the list, a row opens its RecordDrawer at
// ?open=transaction:<id> with its tabs, an old ?tx= link is rewritten; «На проверке» is one queue
// with kind chips and J/K/X; Анализ, the cash sheet and «⚙ Настроить» open; and on a phone
// (360 and 390) no page has sideways scroll.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e money
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const params = (page: Page) => new URL(page.url()).searchParams

async function openList(page: Page, path = '/money?period=all') {
  await page.goto(path)
  await expect(page.getByTestId('tx-table')).toBeVisible()
  await expect(page.getByTestId('tx-row').first()).toBeVisible()
}

test('filters: search, account chip and reset narrow the list and live in the URL', async ({
  page,
}) => {
  await openList(page)
  const before = await page.getByTestId('tx-row').count()

  // / focuses the search; the typed text lands in ?q= after the pause.
  await page.keyboard.press('/')
  await expect(page.getByTestId('filter-search')).toBeFocused()
  await page.keyboard.type('REWE')
  await expect.poll(() => params(page).get('q')).toBe('REWE')
  await expect(page.getByTestId('tx-row').first()).toContainText(/REWE/i)
  const rows = page.getByTestId('tx-row')
  for (const text of await rows.allTextContents()) expect(text).toMatch(/REWE/i)

  await page.getByTestId('filters-reset').click()
  await expect.poll(() => params(page).has('q')).toBe(false)
  await expect.poll(() => page.getByTestId('tx-row').count()).toBe(before)

  await page.getByTestId('filter-account').click()
  await page.locator('[data-testid^="account-option-"]:not([data-testid$="-any"])').first().click()
  await expect.poll(() => params(page).has('account')).toBe(true)
  await expect(page.getByTestId('filter-account')).toContainText('Счёт:')

  // The day headers carry the count and the day's sum.
  await expect(page.getByTestId('tx-day').first().getByTestId('tx-day-sum')).toContainText('€')
})

test('drawer: a row opens its RecordDrawer with tabs; J/K move; Esc closes', async ({ page }) => {
  await openList(page)
  await page.getByTestId('tx-row').first().click()
  const drawer = page.getByTestId('tx-detail')
  await expect(drawer).toBeVisible()
  await expect.poll(() => params(page).get('open') ?? '').toMatch(/^transaction:/)
  const first = params(page).get('open')
  for (const name of ['Основное', 'Чеки', 'Разделение', 'История', 'Комментарии'])
    await expect(drawer.getByRole('tab', { name: new RegExp(`^${name}`) })).toBeVisible()
  await expect(drawer.getByTestId('tx-category')).toBeVisible()

  await drawer.getByRole('tab', { name: 'История' }).click()
  await expect(drawer.getByRole('tabpanel')).toBeVisible()

  // J moves to the next booking in the list, K back.
  await page.locator('body').press('j')
  await expect.poll(() => params(page).get('open')).not.toBe(first)
  await page.locator('body').press('k')
  await expect.poll(() => params(page).get('open')).toBe(first)

  await page.keyboard.press('Escape')
  await expect(drawer).toBeHidden()
  expect(params(page).has('open')).toBe(false)
})

test('an old ?tx= link opens the same booking at ?open=transaction:', async ({ page }) => {
  await openList(page)
  await page.getByTestId('tx-row').first().click()
  await expect.poll(() => params(page).get('open') ?? '').toMatch(/^transaction:/)
  const id = (params(page).get('open') ?? '').slice('transaction:'.length)
  await page.goto(`/money?period=all&tx=${id}`)
  await expect(page.getByTestId('tx-detail')).toBeVisible()
  await expect.poll(() => params(page).get('open')).toBe(`transaction:${id}`)
  expect(params(page).has('tx')).toBe(false)
})

test('selection: X selects rows, the bulk bar counts them, × clears', async ({ page }) => {
  await openList(page)
  await page.locator('body').press('j')
  await page.locator('body').press('x')
  await page.locator('body').press('j')
  await page.locator('body').press('x')
  const bar = page.getByRole('toolbar', { name: 'Действия с выбранным' })
  await expect(bar).toContainText('Выбрано 2')
  await bar.getByRole('button', { name: 'Снять выбор' }).click()
  await expect(bar).toBeHidden()
})

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })

  test('the list and the drawer fit the screen', async ({ page }) => {
    await openList(page)
    const wide = () =>
      page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1)
    expect(await wide()).toBe(false)
    // Rows are touch-sized cards.
    const box = await page.getByTestId('tx-row').first().boundingBox()
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44)
    await page.getByTestId('tx-row').first().click()
    await expect(page.getByTestId('tx-detail')).toBeVisible()
    expect(await wide()).toBe(false)
  })
})

// The kind chips show before the queue has loaded: wait until it has (its sections or the empty
// state replaced the skeleton), so the rows counted are the loaded ones, not none yet.
async function openQueue(page: Page) {
  await page.goto('/money/review')
  await expect(page.getByRole('group', { name: 'Что показать' })).toBeVisible()
  await expect(page.getByTestId('queue-sections').or(page.getByTestId('queue-empty'))).toBeVisible()
}

test('the review queue: kind chips in the URL, J/K/X select, the bulk bar counts', async ({
  page,
}) => {
  await openQueue(page)
  const rows = page.getByTestId('queue-row')
  if ((await rows.count()) > 0) {
    await page.keyboard.press('j')
    await page.keyboard.press('x')
    await expect(page.getByTestId('queue-bulk')).toContainText('1')
    await page.getByRole('button', { name: 'Снять выбор' }).click()
    await expect(page.getByTestId('queue-bulk')).toBeHidden()
  } else {
    await expect(page.getByTestId('queue-empty')).toBeVisible()
  }
  await page.getByTestId('queue-kind-groups').click()
  expect(params(page).get('kind')).toBe('groups')
  await expect(page.getByTestId('cat-queue')).toBeVisible()
})

test('Анализ, the cash sheet and «⚙ Настроить» open over their pages', async ({ page }) => {
  await page.goto('/money/analysis')
  await expect(page.getByTestId('analysis-page')).toBeVisible()
  await expect(page.getByTestId('review-period')).toBeVisible()
  await page.getByTestId('hub-configure').click()
  await expect(page.getByTestId('money-configure')).toBeVisible()
  expect(params(page).get('configure')).toBe('rules')
  await page.keyboard.press('Escape')
  await expect(page.getByTestId('money-configure')).toBeHidden()
  await page.goto('/money/accounts?add=cash')
  await expect(page.getByTestId('cash-sheet')).toBeVisible()
  await expect(page.getByTestId('cash-wallets')).toBeVisible()
})

for (const width of [360, 390]) {
  test.describe(`phone ${width}`, () => {
    test.use({ viewport: { width, height: 844 }, hasTouch: true })

    test('no money page scrolls sideways; decision buttons are touch-sized', async ({ page }) => {
      const wide = () =>
        page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1)
      for (const path of [
        '/money/review',
        '/money/review?kind=groups',
        '/money/receipts',
        '/money/accounts',
        '/money/analysis',
        '/money/accounts?add=cash',
      ]) {
        await page.goto(path)
        await page.waitForLoadState('networkidle')
        expect(await wide(), path).toBe(false)
      }
      await openQueue(page)
      const accept = page.getByTestId('queue-accept').first()
      if (await accept.isVisible()) {
        expect((await accept.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44)
      }
    })
  })
}
