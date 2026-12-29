import { expect, type Page, type Route, test } from '@playwright/test'

// «Входящие» against a running instance (make visual with VISUAL_KEEP=1: a production build, so
// the share-target service worker is registered). The hub's four tabs and the old addresses; the
// mail tab's list-detail with J/K and a message whose text stays text — the demo seed has no Gmail,
// so the mail RPCs are answered here; «Захват» files a picked PDF through the offline outbox
// (offline first, sent once the network is back) and takes a file the phone's share sheet POSTs
// to /capture/share through the worker; «Не распознано» and «Решения» open.
//   E2E_BASE=http://localhost:18640 npx playwright test -c e2e inbox
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const params = (page: Page) => new URL(page.url()).searchParams

// A segment of a SegmentedControl: React Aria keeps the radio visually hidden inside its label.
const segment = (page: Page, name: RegExp) =>
  page.locator('label', { has: page.getByRole('radio', { name }) })

const EVIL = 'https://evil.example/pay?iban=DE00'

const emails = [
  {
    id: '00000000-0000-4000-8000-0000000000e1',
    accountEmail: 'anna@example.de',
    gmailUrl: 'https://mail.google.com/mail/#all/1',
    fromName: 'Hausverwaltung Muster',
    fromAddr: 'abrechnung@hv-muster.example',
    subject: 'Nebenkostenabrechnung 2025',
    snippet: 'anbei',
    receivedAt: new Date().toISOString(),
    kind: 'EMAIL_KIND_INVOICE',
    labels: [],
    inInbox: true,
    done: false,
    extractions: [],
  },
  {
    id: '00000000-0000-4000-8000-0000000000e2',
    accountEmail: 'anna@example.de',
    gmailUrl: 'https://mail.google.com/mail/#all/2',
    fromName: 'Muster GmbH',
    fromAddr: 'rechnung@muster.example',
    subject: 'Rechnung RE 2026-311',
    snippet: 'Rechnung',
    receivedAt: new Date(Date.now() - 3 * 86_400_000).toISOString(),
    kind: 'EMAIL_KIND_INVOICE',
    labels: [],
    inInbox: false,
    done: true,
    extractions: [],
  },
]

// The mail RPCs of a linked Gmail with two messages (Connect's JSON over POST).
async function fakeMail(page: Page) {
  await page.route('**/lifeholder.mail.v1.MailService/*', async (route: Route) => {
    const method = new URL(route.request().url()).pathname.split('/').pop()
    const body = (route.request().postDataJSON() ?? {}) as { id?: string }
    const answers: Record<string, unknown> = {
      GetGoogleAccount: {
        account: {
          configured: true,
          linked: true,
          email: 'anna@example.de',
          status: 'ACCOUNT_STATUS_ACTIVE',
          capabilities: ['CAPABILITY_GMAIL'],
          backfillStatus: 'BACKFILL_STATUS_DONE',
          lastSyncAt: new Date().toISOString(),
        },
      },
      GetMailSummary: { summary: { triage: 1 } },
      ListEmails: { items: emails },
      ListEmailMonths: { items: [] },
      GetEmail: {
        email: {
          ...(emails.find((e) => e.id === body.id) ?? emails[0]),
          to: 'anna@example.de',
          bodyText: `Sehr geehrte Frau Muster,\nzahlen Sie hier: ${EVIL}\n<img src=x onerror="alert(1)"><b>fett</b>`,
        },
      },
    }
    const json = answers[method ?? '']
    if (json === undefined) return route.fulfill({ status: 404, json: { code: 'unimplemented' } })
    return route.fulfill({ json })
  })
}

test('hub: Почта · Захват · Не распознано · Решения, and the old addresses', async ({ page }) => {
  await page.goto('/inbox')
  const tabs = page.getByTestId('hub-tabs')
  await expect(tabs.locator('a[data-testid^="hub-tab-"]')).toHaveText([
    /^Почта/,
    /^Захват/,
    /^Не распознано/,
    /^Решения/,
  ])
  for (const [from, path, want] of [
    ['/inbox/receipts', '/inbox', { view: 'receipts' }],
    ['/inbox/all?email=e1', '/inbox', { view: 'all', open: 'email:e1' }],
    ['/inbox?tab=orders', '/inbox', { view: 'orders' }],
    ['/inbox/shipments', '/obligations/warranty', { view: 'parcels' }],
    ['/capture', '/inbox/capture', {}],
  ] as const) {
    await page.goto(from)
    await expect.poll(() => new URL(page.url()).pathname).toBe(path)
    for (const [k, v] of Object.entries(want)) await expect.poll(() => params(page).get(k)).toBe(v)
  }
  await page
    .getByTestId('hub-tabs')
    .getByRole('link', { name: /^Не распознано/ })
    .click()
  await expect(page).toHaveURL(/\/inbox\/unparsed/)
  await expect(page.getByRole('heading', { level: 1, name: 'Входящие' })).toBeVisible()
  await page
    .getByTestId('hub-tabs')
    .getByRole('link', { name: /^Решения/ })
    .click()
  await expect(page).toHaveURL(/\/inbox\/decisions/)
})

