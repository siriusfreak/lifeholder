import { expect, type Page, test } from '@playwright/test'

// «Бумаги и дела», part 2, against a running instance (make visual with VISUAL_KEEP=1: a seeded
// production build): «Дела и сроки» (a task made, opened, edited and ticked off; a case with a note;
// the old addresses of «Задачи», «Сроки» and «Дела»), «Личные документы» (a person, a document to
// renew and its task), the Notfallordner (an entry by hand, its drawer, the printable binder),
// «Здоровье» (the settings, an activity) and the calendar's places; no sideways scroll at 360 and
// 390 and touch targets of 44 px on a phone.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e papers-work
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
test.use({ locale: 'ru-RU' })

const params = (page: Page) => new URL(page.url()).searchParams
const stamp = () => `${Date.now()}`.slice(-6)

async function noSidewaysScroll(page: Page, where: string) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
  expect(wide, where).toBe(false)
}

test('Дела и сроки: a task from «＋ Задача», its drawer, «Изменить» and «Готово»', async ({
  page,
}) => {
  const title = `Rauchmelder testen ${stamp()}`
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/papers/tasks')
  await expect(
    page.getByTestId('hub-tabs').getByRole('link', { name: /^Дела и сроки/ }),
  ).toHaveAttribute('aria-current', 'page')
  await page.getByTestId('task-new').click()
  const form = page.getByTestId('task-form')
  await form.getByRole('textbox', { name: /Что сделать/ }).fill(title)
  await form.getByRole('button', { name: /^Добавить/ }).click()
  await expect(form).toBeHidden()
  // It opens in the drawer, its address in the URL.
  const drawer = page.getByTestId('task-drawer')
  await expect(drawer.getByRole('heading', { name: title })).toBeVisible()
  await expect.poll(() => params(page).get('open')).toMatch(/^task:/)
  await drawer.getByTestId('task-edit').click()
  const edit = page.getByTestId('task-form')
  await edit.getByRole('textbox', { name: /Заметки/ }).fill('Flur und Schlafzimmer')
  await edit.getByRole('button', { name: /^Сохранить/ }).click()
  await expect(edit).toBeHidden()
  await expect(drawer.getByTestId('task-notes')).toHaveText('Flur und Schlafzimmer')
  // Without a date it waits in «Когда будет время»; «Готово» takes it off the list.
  const row = page.getByTestId('work-row').filter({ hasText: title })
  await expect(row).toBeVisible()
  await drawer.getByTestId('task-done').click()
  await expect(drawer).toBeHidden()
  await expect(row).toHaveCount(0)
})

test('Дела и сроки: a case with a note, and the old addresses', async ({ page }) => {
  const title = `Nebenkosten ${stamp()}`
  await page.goto('/papers/tasks')
  await page.getByTestId('case-new').click()
  const form = page.getByTestId('case-form')
  await form.getByRole('textbox', { name: /^Название/ }).fill(title)
  await form.getByRole('button', { name: /^Создать/ }).click()
  const drawer = page.getByTestId('case-drawer')
  await expect(drawer.getByRole('heading', { name: title })).toBeVisible()
  const open = params(page).get('open') ?? ''
  expect(open).toMatch(/^case:/)
  const id = open.slice('case:'.length)
  await drawer.getByRole('tab', { name: /Хронология/ }).click()
  await drawer.getByRole('textbox', { name: 'Заметка' }).fill('Hausverwaltung angerufen')
  await drawer.getByRole('button', { name: 'Добавить заметку' }).click()
  await expect(drawer.getByTestId('case-timeline')).toContainText('Hausverwaltung angerufen')
  await drawer.getByTestId('case-drawer-close').click()
  // «Дела» filters the list down to cases.
  await page.getByRole('radiogroup', { name: 'Что показать' }).getByText(/^Дела/).click()
  await expect(page.getByTestId('work-row').filter({ hasText: title })).toBeVisible()

  for (const [from, want] of [
    ['/deadlines', null],
    ['/papers/deadlines', null],
    ['/cases', null],
    [`/cases?case=${id}`, `case:${id}`],
    [`/papers/cases?case=${id}`, `case:${id}`],
  ] as const) {
    await page.goto(from)
    await expect.poll(() => new URL(page.url()).pathname, { message: from }).toBe('/papers/tasks')
    await expect.poll(() => params(page).get('open'), { message: from }).toBe(want)
  }
  await expect(page.getByTestId('case-drawer').getByRole('heading', { name: title })).toBeVisible()
})

