import { expect, type Page, test } from '@playwright/test'

// «План и капитал» against a running instance (make visual with VISUAL_KEEP=1, or make
// run-dev with the demo seed): the period picker with its anchor in the URL, an envelope added in a
// FormDrawer, its row opening the drawer at ?env=<id> with its bookings, the plan changed and the
// envelope deleted again; the period's setup in «⚙ Настроить»; Капитал; Инвестиции with its tabs
// and a position's drawer; Пенсия, Доходы and Расчёты; the hub's tabs and the old addresses; and
// on a phone (360, 390) the pages without sideways scroll.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e plan
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const params = (page: Page) => new URL(page.url()).searchParams

async function openBudget(page: Page, path = '/plan/budget') {
  await page.goto(path)
  await expect(page.getByTestId('budget-page')).toBeVisible()
  await expect(page.getByTestId('budget-kpis')).toBeVisible()
}

test('page: the hub head, the figures, the period picker and its URL', async ({ page }) => {
  await openBudget(page)
  await expect(page.getByRole('heading', { level: 1, name: 'План и капитал' })).toBeVisible()
  await expect(page.getByTestId('budget-kpis')).toContainText('План на период')
  await expect(page.getByTestId('budget-envelopes')).toBeVisible()
  await expect(page.getByTestId('budget-allowance')).toBeVisible()
  await expect(page.getByTestId('budget-pots')).toBeVisible()
  // No settings card on the page: they are in «⚙ Настроить».
  await expect(page.getByTestId('budget-settings')).toHaveCount(0)

  await page.getByRole('button', { name: 'Предыдущий период' }).click()
  await expect.poll(() => params(page).get('period') ?? '').toMatch(/^\d{4}-\d{2}$/)
  await expect(page.getByTestId('budget-kpis')).toBeVisible()
  await page.getByRole('button', { name: 'Следующий период' }).click()
  await expect.poll(() => params(page).has('period')).toBe(false)
})

test('envelope: added in a FormDrawer, opened in its drawer, changed and deleted', async ({
  page,
}) => {
  await openBudget(page)
  const list = page.getByTestId('budget-envelopes')
  const before = await list.getByTestId('budget-envelope').count()

  await page.getByTestId('budget-add').click()
  const form = page.getByTestId('budget-envelope-form')
  await expect(form).toBeVisible()
  await form.getByLabel(/^Лимит на период/).fill('123')
  await page.getByTestId('budget-envelope-form-save').click()
  await expect(form).toBeHidden()
  const rows = list.getByTestId('budget-envelope')
  await expect(rows).toHaveCount(before + 1)

  // The new envelope (limit 123 €) opens its drawer with its bookings.
  const row = rows.filter({ hasText: '123,00' }).first()
  await row.locator('button[data-record-open]').click()
  const drawer = page.getByTestId('budget-env-drawer')
  await expect(drawer).toBeVisible()
  await expect.poll(() => params(page).get('env') ?? '').toMatch(/^[0-9a-f-]{36}$/)
  await expect(drawer.getByRole('tab', { name: 'Транзакции' })).toBeVisible()
  await expect(drawer.getByTestId('budget-env-bookings')).toBeVisible()
  await expect(drawer.getByTestId('budget-env-all')).toHaveAttribute('href', /^\/money\?/)

  // The plan goes up.
  await drawer.getByTestId('budget-env-edit').click()
  const edit = page.getByTestId('budget-envelope-form')
  await edit.getByLabel(/^Лимит на период/).fill('150')
  await page.getByTestId('budget-envelope-form-save').click()
  await expect(edit).toBeHidden()
  await expect(drawer).toContainText('150,00')

  // And the envelope goes, after the question.
  await drawer.getByTestId('budget-envelope-delete').click()
  const dialog = page.getByRole('alertdialog')
  await dialog.getByRole('button', { name: 'Удалить' }).click()
  await expect(drawer).toBeHidden()
  await expect.poll(() => params(page).has('env')).toBe(false)
  await expect(rows).toHaveCount(before)
})

