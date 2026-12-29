import { expect, type Page, test } from '@playwright/test'

// Обязательства against a running instance (make visual with VISUAL_KEEP=1, or make run-dev with
// the demo seed): «Подписки» is a record tracker whose rows open the SubDrawer at
// ?open=subscription:<id> with its tabs, J/K move through the list, Esc closes; the old ?sub= link
// is rewritten; «Изменить…» is a FormDrawer over the drawer; the hub's tabs and old addresses lead
// to their pages; and on a phone (390) the rows are cards without sideways scroll.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e obligations
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const params = (page: Page) => new URL(page.url()).searchParams

async function openList(page: Page, path = '/obligations/subscriptions') {
  await page.goto(path)
  await expect(page.getByTestId('subs-list')).toBeVisible()
  await expect(page.getByTestId('subs-row').first()).toBeVisible()
}

test('list: what needs action, the figures and the rows of the tracker', async ({ page }) => {
  await openList(page)
  await expect(page.getByRole('heading', { level: 1, name: 'Обязательства' })).toBeVisible()
  await expect(page.getByTestId('subs-actions')).toBeVisible()
  await expect(page.getByTestId('subs-kpis')).toContainText('В месяц')
  // The tabs of the list live in the URL.
  const show = page.getByRole('radiogroup', { name: 'Какие подписки' })
  await show.getByText('Завершённые').click()
  await expect.poll(() => params(page).get('show')).toBe('ended')
  await show.getByText('Активные').click()
  await expect.poll(() => params(page).has('show')).toBe(false)
})

test('drawer: a row opens the SubDrawer with tabs; J/K move; Esc closes', async ({ page }) => {
  await openList(page)
  const rows = page.getByTestId('subs-row')
  await rows.first().locator('button[data-record-open]').click()
  const drawer = page.getByTestId('subs-drawer')
  await expect(drawer).toBeVisible()
  await expect.poll(() => params(page).get('open') ?? '').toMatch(/^subscription:/)
  const first = params(page).get('open')
  for (const name of ['Основное', 'Платежи', 'Участники', 'История', 'Комментарии'])
    await expect(drawer.getByRole('tab', { name: new RegExp(`^${name}`) })).toBeVisible()
  await expect(drawer.getByTestId('subs-detail')).toBeVisible()

  await drawer.getByRole('tab', { name: /^Платежи/ }).click()
  await expect(drawer.getByTestId('subs-history')).toBeVisible()

  if ((await rows.count()) > 1) {
    const title = drawer.getByRole('heading', { level: 2 })
    const firstTitle = (await title.textContent()) ?? ''
    await page.keyboard.press('j')
    await expect.poll(() => params(page).get('open')).not.toBe(first)
    // The next record is on screen before K goes back.
    await expect(title).not.toHaveText(firstTitle)
    await page.keyboard.press('k')
    await expect.poll(() => params(page).get('open')).toBe(first)
  }

  // «Изменить…» opens a FormDrawer over the record; Отмена closes only it.
  const edit = drawer.getByTestId('subs-edit-open')
  if (await edit.isVisible()) {
    await edit.click()
    const form = page.getByRole('dialog', { name: /^Изменить/ })
    await expect(form.getByLabel(/^Название/)).toBeVisible()
    await form.getByRole('button', { name: 'Отмена' }).click()
    await expect(form).toBeHidden()
    await expect(drawer).toBeVisible()
  }

  await page.keyboard.press('Escape')
  await expect.poll(() => params(page).has('open')).toBe(false)
})

test('links: ?sub= becomes ?open=, old addresses reach their tabs', async ({ page }) => {
  await openList(page)
  await page.getByTestId('subs-row').first().locator('button[data-record-open]').click()
  await expect.poll(() => params(page).get('open') ?? '').toMatch(/^subscription:/)
  const id = (params(page).get('open') ?? '').slice('subscription:'.length)

  await page.goto(`/subscriptions?sub=${id}`)
  await expect(page.getByTestId('subs-drawer')).toBeVisible()
  await expect.poll(() => new URL(page.url()).pathname).toBe('/obligations/subscriptions')
  await expect.poll(() => params(page).get('open')).toBe(`subscription:${id}`)
  expect(params(page).has('sub')).toBe(false)

  for (const [from, to] of [
    ['/subscriptions/contracts', '/obligations/contracts'],
    ['/obligations/subscriptions/contracts', '/obligations/contracts'],
    ['/receivables', '/obligations/receivables'],
    ['/dunning', '/obligations/dunning'],
  ] as const) {
    await page.goto(from)
    await expect.poll(() => new URL(page.url()).pathname).toBe(to)
  }
  await expect(page.getByTestId('dunning-page')).toBeVisible()
})

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('rows are cards with 44px decisions and nothing scrolls sideways', async ({ page }) => {
    await openList(page)
    const decision = page.getByTestId('subs-confirm').first()
    if (await decision.isVisible()) {
      const box = await decision.boundingBox()
      expect(box?.height ?? 0).toBeGreaterThanOrEqual(44)
    }
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    )
    expect(overflow).toBeLessThanOrEqual(0)
    // The drawer is a bottom sheet.
    await page.getByTestId('subs-row').first().locator('button[data-record-open]').click()
    await expect(page.getByTestId('subs-drawer')).toHaveAttribute('data-side', 'bottom')
  })
})