test('Личные документы: a person, a title to renew and its task', async ({ page }) => {
  const name = `Boris Muster ${stamp()}`
  await page.goto('/papers/permits')
  await page.getByTestId('permits-add-holder').click()
  const person = page.getByTestId('permits-holder-form')
  await person.getByRole('textbox', { name: 'Имя' }).fill(name)
  await person.getByRole('button', { name: /^Сохранить/ }).click()
  await expect(person).toBeHidden()

  await page.getByTestId('permits-add-doc').click()
  const form = page.getByTestId('permits-doc-form')
  await form.getByRole('button', { name: /Чей$/ }).click()
  await page.getByRole('option', { name }).click()
  await form.getByRole('button', { name: /Документ$/ }).click()
  await page.getByRole('option', { name: 'Aufenthaltserlaubnis' }).click()
  // Ran out a month ago.
  const past = new Date(Date.now() - 30 * 86_400_000)
  const dd = String(past.getDate()).padStart(2, '0')
  const mm = String(past.getMonth() + 1).padStart(2, '0')
  const until = form.getByRole('group', { name: /Действует до \(карта\)/ })
  await until.getByRole('spinbutton').first().click()
  await page.keyboard.type(`${dd}${mm}${past.getFullYear()}`)
  await form.getByRole('button', { name: /^Сохранить/ }).click()
  await expect(form).toBeHidden()

  const row = page.getByTestId('permits-doc').filter({ hasText: 'Aufenthaltserlaubnis' }).last()
  await expect(row).toContainText('истёк')
  await row.getByRole('button', { name: /Aufenthaltserlaubnis/ }).click()
  const drawer = page.getByTestId('permits-drawer')
  await expect(drawer.getByRole('tab', { name: /Продление/, selected: true })).toBeVisible()
  // Saving the document makes its renewal task on the server; «Проверить сейчас» runs that check
  // again when it has not yet, and the drawer shows the task once the job made it.
  const task = drawer.getByTestId('permits-task')
  const renew = drawer.getByTestId('permits-renew')
  await expect(task.or(renew)).toBeVisible()
  if (!(await task.isVisible())) {
    await renew.click()
    await expect(drawer).toContainText('Проверка запущена')
  }
  await expect(task).toBeVisible({ timeout: 20_000 })
  await drawer.getByRole('link', { name: /Открыть в «Дела и сроки»/ }).click()
  await expect(page.getByTestId('task-drawer').getByRole('heading', { level: 2 })).toContainText(
    'Aufenthaltserlaubnis',
  )
})

test('Notfallordner: an entry by hand, its drawer and the printable binder', async ({ page }) => {
  const title = `Hausarzt Dr. Muster ${stamp()}`
  await page.goto('/papers/emergency')
  await page.getByTestId('emergency-manual').click()
  const form = page.getByTestId('emergency-form')
  await form.getByRole('textbox', { name: /Название или имя/ }).fill(title)
  await form.getByRole('textbox', { name: 'Телефон' }).fill('030 1234567')
  await form.getByRole('button', { name: /^Добавить/ }).click()
  await expect(form).toBeHidden()
  await page
    .getByTestId('emergency-items')
    .getByRole('button', { name: new RegExp(title) })
    .click()
  const drawer = page.getByTestId('emergency-drawer')
  await expect(drawer).toContainText('030 1234567')
  await drawer.getByTestId('emergency-drawer-close').click()
  await page.getByTestId('emergency-print').click()
  const open = page.getByTestId('emergency-open')
  await expect(open).toHaveAttribute('href', /\/api\/emergency\/binder\.html\?lang=ru$/)
  const binder = await page.request.get((await open.getAttribute('href')) ?? '')
  expect(binder.ok()).toBe(true)
  expect(await binder.text()).toContain(title)
})

