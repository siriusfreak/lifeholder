import { expect, type Page, test } from '@playwright/test'

// «Бумаги и дела → Налоги» on the seed-tax-demo household (make visual with VISUAL_KEEP=1, or
// seed-tax-demo and make run-dev): the four views at /papers/tax/:year/:view[/:section], the old
// ?view= addresses landing on them, the banner, the sheet, the forms of «Год и Bescheid», the trips
// and Unterhalt editors of «Расходы», and no sideways scroll with touch-sized controls at 360 and
// 390.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e tax
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const path = (page: Page) => {
  const u = new URL(page.url())
  return u.pathname + u.search
}

test('the old addresses land on the new views', async ({ page }) => {
  const cases: [string, string][] = [
    ['/tax?year=2025&view=summary', '/papers/tax/2025/summary'],
    ['/tax?year=2025&view=purchases', '/papers/tax/2025/expenses/purchases'],
    ['/tax?year=2025&view=arbeitszimmer', '/papers/tax/2025/expenses/workroom'],
    ['/tax?year=2025&view=items', '/papers/tax/2025/declaration/items'],
    ['/tax?year=2025&view=sheet', '/papers/tax/2025/declaration/sheet'],
    ['/tax?year=2025&view=checks', '/papers/tax/2025/declaration/checks'],
    ['/tax?year=2025&view=params', '/papers/tax/2025/year/params'],
    ['/tax?year=2025&view=bescheid', '/papers/tax/2025/year/bescheid'],
    ['/tax?year=2025&view=simulator', '/papers/tax/2025/year/simulator'],
    ['/nebenkosten', '/expenses/nebenkosten'],
  ]
  for (const [from, to] of cases) {
    await page.goto(from)
    await expect.poll(() => path(page), from).toContain(to)
  }
})

test('Сводка: the banner, the figures, the estimate and the tabs', async ({ page }) => {
  await page.goto('/papers/tax/2025/summary')
  const banner = page.getByTestId('tax-disclaimer')
  await expect(banner).toContainText('§6 Nr. 2 StBerG')
  await expect(page.getByTestId('tax-disclaimer-more')).toHaveCount(0)
  await page.getByTestId('tax-disclaimer-toggle').click()
  await expect(page.getByTestId('tax-disclaimer-more')).toContainText('ELSTER')
  await expect(page.getByTestId('tax-kpi-estimate')).toBeVisible()
  await expect(page.getByTestId('tax-estimate')).toContainText('zu versteuerndes Einkommen')
  await page.getByTestId('tax-tab-declaration').click()
  await expect.poll(() => path(page)).toBe('/papers/tax/2025/declaration/items')
  await expect(page.getByTestId('tax-items-list')).toBeVisible()
  await page.getByTestId('tax-section-sheet').click()
  await expect.poll(() => path(page)).toBe('/papers/tax/2025/declaration/sheet')
  await expect(page.getByTestId('tax-sheet-line').first()).toBeVisible()
  await page.getByTestId('tax-tab-year').click()
  await expect.poll(() => path(page)).toBe('/papers/tax/2025/year/params')
  await expect(page.getByTestId('tax-param').first()).toBeVisible()
})

test('Декларация: an item added in its form opens in its drawer', async ({ page }) => {
  const name = `Fachbuch e2e ${Date.now()}`
  await page.goto('/papers/tax/2025/declaration/items')
  await page.getByTestId('tax-item-add').click()
  const form = page.getByTestId('tax-item-form')
  await form.getByRole('textbox', { name: 'Описание' }).fill(name)
  await form.getByRole('textbox', { name: /Сумма/ }).fill('49,90')
  await form.getByRole('button', { name: 'Добавить' }).click()
  await expect(form).toHaveCount(0)
  const row = page.getByTestId('tax-item-row').filter({ hasText: name })
  await expect(row).toBeVisible()
  await row.click()
  await expect(page.getByTestId('tax-item-drawer')).toContainText(name)
  await expect.poll(() => path(page)).toContain('open=tax_item')
  await page.keyboard.press('Escape')
  await expect(page.getByTestId('tax-item-drawer')).toHaveCount(0)
})

test('Год и Bescheid: a person opens in a form that closes without saving', async ({ page }) => {
  await page.goto('/papers/tax/2025/year/params')
  await page.getByTestId('tax-person-edit').first().click()
  const form = page.getByTestId('tax-person-form')
  await expect(form).toBeVisible()
  await expect(form).toContainText('Steuerklasse')
  await page.keyboard.press('Escape')
  await expect(form).toHaveCount(0)
  await page.getByTestId('tax-section-simulator').click()
  await expect(page.getByTestId('tax-simulator')).toBeVisible()
})

