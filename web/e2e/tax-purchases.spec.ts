import { expect, type Page, test } from '@playwright/test'

// The purchase and insurance registers on the seed-tax-demo household (spec §13.1, steps 2, 4 and 5):
//   go run -tags dev ./cmd/lifeholder seed-tax-demo --reset --backfill
//   make run-dev                     (DEV_AUTH_USER = Anna, the first HOUSEHOLD_MEMBERS email)
//   E2E_BASE=http://localhost:5173 npx playwright test -c e2e tax-purchases
// Step 4 runs as Boris: restart with DEV_AUTH_USER = the second email and set E2E_AS=boris.
// The specs skip themselves without E2E_BASE; amounts are matched in either locale (649,50 / 649.50).

test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// openPurchases polls the backfill for up to 60 s: the default 30 s test budget would cut it short.
test.describe.configure({ timeout: 90_000 })

const asBoris = process.env.E2E_AS === 'boris'

/**
 * Opens a year's purchases and waits until its register is built and classified. The banner is
 * checked on every reload, not once: it renders only after the overview loads, and on a fresh
 * instance the delayed refresh may build the register (state «pending») after the first look.
 * Lines without the confirmed backfill stay unclassified, so they alone do not mean «ready».
 */
async function openPurchases(page: Page, year: number) {
  await page.goto(`/papers/tax/${year}/expenses/purchases`)
  const banner = page.getByTestId('tax-backfill')
  await expect
    .poll(
      async () => {
        await page.reload()
        await expect(page.getByTestId('tax-purchases')).toBeVisible()
        if (await banner.isVisible()) {
          await page.getByTestId('tax-backfill-check').click()
          const started = page.waitForResponse(
            // The page starts it over RPC (PurchaseService.StartTaxPurchaseBackfill) since T7.4.
            (r) => r.request().method() === 'POST' && r.url().endsWith('/StartTaxPurchaseBackfill'),
          )
          await page.getByTestId('tax-backfill-start').click()
          expect((await started).ok()).toBe(true)
          return false
        }
        return (
          (await page.getByTestId('tax-purchase-line').count()) > 0 &&
          (await banner.count()) === 0 &&
          (await page.getByTestId('tax-backfill-progress').count()) === 0
        )
      },
      { timeout: 60_000, intervals: [1_000, 2_000, 5_000] },
    )
    .toBe(true)
}

/** Shows every decision: the specs run in parallel and one of them accepts the MacBook. */
async function showAll(page: Page) {
  // The decision filter is a segmented control since T7.4: its radios are visually hidden, the
  // label is what a person presses.
  await page.locator('label', { has: page.getByRole('radio', { name: /^(Все|All)$/ }) }).click()
  await expect(page.getByRole('radio', { name: /^(Все|All)$/ })).toBeChecked()
  await expect.poll(() => new URL(page.url()).searchParams.get('decision')).toBe('all')
}

function line(page: Page, text: string | RegExp) {
  return page.getByTestId('tax-purchase-line').filter({ hasText: text })
}

test.describe('as Anna', () => {
  test.skip(asBoris, 'runs as Anna')

  test('purchases 2025: one line per item, hidden noise, depreciation and flags', async ({
    page,
  }) => {
    await openPurchases(page, 2025)
    await expect(page.getByTestId('tax-pausch').first()).toBeVisible()
    await showAll(page)

    const mac = line(page, 'Apple MacBook Air')
    await expect(mac).toHaveCount(1)
    await expect(mac.getByTestId('tax-line-deductible')).toContainText(/649[.,]50/)

    // The Klarna order is one purchase: keyboard and monitor ask for the ≥ 90 % confirmation,
    // the coffee is not listed, nor is the Sparkasse settlement debit.
    for (const name of ['Logitech MX Keys', 'Dell 27 Monitor']) {
      const l = line(page, name)
      await expect(l).toHaveCount(1)
      if ((await l.getAttribute('data-decision')) === 'pending') {
        await expect(l.getByTestId('tax-line-confirm-work')).toBeVisible()
        await expect(l.getByTestId('tax-line-accept')).toBeDisabled()
      }
    }
    await expect(line(page, 'Bio Kaffee')).toHaveCount(0)
    await expect(line(page, /Klarna/i)).toHaveCount(0)

    await expect(line(page, 'Bürostuhl').getByTestId('tax-line-deductible')).toContainText(
      /30[.,]51/,
    )
    await expect(line(page, 'Udemy Kurs')).toHaveCount(1)
    await expect(line(page, 'Arbeitskosten Malerarbeiten')).toHaveCount(1)

    // Not purchases: groceries, the refunded order, Telekom (subscription path), insurer mail.
    for (const name of ['Lebensmittel', 'JBL Bluetooth', 'MagentaZuhause', 'Privathaftpflicht']) {
      await expect(line(page, name)).toHaveCount(0)
    }
    // The webcam ordered on 29 Dec and delivered on 4 Jan belongs to 2026.
    await expect(line(page, 'Logitech Brio')).toHaveCount(0)
  })

  test('purchases 2026: the webcam in its delivery year', async ({ page }) => {
    await openPurchases(page, 2026)
    const cam = line(page, 'Logitech Brio')
    await expect(cam).toHaveCount(1)
    await expect(cam).toContainText(/год поставки|delivery year/)
  })

  test('accepting the MacBook confirms it', async ({ page }) => {
    await openPurchases(page, 2025)
    await showAll(page)
    const mac = line(page, 'Apple MacBook Air')
    if ((await mac.getAttribute('data-decision')) !== 'accepted') {
      await mac.getByTestId('tax-line-accept').click()
    }
    await expect(mac).toHaveAttribute('data-decision', 'accepted')
  })

  test('insurances 2025: the cap is used up and every effect is zero', async ({ page }) => {
    await page.goto('/papers/tax/2025/expenses/insurances')
    await expect(page.getByTestId('tax-insurances')).toBeVisible()
    await expect(page.getByTestId('tax-vorsorge-cap')).toHaveAttribute('data-absorbed', 'true')

    const rows = page.getByTestId('tax-ins-row')
    await expect(rows.filter({ hasText: 'Muster Versicherung' })).toContainText(/66[.,]00/)
    await expect(
      rows.filter({ hasText: 'Rechtsschutz' }).getByTestId('tax-ins-missing'),
    ).toBeVisible()
    await expect(
      rows.filter({ hasText: 'Autoversicherung' }).getByTestId('tax-ins-missing'),
    ).toBeVisible()
    await expect(rows.filter({ hasText: 'Beispiel BKK' })).toHaveAttribute('data-pool', 'payroll')
    await expect(rows.filter({ hasText: 'TK Maxx' })).toHaveCount(0)
    for (const effect of await page.getByTestId('tax-ins-effect').allTextContents()) {
      expect(effect.trim()).toMatch(/^(—|0([.,]00)?\s*€?|€\s*0([.,]00)?)$/)
    }
  })
})

test.describe('as Boris', () => {
  test.skip(!asBoris, 'set E2E_AS=boris with DEV_AUTH_USER = the second member')

  test("purchases 2025 show Boris's own lines, nothing from Anna's mail", async ({ page }) => {
    await openPurchases(page, 2025)
    const lines = page.getByTestId('tax-purchase-line')
    await expect(lines.filter({ hasText: 'DigitalOcean' }).first()).toBeVisible()
    for (const name of ['Apple MacBook', 'Logitech', 'Bürostuhl', 'Udemy', 'Malerarbeiten']) {
      await expect(line(page, name)).toHaveCount(0)
    }
  })
})