test('mail: list and message side by side, J/K walk, untrusted text stays text', async ({
  page,
}) => {
  await fakeMail(page)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/inbox')
  await expect(page.getByTestId('scope-private')).toHaveText('Только мои')
  const list = page.getByRole('region', { name: 'Письма' })
  await expect(list.getByText('Nebenkostenabrechnung 2025')).toBeVisible()
  await page.keyboard.press('j')
  await expect.poll(() => params(page).get('open')).toBe(`email:${emails[0]?.id}`)
  const pane = page.getByRole('region', { name: 'Nebenkostenabrechnung 2025' })
  await expect(pane).toContainText('только вам')
  await expect(list).toBeVisible()
  await page.keyboard.press('j')
  await expect.poll(() => params(page).get('open')).toBe(`email:${emails[1]?.id}`)
  await page.keyboard.press('k')
  await expect.poll(() => params(page).get('open')).toBe(`email:${emails[0]?.id}`)
  const body = pane.getByTestId('mail-body')
  await expect(body).toContainText('<b>fett</b>')
  await expect(body.locator('img, b, a')).toHaveCount(0)
  // The address in the text asks before it opens.
  await body.getByRole('button', { name: /evil\.example/ }).click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog).toContainText(EVIL)
  await dialog.getByRole('button', { name: 'Отмена' }).click()
})

test('mail on a phone: the message takes the screen and goes back to the list', async ({
  page,
}) => {
  await fakeMail(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/inbox')
  const list = page.getByRole('region', { name: 'Письма' })
  await list.getByText('Nebenkostenabrechnung 2025').click()
  const pane = page.getByRole('region', { name: 'Nebenkostenabrechnung 2025' })
  await expect(pane).toBeVisible()
  await expect(list).toBeHidden()
  await pane.getByRole('button', { name: 'К списку' }).click()
  await expect(list).toBeVisible()
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
  expect(wide).toBe(false)
})

test('capture: a PDF waits in the outbox offline and goes once the network is back', async ({
  page,
  context,
}) => {
  await page.goto('/inbox/capture')
  await expect(page.getByRole('heading', { name: 'Добавить' })).toBeVisible()
  const name = `Mietvertrag-${Date.now()}.pdf`
  await context.setOffline(true)
  await page.getByTestId('capture-pick-input').setInputFiles({
    name,
    mimeType: 'application/pdf',
    buffer: Buffer.from('%PDF-1.4\n% offline outbox e2e\n'),
  })
  const item = page.getByRole('article', { name })
  await segment(page, /^Документ/).click()
  await item.getByRole('button', { name: 'Сохранить' }).click()
  const queue = page.getByTestId('capture-outbox')
  await expect(queue.getByText(name)).toBeVisible()
  await expect(queue).toContainText('ждёт сети')
  await expect(page.getByTestId('capture-offline')).toContainText('Нет сети')
  await context.setOffline(false)
  await expect(page.getByTestId('capture-sent')).toHaveText('Отправлено: 1')
  await expect(queue.getByText(name)).toBeHidden()
})

test('share target: a file the share sheet posts waits on «Захват» to be filed', async ({
  page,
}) => {
  await page.goto('/inbox/capture')
  // The worker controls the page once it is active (it claims its clients).
  await page.evaluate(async () => {
    await navigator.serviceWorker.ready
  })
  if (!(await page.evaluate(() => navigator.serviceWorker.controller !== null))) await page.reload()
  expect(await page.evaluate(() => navigator.serviceWorker.controller !== null)).toBe(true)
  const name = `Rechnung_11_${Date.now()}.pdf`
  // The phone's share sheet: a multipart POST of the manifest's share_target to /capture/share.
  await page.evaluate((file) => {
    const form = document.createElement('form')
    form.method = 'POST'
    form.action = '/capture/share'
    form.enctype = 'multipart/form-data'
    const title = document.createElement('input')
    title.name = 'title'
    title.value = 'Rechnung November'
    const input = document.createElement('input')
    input.type = 'file'
    input.name = 'files'
    const dt = new DataTransfer()
    dt.items.add(new File(['%PDF-1.4\n% share target e2e\n'], file, { type: 'application/pdf' }))
    input.files = dt.files
    form.append(title, input)
    document.body.append(form)
    form.submit()
  }, name)
  await expect.poll(() => new URL(page.url()).pathname).toBe('/inbox/capture')
  await expect.poll(() => params(page).get('share') ?? '').not.toBe('')
  const item = page.getByRole('article', { name: 'Rechnung November' })
  await expect(item).toContainText(name)
  await expect(item).toContainText('видите только вы')
  await segment(page, /^Документ/).click()
  await item.getByRole('button', { name: 'Сохранить' }).click()
  await expect(page.getByTestId('capture-sent')).toHaveText('Отправлено: 1')
  await expect(item).toBeHidden()
})

test('unparsed and decisions: the lists open with their states', async ({ page }) => {
  await page.goto('/inbox/unparsed')
  await expect(
    page.getByText(/Всё распознано|Не удалось разобрать|Похоже на одну бумагу/).first(),
  ).toBeVisible()
  await page.goto('/inbox/decisions')
  await expect(page.getByRole('link', { name: 'Все решения' })).toBeVisible()
})