test('Здоровье: private to its person, the settings and an activity', async ({ page }) => {
  await page.goto('/papers/health')
  await expect(page.getByText('Только мои')).toBeVisible()
  await page.getByTestId('health-settings-open').click()
  const settings = page.getByTestId('health-settings')
  const bonus = settings.getByRole('checkbox', { name: 'Участвую в бонусной программе' })
  if (!(await bonus.isChecked())) await settings.getByText('Участвую в бонусной программе').click()
  await settings.getByRole('button', { name: /^Сохранить/ }).click()
  await expect(settings).toBeHidden()
  const note = `Prophylaxe ${stamp()}`
  await page.getByTestId('health-add').click()
  const form = page.getByTestId('health-entry-form')
  await form.getByRole('textbox', { name: /Заметка/ }).fill(note)
  await form.getByRole('button', { name: /^Добавить/ }).click()
  await expect(form).toBeHidden()
  const row = page.getByTestId('health-entry').filter({ hasText: note })
  await row.getByRole('button', { name: /Стоматолог/ }).click()
  await expect(page.getByTestId('health-drawer')).toContainText(note)
})

test('the calendar: its settings in «Система» and the workdays in «Доходы»', async ({ page }) => {
  await page.goto('/system/settings')
  await expect(page.getByTestId('calendar-settings')).toBeVisible()
  await expect(page.getByTestId('drive-settings')).toBeVisible()
  await page.goto('/plan/income')
  await expect(page.getByTestId('workdays')).toBeVisible()
  await page.getByTestId('workdays').getByText('Импорт дней: почта и HiBob').click()
  await expect(page.getByTestId('hibob-feed-state')).toBeVisible()
})

for (const width of [360, 390]) {
  // A phone: touch (pointer: coarse) is what makes the controls 44 px, as on a real device.
  test.describe(`phone ${width}`, () => {
    test.use({ viewport: { width, height: 844 }, isMobile: true, hasTouch: true })
    test(`phone ${width}: no sideways scroll and touch targets of 44 px`, async ({ page }) => {
      for (const path of [
        '/papers/tasks',
        '/papers/tasks?kind=cases',
        '/papers/tasks?view=activity',
        '/papers/tasks?configure=templates',
        '/papers/permits',
        '/papers/permits?view=trips',
        '/papers/permits?view=ready',
        '/papers/emergency',
        '/papers/emergency?view=add',
        '/papers/health',
      ]) {
        await page.goto(path)
        await page.waitForLoadState('networkidle')
        await noSidewaysScroll(page, path)
      }
      // The rows' decisions and the page's buttons are big enough to tap.
      for (const [path, selector] of [
        ['/papers/tasks', '[data-testid="tasks-page"] button:visible'],
        ['/papers/permits', '[data-testid="permits-page"] button:visible'],
        ['/papers/emergency', '[data-testid="emergency-page"] button:visible'],
        ['/papers/health', '[data-testid="health-page"] button:visible'],
      ] as const) {
        await page.goto(path)
        await page.waitForLoadState('networkidle')
        const small = await page.locator(selector).evaluateAll((els) =>
          els
            .map((e) => {
              // A filter chip's button is the inside of the chip, which is the target.
              const r = (e.closest('.ui-filter-bar-chip') ?? e).getBoundingClientRect()
              return {
                name: e.getAttribute('aria-label') ?? e.textContent?.trim() ?? '',
                h: r.height,
              }
            })
            .filter((b) => b.h > 0 && b.h < 44),
        )
        expect(small, path).toEqual([])
      }
    })
  })
}