// The rest of the hub (stage 4, part 2): Аренда, Коммуналка, Страхование, Гарантии и возвраты.

test('rent: the three tabs live in the URL and adding a tenancy is a FormDrawer', async ({
  page,
}) => {
  await page.goto('/obligations/rent')
  await expect(page.getByTestId('rent-page')).toBeVisible()
  await expect(page.getByTestId('rent-actions')).toBeVisible()
  const tabs = page.getByRole('radiogroup', { name: 'Раздел аренды' })
  await tabs.getByText('Повышения').click()
  await expect.poll(() => params(page).get('view')).toBe('increases')
  await tabs.getByText('Nebenkosten').click()
  await expect.poll(() => params(page).get('view')).toBe('nk')
  await expect(page.getByTestId('rent-statements')).toBeVisible()
  await tabs.getByText('Договор').click()
  await expect.poll(() => params(page).has('view')).toBe(false)

  await page.getByTestId('rent-add').click()
  const form = page.getByTestId('rent-form')
  await expect(form.getByLabel(/^Название/)).toBeVisible()
  await form.getByRole('button', { name: 'Отмена' }).click()
  await expect(form).toBeHidden()
})

test('utilities: a row per meter opens its drawer; a reading is added in a FormDrawer', async ({
  page,
}) => {
  await page.goto('/obligations/utilities')
  await expect(page.getByTestId('utilities-page')).toBeVisible()
  // The empty state is the list's status, so it renders inside utl-list.
  await expect(page.getByTestId('utl-list')).toBeVisible()
  const rows = page.getByTestId('utl-row')
  if ((await rows.count()) === 0) {
    await expect(page.getByTestId('utl-empty')).toBeVisible()
    return
  }
  await rows.first().locator('button[data-record-open]').click()
  const drawer = page.getByTestId('utl-drawer')
  await expect(drawer).toBeVisible()
  await expect.poll(() => params(page).get('meter') ?? '').not.toBe('')
  for (const name of ['Показания', 'Тариф'])
    await expect(drawer.getByRole('tab', { name: new RegExp(`^${name}`) })).toBeVisible()
  const add = drawer.getByTestId('utl-reading-add')
  if (await add.isVisible()) {
    await add.click()
    const form = page.getByTestId('utl-reading-form')
    await expect(form.getByLabel(/^Показание/)).toBeVisible()
    await form.getByRole('button', { name: 'Отмена' }).click()
    await expect(form).toBeHidden()
  }
  await page.keyboard.press('Escape')
  await expect.poll(() => params(page).has('meter')).toBe(false)
})

test('insurance: the things and the Hausrat check; a thing is added in a FormDrawer', async ({
  page,
}) => {
  await page.goto('/obligations/inventory')
  await expect(page.getByTestId('inventory-page')).toBeVisible()
  await expect(page.getByTestId('inv-kpis')).toBeVisible()
  await expect(page.getByTestId('inv-claim')).toBeVisible()
  await page.getByTestId('inv-add').click()
  const form = page.getByTestId('inv-form')
  await expect(form.getByLabel(/^Название/)).toBeVisible()
  await form.getByRole('button', { name: 'Отмена' }).click()
  await expect(form).toBeHidden()
})

test('warranty: purchases, returns and parcels as lists of one page', async ({ page }) => {
  await page.goto('/obligations/warranty')
  await expect(page.getByTestId('warranty-page')).toBeVisible()
  const views = page.getByRole('radiogroup', { name: 'Какой список' })
  await views.getByText('Возвраты').click()
  await expect.poll(() => params(page).get('view')).toBe('returns')
  await views.getByText('Посылки').click()
  await expect.poll(() => params(page).get('view')).toBe('parcels')
  await page.getByTestId('shipment-add-open').click()
  const form = page.getByTestId('shipment-add')
  await expect(form.getByLabel(/^Трек-номер/)).toBeVisible()
  await form.getByRole('button', { name: 'Отмена' }).click()
  await expect(form).toBeHidden()
  // The old parcels address of the inbox leads here.
  await page.goto('/inbox/shipments')
  await expect.poll(() => new URL(page.url()).pathname).toBe('/obligations/warranty')
  await expect.poll(() => params(page).get('view')).toBe('parcels')
})

for (const width of [360, 390]) {
  test.describe(`phone ${width}`, () => {
    test.use({ viewport: { width, height: 844 } })

    test('the rest of the hub does not scroll sideways', async ({ page }) => {
      for (const path of [
        '/obligations/rent',
        '/obligations/rent?view=increases',
        '/obligations/rent?view=nk',
        '/obligations/utilities',
        '/obligations/inventory',
        '/obligations/warranty',
        '/obligations/warranty?view=returns',
        '/obligations/warranty?view=parcels',
      ]) {
        await page.goto(path)
        await expect(page.getByTestId('page-title')).toHaveText('Обязательства')
        await page.waitForLoadState('networkidle')
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        )
        expect(overflow, path).toBeLessThanOrEqual(0)
      }
    })
  })
}