test('Расходы → Поездки: a trip added and changed in its forms, a cost added in its drawer', async ({
  page,
}) => {
  const place = `Köln e2e ${Date.now()}`
  await page.goto('/papers/tax/2025/expenses/trips')
  await expect(page.getByTestId('tax-trips-private')).toBeVisible()
  await page.getByTestId('tax-trips-add').click()
  const form = page.getByTestId('tax-trip-new')
  // The kit's date field: the day segment, then the digits.
  await form.getByRole('group', { name: /^С/ }).getByRole('spinbutton').first().click()
  await page.keyboard.type('14102025')
  await form.getByRole('textbox', { name: /Место/ }).fill(place)
  await form.getByRole('button', { name: 'Сохранить' }).click()
  await expect(form).toHaveCount(0)
  const row = page.getByTestId('tax-trip-row').filter({ hasText: place })
  await expect(row).toBeVisible()
  await row.getByRole('button', { name: new RegExp(place) }).click()
  const drawer = page.getByTestId('tax-trip-drawer')
  await expect(drawer).toContainText(place)
  await expect.poll(() => path(page)).toContain('open=tax_trip')
  await drawer.getByTestId('tax-trip-edit').click()
  const edit = page.getByTestId('tax-trip-form')
  await edit.getByRole('textbox', { name: /Км на своей машине/ }).fill('120')
  await edit.getByRole('button', { name: 'Сохранить' }).click()
  await expect(edit).toHaveCount(0)
  await expect(drawer.getByTestId('tax-trip-calc')).toContainText(/Fahrtkosten/)
  await drawer.getByRole('tab', { name: /Чеки/ }).click()
  await drawer.getByTestId('tax-cost-add').click()
  const cost = page.getByTestId('tax-cost-form')
  await cost.getByRole('textbox', { name: /Что это/ }).fill('Parkhaus e2e')
  await cost.getByRole('textbox', { name: /Сумма/ }).fill('18,00')
  await cost.getByRole('button', { name: 'Добавить расход' }).click()
  await expect(cost).toHaveCount(0)
  await expect(drawer).toContainText('Parkhaus e2e')
  // A trip added by hand is deleted after the question.
  await drawer.getByTestId('tax-trip-delete').click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Удалить' }).click()
  await expect(row).toHaveCount(0)
})

test('Расходы → Unterhalt: a person added, their data and a payment changed in forms', async ({
  page,
}) => {
  const name = `Erika e2e ${Date.now()}`
  await page.goto('/papers/tax/2025/expenses/unterhalt')
  await expect(page.getByTestId('unterhalt-private')).toBeVisible()
  await page.getByTestId('unterhalt-add').click()
  const add = page.getByTestId('unterhalt-add-form')
  await add.getByRole('textbox', { name: 'Имя' }).fill(name)
  await add.getByRole('textbox', { name: /Страна/ }).fill('UA')
  await add.getByRole('button', { name: 'Добавить' }).click()
  await expect(add).toHaveCount(0)
  const row = page.getByTestId('unterhalt-row').filter({ hasText: name })
  await expect(row).toBeVisible()
  await row.getByRole('button', { name: new RegExp(name) }).click()
  const drawer = page.getByTestId('unterhalt-drawer')
  await expect(drawer).toContainText(name)
  await expect.poll(() => path(page)).toContain('open=tax_unterhalt_recipient')
  await drawer.getByTestId('unterhalt-edit').click()
  const form = page.getByTestId('unterhalt-rcpt-form')
  await form.getByRole('textbox', { name: /Год рождения/ }).fill('1950')
  await form.getByRole('button', { name: 'Сохранить' }).click()
  await expect(form).toHaveCount(0)
  await drawer.getByRole('tab', { name: /Данные/ }).click()
  await expect(drawer).toContainText('1950')
  await drawer.getByRole('tab', { name: /Переводы/ }).click()
  await drawer.getByTestId('unterhalt-pay-add').click()
  const pay = page.getByTestId('unterhalt-pay-form')
  await pay.getByRole('textbox', { name: /Сумма/ }).fill('250')
  await pay.getByRole('button', { name: 'Добавить платёж' }).click()
  await expect(pay).toHaveCount(0)
  await expect(drawer.getByTestId(/^unterhalt-pay-/).first()).toBeVisible()
  // The person added by hand goes again after the question.
  await drawer.getByTestId('unterhalt-delete').click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Удалить' }).click()
  await expect(row).toHaveCount(0)
})

