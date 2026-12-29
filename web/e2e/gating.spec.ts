import { expect, test } from '@playwright/test'

// Optional modules in the browser (ADR 0001 §6, §10) against a server started with
// LIFEHOLDER_DISABLE: E2E_DISABLED names the same units (commas). The web module of a disabled unit
// has no navigation entry (sidebar hub, hub tab, ⌘K), its address answers «not found», and the
// chunk of its page is never fetched, not even when the address is opened directly. A unit of the
// table that is not disabled shows as usual, so one run checks both sides.
//   LIFEHOLDER_DISABLE=rent,pension …          (the server, a production or dev build)
//   E2E_BASE=http://localhost:18640 E2E_DISABLED=rent,pension npx playwright test -c e2e gating
test.skip(
  !process.env.E2E_BASE || !process.env.E2E_DISABLED,
  "set E2E_BASE and E2E_DISABLED (the server's LIFEHOLDER_DISABLE) to run the gating e2e",
)
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const disabled = new Set(
  (process.env.E2E_DISABLED ?? '')
    .split(/[\s,]+/)
    .map((u) => u.trim().toLowerCase())
    .filter(Boolean),
)

// Where each optional unit's web module lives: the page, the label of its tab in the hub, the file
// of its chunk (assets/<Name>-<hash>.js in a build, /src/modules/<m>/<Name>.tsx under Vite).
const PAGES: Record<string, { path: string; label: string; chunk: string }> = {
  rent: { path: '/obligations/rent', label: 'Аренда', chunk: 'RentPage' },
  utilities: { path: '/obligations/utilities', label: 'Коммуналка', chunk: 'UtilitiesPage' },
  dunning: { path: '/obligations/dunning', label: 'Mahnungen', chunk: 'DunningPage' },
  inventory: { path: '/obligations/inventory', label: 'Страхование', chunk: 'InventoryPage' },
  pension: { path: '/plan/pension', label: 'Пенсия', chunk: 'PensionPage' },
  settle: { path: '/plan/settle', label: 'Расчёты между нами', chunk: 'SettlePage' },
  health: { path: '/papers/health', label: 'Здоровье', chunk: 'HealthPage' },
  permits: { path: '/papers/permits', label: 'Личные документы', chunk: 'PermitsPage' },
  emergency: { path: '/papers/emergency', label: 'Notfallordner', chunk: 'EmergencyPage' },
}

const hubOf = (path: string) => `/${path.split('/')[1]}`
const chunkRe = (name: string) => new RegExp(`/${name}(-[\\w-]+)?\\.(js|tsx)(\\?|$)`)

test('GetMe lists the units the server runs, without the disabled ones', async ({ page }) => {
  const res = await page.request.post(
    `${process.env.E2E_BASE}/lifeholder.identity.v1.IdentityService/GetMe`,
    {
      headers: {
        'Content-Type': 'application/json',
        'Connect-Protocol-Version': '1',
        'X-Lifeholder-CSRF': '1',
        Origin: new URL(process.env.E2E_BASE ?? '').origin,
      },
      data: {},
    },
  )
  expect(res.ok()).toBe(true)
  const me = (await res.json()) as { me: { enabled_modules?: string[]; enabledModules?: string[] } }
  const units = me.me.enabled_modules ?? me.me.enabledModules ?? []
  expect(units).toContain('identity')
  for (const u of disabled) expect(units, u).not.toContain(u)
})

for (const [unit, p] of Object.entries(PAGES)) {
  test(`${unit}: ${disabled.has(unit) ? 'no tab, no page, no chunk' : 'its tab and page'}`, async ({
    page,
  }) => {
    const fetched: string[] = []
    page.on('request', (r) => fetched.push(new URL(r.url()).pathname))

    // The hub's tabs, from another page of the hub.
    await page.goto(hubOf(p.path))
    const tabs = page.getByTestId('hub-tabs')
    await expect(tabs.locator('a[data-testid^="hub-tab-"]').first()).toBeVisible()
    const tab = tabs.getByRole('link', { name: new RegExp(`^${p.label}`) })

    if (disabled.has(unit)) {
      await expect(tab).toHaveCount(0)
      // ⌘K finds no section of it.
      await page.keyboard.press('ControlOrMeta+k')
      const dialog = page.getByRole('dialog')
      await expect(dialog).toBeVisible()
      await page.keyboard.type(p.label)
      await expect(dialog.getByRole('option', { name: new RegExp(`^${p.label}`) })).toHaveCount(0)
      await page.keyboard.press('Escape')
      // The address itself: «not found», and the page's chunk never loads.
      await page.goto(p.path)
      await expect(page.getByTestId('not-found')).toBeVisible()
      await page.waitForLoadState('networkidle')
      expect(fetched.filter((f) => chunkRe(p.chunk).test(f))).toEqual([])
    } else {
      await expect(tab).toHaveCount(1)
      await page.goto(p.path)
      await expect(page.getByTestId('not-found')).toHaveCount(0)
      await expect.poll(() => fetched.some((f) => chunkRe(p.chunk).test(f))).toBe(true)
    }
  })
}