test('configure: the budget period in «⚙ Настроить»', async ({ page }) => {
  await openBudget(page)
  await page.getByTestId('hub-configure').click()
  await expect.poll(() => params(page).get('configure')).toBe('period')
  const drawer = page.getByTestId('plan-configure')
  await expect(drawer.getByTestId('budget-settings')).toBeVisible()
  await expect(drawer.getByRole('button', { name: /^Сохранить/ })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect.poll(() => params(page).has('configure')).toBe(false)
})

test('Капитал: the shell scope picks the view; a row opens its drawer', async ({ page }) => {
  await page.goto('/plan/networth?scope=mine')
  await expect(page.getByTestId('networth-kpis')).toBeVisible()
  await expect(page.getByTestId('networth-view')).toHaveCount(0)
  const first = page.getByTestId('networth-item').first()
  if ((await first.count()) > 0) {
    await first.locator('button[data-record-open]').click()
    await expect(page.getByTestId('networth-drawer')).toBeVisible()
    await expect.poll(() => params(page).get('item') ?? '').toMatch(/^[a-z]+:/)
    await page.keyboard.press('Escape')
    await expect.poll(() => params(page).has('item')).toBe(false)
  }
})

const overflow = (page: Page) =>
  page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

// The button of a list row that opens its record.
const openRow = (row: ReturnType<Page['getByTestId']>) => row.locator('button[data-record-open]')

test('Инвестиции: the tabs are addresses; a position opens its drawer', async ({ page }) => {
  await page.goto('/plan/invest')
  await expect(page.getByTestId('invest-kpis')).toBeVisible()
  const tabs = page.getByRole('navigation', { name: 'Вид' })
  for (const name of ['Портфель', 'Операции', 'Дивиденды', 'Налоги и Vorabpauschale', 'Импорт'])
    await expect(tabs.getByRole('link', { name, exact: true })).toBeVisible()
  // No .seg of views any more.
  await expect(page.locator('.seg[aria-label="Вид"]')).toHaveCount(0)
  const row = page.getByTestId('position-row').first()
  if ((await row.count()) > 0) {
    await openRow(row).click()
    const drawer = page.getByTestId('position-drawer')
    await expect(drawer).toBeVisible()
    await expect(drawer.getByRole('tab', { name: /Лоты/ })).toBeVisible()
    await drawer.getByRole('tab', { name: 'Операции' }).click()
    await page.keyboard.press('Escape')
    await expect.poll(() => params(page).has('position')).toBe(false)
  }
  await tabs.getByRole('link', { name: 'Операции', exact: true }).click()
  await expect(page).toHaveURL(/\/plan\/invest\/events/)
  await expect(page.getByTestId('events-card')).toBeVisible()
  await tabs.getByRole('link', { name: 'Налоги и Vorabpauschale', exact: true }).click()
  await expect(page).toHaveURL(/\/plan\/invest\/taxes/)
  await tabs.getByRole('link', { name: 'Импорт', exact: true }).click()
  await expect(page.getByTestId('invest-drop')).toBeVisible()
  // The old ?view= addresses land on their tab.
  await page.goto('/plan/invest?view=years')
  await expect(page).toHaveURL(/\/plan\/invest\/dividends/)
})

test('Пенсия, Доходы, Расчёты: the figures and the lists', async ({ page }) => {
  await page.goto('/plan/pension')
  await expect(page.getByTestId('pension-summary')).toBeVisible()
  await expect(page.getByTestId('pension-statements')).toBeVisible()
  await page.getByTestId('pension-settings').click()
  await expect(page.getByTestId('pension-settings-form')).toBeVisible()
  await page.keyboard.press('Escape')

  await page.goto('/plan/income')
  await expect(page.getByTestId('income-page')).toBeVisible()
  await expect(page.getByTestId('income-kpis')).toBeVisible()
  const slip = page.getByTestId('payslip-row').first()
  if ((await slip.count()) > 0) {
    await openRow(slip).click()
    const drawer = page.getByTestId('payslip-drawer')
    await expect(drawer).toBeVisible()
    await expect.poll(() => params(page).get('open') ?? '').toMatch(/^payslip:/)
    await expect(drawer.getByTestId('payslip-document')).toHaveAttribute(
      'href',
      /\/papers\/documents\?open=document%3A/,
    )
  }

  await page.goto('/plan/settle')
  await expect(page.getByTestId('settle-page')).toBeVisible()
  await expect(page.getByTestId('settle-kpis')).toBeVisible()
  await page.getByTestId('settle-edit-split').click()
  await expect(page.getByTestId('settle-split-form')).toBeVisible()
})

test('hub: the tabs of «План и капитал» and the old addresses', async ({ page }) => {
  await openBudget(page)
  const bar = page.getByRole('navigation', { name: /^Разделы: / })
  for (const name of ['Бюджет', 'Прогноз', 'Капитал', 'Инвестиции', 'Пенсия', 'Доходы'])
    await expect(bar.getByRole('link', { name, exact: true })).toBeVisible()
  await page.goto('/budget')
  await expect(page).toHaveURL(/\/plan\/budget$/)
  await page.goto('/documents?filter=payroll&year=2025')
  await expect(page).toHaveURL(/\/plan\/income\?year=2025$/)
  await expect(page.getByTestId('income-page')).toBeVisible()
})

for (const width of [360, 390]) {
  test.describe(`phone ${width}`, () => {
    test.use({ viewport: { width, height: 844 } })

    test('Инвестиции, Пенсия, Доходы and Расчёты fit the width', async ({ page }) => {
      for (const path of [
        '/plan/invest',
        '/plan/invest/events',
        '/plan/invest/dividends',
        '/plan/invest/taxes',
        '/plan/invest/import',
        '/plan/pension',
        '/plan/income',
        '/plan/settle',
      ]) {
        await page.goto(path)
        await expect(page.locator('main')).toBeVisible()
        await page.waitForLoadState('networkidle')
        expect(await overflow(page), path).toBeLessThanOrEqual(0)
      }
    })
  })
}

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the budget fits the width; a row is a card that opens the drawer', async ({ page }) => {
    await openBudget(page)
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    )
    expect(overflow).toBeLessThanOrEqual(0)
    const first = page.getByTestId('budget-envelope').first()
    if ((await first.count()) > 0) {
      // A card's figures never sit on top of each other: one beside the name, the others on
      // lines of their own.
      const boxes = await first.evaluate((row) =>
        [...row.querySelectorAll('td[data-align="end"]')]
          .filter((c) => (c as HTMLElement).offsetParent !== null && c.textContent)
          .map((c) => {
            const r = c.getBoundingClientRect()
            return { top: r.top, bottom: r.bottom, left: r.left, right: r.right }
          }),
      )
      for (const [i, a] of boxes.entries())
        for (const b of boxes.slice(i + 1)) {
          const apart =
            a.bottom <= b.top || b.bottom <= a.top || a.right <= b.left || b.right <= a.left
          expect(apart, JSON.stringify([a, b])).toBe(true)
        }
      await first.locator('button[data-record-open]').click()
      await expect(page.getByTestId('budget-env-drawer')).toBeVisible()
    }
  })
})
