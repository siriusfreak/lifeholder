import { expect, type Page, test } from '@playwright/test'

// «Бумаги и дела» against a running instance (make visual with VISUAL_KEEP=1: a seeded production
// build). The hub's six tabs and the old addresses; «Документы» as a working table with one filter
// bar, J/K and the document's page; the page's aside tabs and «Изменить»; «Поделиться…» making a real
// link that «Документы → Ссылки» lists and revokes; the Notfallordner's «Поделиться…»; no sideways
// scroll at 360 and 390. Each test uploads its own PDF, so the seed's documents are only extras.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e papers
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const params = (page: Page) => new URL(page.url()).searchParams

// A one-page PDF with a text line (enough for the viewer; reading it is the worker's business).
function pdf(text: string): Buffer {
  const content = `BT /F1 18 Tf 72 720 Td (${text}) Tj ET`
  const objs = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
    `<< /Length ${content.length} >>\nstream\n${content}\nendstream`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
  ]
  let out = '%PDF-1.4\n'
  const at: number[] = []
  objs.forEach((o, i) => {
    at.push(out.length)
    out += `${i + 1} 0 obj\n${o}\nendobj\n`
  })
  const xref = out.length
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`
  for (const a of at) out += `${String(a).padStart(10, '0')} 00000 n \n`
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

// Uploads a private PDF as the signed-in person and returns its id.
async function upload(page: Page, name: string): Promise<string> {
  const res = await page.request.post('/api/documents', {
    headers: { 'X-Lifeholder-CSRF': '1', Origin: new URL(process.env.E2E_BASE ?? '').origin },
    multipart: {
      visibility: 'private',
      file: { name, mimeType: 'application/pdf', buffer: pdf(name) },
    },
  })
  expect(res.ok(), await res.text()).toBe(true)
  return ((await res.json()) as { id: string }).id
}

async function noSidewaysScroll(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
  expect(wide).toBe(false)
}

test('hub: the six tabs of «Бумаги и дела» and the old addresses', async ({ page }) => {
  const id = await upload(page, `Altadresse-${Date.now()}.pdf`)
  await page.goto('/papers')
  await expect.poll(() => new URL(page.url()).pathname).toBe('/papers/documents')
  await expect(page.getByTestId('hub-tabs').locator('a[data-testid^="hub-tab-"]')).toHaveText([
    /^Документы/,
    /^Личные документы/,
    /^Дела и сроки/,
    /^Налоги/,
    /^Notfallordner/,
    /^Здоровье/,
  ])
  for (const [from, path, want] of [
    ['/documents', '/papers/documents', {}],
    ['/papers/documents?filter=scan', '/papers/documents', { source: 'drive' }],
    ['/papers/documents?view=grid&q=x', '/papers/documents', { q: 'x' }],
    ['/papers/documents?filter=failed', '/inbox/unparsed', {}],
    ['/papers/documents?filter=payroll&year=2025', '/plan/income', { year: '2025' }],
    [`/documents?doc=${id}`, `/papers/documents/${id}`, {}],
    [`/papers/documents?open=document:${id}`, `/papers/documents/${id}`, {}],
    ['/share', '/papers/documents/links', {}],
    ['/papers/share', '/papers/documents/links', {}],
    ['/permits', '/papers/permits', {}],
    ['/emergency', '/papers/emergency', {}],
  ] as const) {
    await page.goto(from)
    await expect.poll(() => new URL(page.url()).pathname, { message: from }).toBe(path)
    for (const [k, v] of Object.entries(want)) await expect.poll(() => params(page).get(k)).toBe(v)
    await expect.poll(() => params(page).get('filter'), { message: from }).toBeNull()
    await expect.poll(() => params(page).get('view'), { message: from }).toBeNull()
  }
})

test('documents: one filter bar, J/K and the document page with its aside and form', async ({
  page,
}) => {
  const name = `RechnungE2E${Date.now()}`
  const id = await upload(page, `${name}.pdf`)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/papers/documents')
  await expect(page.getByRole('heading', { level: 1, name: 'Бумаги и дела' })).toBeVisible()
  // The header's scope applies to the list.
  await expect(page.getByRole('radiogroup', { name: 'Чьи данные' })).toBeVisible()
  const search = page.getByTestId('documents-search')
  await search.fill(name)
  await search.press('Enter')
  await expect.poll(() => params(page).get('q')).toBe(name)
  // The file's name is under the name the server read from it.
  const row = page.getByTestId('document-row').filter({ hasText: `${name}.pdf` })
  await expect(row).toContainText('Приватно')
  // J walks the rows; ↵ opens the one under the cursor.
  const rows = page.getByTestId('document-row')
  const index = await rows.evaluateAll(
    (els, file) => els.findIndex((e) => e.textContent?.includes(file)),
    `${name}.pdf`,
  )
  // Out of the search field first: keys typed there are text.
  await page.getByRole('heading', { level: 1, name: 'Бумаги и дела' }).click()
  for (let i = 0; i <= index; i++) await page.keyboard.press('j')
  await page.keyboard.press('Enter')
  await expect.poll(() => new URL(page.url()).pathname).toBe(`/papers/documents/${id}`)
  await expect(page.getByTestId('document-viewer')).toBeVisible()

  const aside = page.getByTestId('document-detail')
  await expect(aside.getByRole('tab')).toHaveText(['Сведения', /^Страницы/, 'Обсуждение'])
  await aside.getByRole('tab', { name: /^Страницы/ }).click()
  await expect.poll(() => params(page).get('tab')).toBe('pages')
  await expect(aside.getByTestId('document-pages')).toBeVisible()
  await aside.getByRole('tab', { name: 'Обсуждение' }).click()
  await expect(aside).toContainText('обсуждение видите только вы')

  await page.getByRole('button', { name: 'Изменить' }).click()
  const form = page.getByRole('dialog')
  await form.getByRole('textbox', { name: /Где лежит оригинал/ }).fill('Ordner E2E')
  await form.getByRole('button', { name: /^Сохранить/ }).click()
  await expect(form).toBeHidden()
  await aside.getByRole('tab', { name: 'Сведения' }).click()
  await expect(aside.getByTestId('document-original')).toHaveText('Ordner E2E')

  // Back to the list as it was.
  await page.getByTestId('document-back').click()
  await expect.poll(() => new URL(page.url()).pathname).toBe('/papers/documents')
  await expect.poll(() => params(page).get('q')).toBe(name)
})

test('share: «Поделиться…» makes a link that «Ссылки» lists and revokes', async ({ page }) => {
  const name = `Mietschuldenfreiheit-${Date.now()}`
  const id = await upload(page, `${name}.pdf`)
  const recipient = `Hausverwaltung Muster ${Date.now()}`
  await page.goto(`/papers/documents/${id}`)
  await page.getByRole('button', { name: 'Поделиться…' }).click()
  const form = page.getByRole('dialog', { name: 'Поделиться…' })
  // The document is picked (named as the server read it).
  await expect(form.getByTestId('share-picked').getByRole('checkbox')).toHaveCount(1)
  await form.getByRole('textbox', { name: /Кому/ }).fill(recipient)
  await form.getByRole('button', { name: /^Создать ссылку/ }).click()
  const link = page.getByRole('textbox', { name: 'Ссылка готова' })
  await expect(link).toHaveValue(/\/share\//)
  await page.getByRole('button', { name: /^Готово/ }).click()

  await page.goto('/papers/documents/links')
  const row = page.getByTestId('share-bundle').filter({ hasText: recipient })
  await expect(row).toContainText('действует')
  await row.getByText(recipient).click()
  const drawer = page.getByTestId('share-detail')
  // The one document it hands out (named as the server read it), not opened yet.
  await expect(drawer).toContainText('скачан 0 раз')
  await drawer.getByRole('button', { name: 'Отозвать сейчас' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Отозвать сейчас' }).click()
  await expect(row).toContainText('отозвана')
})

test('Notfallordner: «Поделиться…» opens a link with the binder', async ({ page }) => {
  await page.goto('/papers/emergency')
  await page.getByTestId('emergency-share').click()
  const form = page.getByRole('dialog', { name: 'Поделиться…' })
  await expect(form.getByRole('textbox', { name: /Кому/ })).toBeVisible()
  await form.getByRole('button', { name: 'Отмена' }).click()
  await expect(form).toBeHidden()
})

for (const width of [360, 390]) {
  test(`phone ${width}: the papers pages do not scroll sideways`, async ({ page }) => {
    const id = await upload(page, `Handy-${width}-${Date.now()}.pdf`)
    await page.setViewportSize({ width, height: 844 })
    for (const path of [
      '/papers/documents',
      `/papers/documents/${id}`,
      `/papers/documents/${id}?tab=pages`,
      '/papers/documents/links',
      '/papers/emergency',
    ]) {
      await page.goto(path)
      await page.waitForLoadState('networkidle')
      await noSidewaysScroll(page)
    }
    // The tabs of the hub scroll on their own, the page does not.
    await page.goto('/papers/documents')
    await expect(page.getByTestId('hub-tabs')).toBeVisible()
    await noSidewaysScroll(page)
  })
}