// Every button of the open form drawer's footer lies inside the drawer and on no other button: the
// bulk purchases form has four (Отклонить, Игнорировать, Отмена, Принять все).
async function footerFits(page: Page) {
  const dialog = page.getByRole('dialog').last()
  await expect(dialog.getByRole('button', { name: 'Принять все' })).toBeVisible()
  const boxes = await dialog.evaluate((d) => {
    const dr = d.getBoundingClientRect()
    const foot = d.querySelector('.kit-form-drawer-foot')
    const bs = [...(foot?.querySelectorAll('button') ?? [])].map((b) => {
      const r = b.getBoundingClientRect()
      return {
        name: b.textContent?.trim() ?? '',
        l: r.left,
        r: r.right,
        t: r.top,
        b: r.bottom,
        w: b.scrollWidth,
        cw: b.clientWidth,
      }
    })
    return { d: { l: dr.left, r: dr.right }, bs }
  })
  expect(boxes.bs.length).toBe(4)
  for (const b of boxes.bs) {
    expect(b.l, b.name).toBeGreaterThanOrEqual(boxes.d.l - 1)
    expect(b.r, b.name).toBeLessThanOrEqual(boxes.d.r + 1)
    expect(b.w, `${b.name} clipped`).toBeLessThanOrEqual(b.cw + 1)
  }
  for (const [i, x] of boxes.bs.entries()) {
    for (const y of boxes.bs.slice(i + 1)) {
      const apart = x.r <= y.l + 1 || y.r <= x.l + 1 || x.b <= y.t + 1 || y.b <= x.t + 1
      expect(apart, `${x.name} overlaps ${y.name}`).toBe(true)
    }
  }
}

test('Расходы → Покупки: the bulk form shows all four of its buttons', async ({ page }) => {
  await page.goto('/papers/tax/2025/expenses/purchases?bulk=amazon')
  await footerFits(page)
})

for (const width of [360, 390]) {
  test.describe(`phone ${width}`, () => {
    test.use({ viewport: { width, height: 844 }, hasTouch: true })

    test('no tax view scrolls sideways; its controls are touch-sized', async ({ page }) => {
      // Fifteen views and three sections, each loaded to network idle.
      test.slow()
      const wide = () =>
        page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1)
      for (const p of [
        '/papers/tax/2025/summary',
        '/papers/tax/2025/expenses',
        '/papers/tax/2025/expenses/purchases',
        '/papers/tax/2025/expenses/workroom',
        '/papers/tax/2025/expenses/trips',
        '/papers/tax/2025/expenses/insurances',
        '/papers/tax/2025/expenses/medical',
        '/papers/tax/2025/expenses/unterhalt',
        '/papers/tax/2025/expenses/nebenkosten',
        '/papers/tax/2025/declaration/items',
        '/papers/tax/2025/declaration/sheet',
        '/papers/tax/2025/declaration/checks',
        '/papers/tax/2025/year/params',
        '/papers/tax/2025/year/bescheid',
        '/papers/tax/2025/year/simulator',
      ]) {
        await page.goto(p)
        await page.waitForLoadState('networkidle')
        expect(await wide(), p).toBe(false)
      }
      await page.goto('/papers/tax/2025/declaration/sheet')
      for (const id of ['tax-disclaimer-toggle', 'tax-tab-summary', 'tax-sheet-tab-N']) {
        const box = await page.getByTestId(id).first().boundingBox()
        expect(box?.height ?? 0, id).toBeGreaterThanOrEqual(44)
      }
      // A section page leads back to the list of sections; the filters are touch-sized.
      await page.goto('/papers/tax/2025/expenses/purchases')
      const seg = page.locator('label', { has: page.getByRole('radio', { name: 'Все' }) })
      expect((await seg.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44)
      await page.getByTestId('tax-expenses-back').click()
      await expect(page).toHaveURL(/\/papers\/tax\/2025\/expenses$/)
      await expect(page.getByTestId('tax-expenses-purchases')).toBeVisible()
      // The bulk purchases form: its four buttons wrap instead of running off the sheet.
      await page.goto('/papers/tax/2025/expenses/purchases?bulk=amazon')
      await footerFits(page)
      // The actions of the sections of Расходы.
      for (const [p, ids] of [
        ['/papers/tax/2025/expenses/trips', ['tax-trips-add', 'tax-trips-refresh', 'tax-move-add']],
        ['/papers/tax/2025/expenses/unterhalt', ['unterhalt-add', 'unterhalt-net-edit']],
        ['/papers/tax/2025/expenses/insurances', ['tax-ins-add']],
      ] as const) {
        await page.goto(p)
        for (const id of ids) {
          const box = await page.getByTestId(id).first().boundingBox()
          expect(box?.height ?? 0, `${p} ${id}`).toBeGreaterThanOrEqual(44)
        }
      }
    })
  })
}
