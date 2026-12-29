import { expect, type Page, test } from '@playwright/test'

// A segment of a SegmentedControl: React Aria keeps the radio input visually hidden inside its
// label, so the label is what a person (and the pointer) hits.
const segment = (page: Page, name: string) =>
  page.locator('label', { has: page.getByRole('radio', { name, exact: true }) })

test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')

test('shell renders, switches language and scope, opens documents', async ({ page }) => {
  await page.goto('/')
  await expect(page.getByTestId('app-root')).toBeVisible()
  await expect(page.getByTestId('sidebar')).toBeVisible()

  // Language lives in the profile menu.
  await page.getByRole('button', { name: /^Профиль: / }).click()
  await segment(page, 'English').click()
  await expect(page.getByTestId('hub-papers')).toHaveText(/Papers & cases/)
  await segment(page, 'Русский').click()
  await page.keyboard.press('Escape')
  await expect(page.getByTestId('hub-papers')).toHaveText(/Бумаги и дела/)

  await page.goto('/money')
  await segment(page, 'Мои').click()
  await expect(page).toHaveURL(/scope=mine/)

  await page.getByTestId('hub-papers').click()
  await expect(page).toHaveURL(/\/papers\/documents\?scope=mine/)
  await expect(page.getByTestId('documents-list')).toBeVisible()
  await expect(segment(page, 'Мои').getByRole('radio')).toBeChecked()
})

test('old addresses redirect to their hub', async ({ page }) => {
  await page.goto('/documents')
  await expect(page).toHaveURL(/\/papers\/documents$/)
  await page.goto('/today')
  await expect(page).toHaveURL(/\/$/)
})

test('the parcels live on «Гарантии и возвраты», the old inbox tab leads there', async ({
  page,
}) => {
  await page.goto('/inbox/shipments')
  await expect(page).toHaveURL(/\/obligations\/warranty\?view=parcels/)
  await expect(page.getByTestId('shipments-list')).toBeVisible()
  await page.getByTestId('shipment-add-open').click()
  await expect(page.getByTestId('shipment-add')).toBeVisible()
})

test('unknown path shows not found inside the shell', async ({ page }) => {
  await page.goto('/definitely-not-here')
  await expect(page.getByTestId('not-found')).toBeVisible()
  await expect(page.getByTestId('sidebar')).toBeVisible()
})
