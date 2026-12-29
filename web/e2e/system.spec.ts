import {
  type APIRequestContext,
  type Browser,
  expect,
  type Page,
  request as playwrightRequest,
  test,
} from '@playwright/test'

// «Система» against a running instance (make visual with VISUAL_KEEP=1: a seeded production
// build), signed in as Anna. The hub's tabs and the old addresses, Settings' table of contents and
// deep links, list → detail on a phone, no sideways scroll at 360 and 390 on any tab. With
// E2E_BASE_B — a second server on the same database with DEV_AUTH_USER=boris@example.com — the
// privacy between the spouses: Boris sees none of Anna's MCP tokens, export runs, notification
// channels and feeds, and LLM log entries, neither through the RPC API nor on the pages.
// The assertions read the Russian UI: run it apart from smoke.spec.ts, which switches the member's
// stored language while it runs (--workers=1 when both run).
//   E2E_BASE=http://localhost:18640 E2E_BASE_B=http://localhost:18641 npx playwright test -c e2e system
test.skip(!process.env.E2E_BASE, 'set E2E_BASE to the running app to run e2e')
// The assertions read the Russian UI.
test.use({ locale: 'ru-RU' })

const BASE = process.env.E2E_BASE ?? ''
const BASE_B = process.env.E2E_BASE_B ?? ''
const stamp = () => `${Date.now()}-${Math.floor(Math.random() * 1000)}`

// A unary Connect call with the app's CSRF header, as the signed-in member of base.
async function rpc<T>(
  req: APIRequestContext,
  base: string,
  method: string,
  body: unknown = {},
): Promise<T> {
  const res = await req.post(`${base}/lifeholder.${method}`, {
    headers: {
      'Content-Type': 'application/json',
      'Connect-Protocol-Version': '1',
      'X-Lifeholder-CSRF': '1',
      Origin: new URL(base).origin,
    },
    data: body,
  })
  expect(res.ok(), `${method}: ${await res.text()}`).toBe(true)
  return (await res.json()) as T
}

async function noSidewaysScroll(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
  expect(wide).toBe(false)
}

const TABS: readonly (readonly [label: RegExp, path: string, testId: string])[] = [
  [/^Настройки/, '/system/settings', 'settings-page'],
  [/^Источники/, '/system/sources', 'syshealth-page'],
  [/^Автоматизация/, '/system/automation', 'rules-list'],
  [/^Что видели модели/, '/system/llm-log', 'llmlog-page'],
  [/^Экспорт и хранение/, '/system/export', 'export-page'],
  [/^Агенты/, '/system/agents', 'system-agents'],
]

test('hub: the tabs of «Система» and the old addresses', async ({ page }) => {
  await page.goto('/system')
  await expect.poll(() => new URL(page.url()).pathname).toBe('/system/settings')
  await expect(page.getByTestId('hub-tabs').locator('a[data-testid^="hub-tab-"]')).toHaveText(
    TABS.map(([label]) => label),
  )
  for (const [, path, testId] of TABS) {
    await page.goto(path)
    await expect(page.getByTestId(testId)).toBeVisible()
  }
  for (const [from, path, search] of [
    ['/settings', '/system/settings', ''],
    ['/settings/notifications', '/system/settings', '?section=notifications'],
    ['/settings#mcp', '/system/agents', ''],
    ['/settings#redaction', '/system/llm-log', ''],
    ['/health-sources', '/system/sources', ''],
    ['/syshealth', '/system/sources', ''],
    ['/pipelines/runs', '/system/automation/runs', ''],
    ['/llm-log', '/system/llm-log', ''],
    ['/export', '/system/export', ''],
    ['/retention', '/system/retention', ''],
    ['/system/mcp', '/system/agents', ''],
  ] as const) {
    await page.goto(from)
    await expect.poll(() => new URL(page.url()).pathname, { message: from }).toBe(path)
    expect(new URL(page.url()).search, from).toBe(search)
  }
})

test('Настройки: table of contents, deep links, theme only in the profile menu', async ({
  page,
}) => {
  await page.goto('/system/settings?section=household')
  const toc = page.getByTestId('settings-toc')
  await expect(toc.getByTestId('settings-toc-household')).toHaveAttribute('aria-current', 'true')
  await expect(page.getByTestId('settings-history-start')).toBeInViewport()
  await toc.getByTestId('settings-toc-notifications').click()
  await expect.poll(() => new URL(page.url()).search).toBe('?section=notifications')
  await expect(page.getByTestId('notify-settings')).toBeInViewport()
  // The table of contents stays on screen while the page scrolls.
  await page.mouse.wheel(0, 4000)
  await expect(toc).toBeInViewport()
  // Theme and language only in the profile menu; redaction only in «Что видели модели».
  await expect(page.getByTestId('settings-theme')).toHaveCount(0)
  await expect(page.getByText('Скрывать в запросах')).toHaveCount(0)
  // A connection card links its health to «Источники».
  await page.goto('/system/settings?section=connections')
  const links = page.locator('[data-testid^="health-link-"]')
  if ((await links.count()) > 0) {
    await links.first().click()
    await expect.poll(() => new URL(page.url()).pathname).toBe('/system/sources')
    expect(new URL(page.url()).searchParams.get('source')).not.toBeNull()
  }
})

test('every tab fits a phone: list → detail in Settings, no sideways scroll', async ({ page }) => {
  for (const width of [360, 390]) {
    await page.setViewportSize({ width, height: 800 })
    await page.goto('/system/settings')
    // A list of the sections first, then one section with the way back.
    await expect(page.getByTestId('settings-toc-profile')).toBeVisible()
    await expect(page.getByTestId('settings-section-profile')).toBeHidden()
    await page.getByTestId('settings-toc-notifications').click()
    await expect(page.getByTestId('settings-section-notifications')).toBeVisible()
    await expect(page.getByTestId('settings-section-profile')).toBeHidden()
    await noSidewaysScroll(page)
    const back = page.getByTestId('settings-back')
    const box = await back.boundingBox()
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44)
    await back.click()
    await expect(page.getByTestId('settings-toc-profile')).toBeVisible()
    for (const [, path, testId] of TABS) {
      await page.goto(path)
      await expect(page.getByTestId(testId)).toBeVisible()
      await noSidewaysScroll(page)
    }
  }
})

// One MCP tool call with a personal token (the call journal's row), as an MCP client sends it.
async function mcpCall(req: APIRequestContext, base: string, secret: string, tool: string) {
  const res = await req.post(`${base}/mcp`, {
    headers: {
      Authorization: `Bearer ${secret}`,
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: tool, arguments: {} } },
  })
  expect(res.ok(), `mcp ${tool}: ${await res.text()}`).toBe(true)
}

const AGENT_TABS: readonly (readonly [path: string, testId: string])[] = [
  ['/system/agents/autonomy', 'agents-autonomy'],
  ['/system/agents', 'agents-connections'],
  ['/system/agents/instructions', 'agents-instructions'],
  ['/system/agents/schedules', 'agents-schedules'],
  ['/system/agents/calls', 'agents-calls'],
]

// «Система → Агенты» (agents/system-agents.html): a token's scopes and mode, its call in the
// journal, a level set and reset in the autonomy matrix, every tab on a phone.
test('Агенты: autonomy, connections and the call journal', async ({ page, request }) => {
  const s = stamp()
  const name = `Anna agent ${s}`
  const token = await rpc<{ token: { id: string }; secret: string }>(
    request,
    BASE,
    'mcp.v1.TokenService/CreateMcpToken',
    { name, scopes: ['records:plan'], mode: 'MCP_TOKEN_MODE_AUTONOMOUS' },
  )
  await mcpCall(request, BASE, token.secret, 'list_tasks')

  await page.goto('/system/agents')
  const row = page.getByTestId('settings-mcp-token').filter({ hasText: name })
  await expect(row.getByTestId('settings-mcp-access')).toContainText('автономный')
  await expect(row.getByTestId('settings-mcp-access')).toContainText('records:plan')
  await expect(row.getByTestId('settings-mcp-last-call')).toContainText('list_tasks')

  await page.goto(`/system/agents/calls?token=${token.token.id}`)
  const call = page.getByTestId('agents-call').first()
  await expect(call).toContainText('list_tasks')
  await call.getByRole('button', { name: /list_tasks/ }).click()
  await expect(page.getByTestId('agents-call-drawer')).toContainText(name)

  await page.goto('/system/agents/autonomy')
  const kind = page.locator('[data-testid="agents-kind"][data-kind="tasks.update"]')
  const mcp = kind.locator('[data-surface="mcp"]')
  await expect(mcp).toHaveAttribute('data-effective', 'AGENT_APPLY')
  await mcp.getByRole('button').click()
  await page.getByRole('option', { name: 'Запрещено' }).click()
  await expect(mcp).toHaveAttribute('data-effective', 'FORBIDDEN')
  await expect(page.getByTestId('agents-policy-changes')).toContainText('Запрещено')
  await expect(page.getByTestId('agents-can')).toContainText('Агентам запрещено')
  await mcp.getByRole('button').click()
  await page.getByRole('option', { name: 'По умолчанию' }).click()
  await expect(mcp).toHaveAttribute('data-effective', 'AGENT_APPLY')

  for (const width of [360, 390]) {
    await page.setViewportSize({ width, height: 800 })
    for (const [path, testId] of AGENT_TABS) {
      await page.goto(path)
      await expect(page.getByTestId(testId)).toBeVisible()
      await noSidewaysScroll(page)
    }
  }
  // Автономия on a phone: a list of kinds, one opens in a sheet.
  await page.goto('/system/agents/autonomy')
  await expect(page.getByTestId('agents-autonomy-phone')).toBeVisible()
  await page.locator('[data-testid="agents-phone-kind"][data-kind="tasks.update"]').click()
  await expect(page.getByTestId('agents-kind-sheet')).toBeVisible()
  await rpc(request, BASE, 'mcp.v1.TokenService/RevokeMcpToken', { id: token.token.id })
})

// «Инструкции» and «Расписания»: an instruction written and saved as a new version, a schedule
// made in the editor, paused and deleted; a token's masking set in its drawer.
test('Агенты: instructions, schedules and masking', async ({ page, request }) => {
  const s = stamp()
  await page.goto('/system/agents/instructions')
  await page.getByTestId('agents-instruction-new').click()
  const form = page.getByTestId('agents-instruction-form')
  await form.getByLabel(/Текст/).fill(`Bäckerei — Lebensmittel ${s}`)
  await page.getByTestId('agents-instruction-form-save').click()
  const row = page.getByTestId('agents-instruction').filter({ hasText: s })
  await expect(row).toContainText('v1')
  await row.getByText(`Bäckerei — Lebensmittel ${s}`).click()
  await form.getByLabel(/Текст/).fill(`Kaffee und Gebäck — Lebensmittel ${s}`)
  await page.getByTestId('agents-instruction-form-save').click()
  await expect(row).toContainText('v2')

  await page.goto('/system/agents/schedules')
  await page.getByTestId('agents-schedule-new').click()
  const sf = page.getByTestId('agents-schedule-form')
  await sf.getByLabel(/Название/).fill(`Входящие ${s}`)
  await sf.getByLabel(/Что сделать/).fill('Разбери входящие и спланируй категории.')
  await page.getByTestId('agents-schedule-form-save').click()
  const sched = page.getByTestId('agents-schedule').filter({ hasText: `Входящие ${s}` })
  await expect(sched).toContainText('каждый день 07:00')
  await sched.getByText(`Входящие ${s}`).click()
  await page.getByTestId('agents-schedule-pause').click()
  await expect(sched).toContainText('на паузе')
  await page.getByTestId('agents-schedule-delete').click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Удалить' }).click()
  await expect(sched).toHaveCount(0)

  const token = await rpc<{ token: { id: string; mask: string[] } }>(
    request,
    BASE,
    'mcp.v1.TokenService/CreateMcpToken',
    { name: `Masked ${s}` },
  )
  expect(token.token.mask).toContain('iban')
  await page.goto('/system/agents')
  const tok = page.getByTestId('settings-mcp-token').filter({ hasText: `Masked ${s}` })
  await expect(tok.getByTestId('settings-mcp-mask-line')).toContainText('IBAN')
  await tok.getByTestId('settings-mcp-edit').click()
  await page.getByTestId('settings-mcp-mask-amount').click()
  await page.getByTestId('settings-mcp-access-form-save').click()
  await expect(tok.getByTestId('settings-mcp-mask-line')).toContainText('Суммы')
  await rpc(request, BASE, 'mcp.v1.TokenService/RevokeMcpToken', { id: token.token.id })
  const list = await rpc<{ items: { id: string; mine: boolean; text: string }[] }>(
    request,
    BASE,
    'agent.v1.AgentInstructionService/ListInstructions',
  )
  for (const x of list.items.filter((i) => i.text.includes(s))) {
    await rpc(request, BASE, 'agent.v1.AgentInstructionService/DeleteInstruction', { id: x.id })
  }
})

// Boris's own pages and API: a second server on the same database, signed in as him.
async function asBoris(browser: Browser) {
  const context = await browser.newContext({ baseURL: BASE_B, locale: 'ru-RU' })
  const page = await context.newPage()
  const req = await playwrightRequest.newContext({ baseURL: BASE_B })
  return { context, page, req }
}

test.describe('the spouses', () => {
  test.skip(!BASE_B, 'set E2E_BASE_B to a second server signed in as Boris')

  test('Boris sees none of Anna’s MCP tokens, export runs, notifications and LLM log', async ({
    page,
    request,
    browser,
  }) => {
    const s = stamp()
    const me = await rpc<{ me: { email: string } }>(
      request,
      BASE,
      'identity.v1.IdentityService/GetMe',
    )
    const b = await asBoris(browser)
    const boris = await rpc<{ me: { email: string } }>(
      b.req,
      BASE_B,
      'identity.v1.IdentityService/GetMe',
    )
    expect(boris.me.email).not.toBe(me.me.email)

    // Anna's token, export run, notification channel and calendar feed.
    const token = await rpc<{ token: { id: string } }>(
      request,
      BASE,
      'mcp.v1.TokenService/CreateMcpToken',
      { name: `Anna laptop ${s}` },
    )
    const run = await rpc<{ run: { id: string } }>(
      request,
      BASE,
      'export.v1.ExportService/CreateExportRun',
      { preset: 1, lang: 1 },
    ).catch(async () => {
      // One archive at a time: a run from an earlier test may still be building.
      const o = await rpc<{ runs: { id: string }[] }>(
        request,
        BASE,
        'export.v1.ExportService/GetExportOverview',
      )
      return { run: { id: o.runs[0]?.id ?? '' } }
    })
    const channel = `Anna ntfy ${s}`
    const created = await rpc<{ notify_channel: { id: string } }>(
      request,
      BASE,
      'notify.v1.NotifyService/CreateNotifyChannel',
      {
        kind: 1,
        label: channel,
        ntfy_topic: `anna-${s}`,
      },
    )
    await rpc(request, BASE, 'notify.v1.NotifyService/CreateNotifyFeed', { feed: 1 })
    const annaCalls = await rpc<{ items: { id: string }[] }>(
      request,
      BASE,
      'llmlog.v1.LlmLogService/ListLlmCalls',
      { limit: 500 },
    )

    // Anna sees hers on the pages.
    await page.goto('/system/agents')
    await expect(
      page.getByTestId('settings-mcp-token').filter({ hasText: `Anna laptop ${s}` }),
    ).toBeVisible()
    await page.goto('/system/export')
    await expect(page.locator(`[data-testid="export-run"][data-id="${run.run.id}"]`)).toBeVisible()
    await page.goto('/system/settings?section=notifications')
    await expect(page.getByTestId('notify-channels')).toContainText(channel)

    // Boris: not through the API …
    const bt = await rpc<{ items: { id: string; name: string }[] }>(
      b.req,
      BASE_B,
      'mcp.v1.TokenService/ListMcpTokens',
    )
    expect(bt.items.map((x) => x.id)).not.toContain(token.token.id)
    const bx = await rpc<{ runs: { id: string }[] }>(
      b.req,
      BASE_B,
      'export.v1.ExportService/GetExportOverview',
    )
    expect(bx.runs.map((x) => x.id)).not.toContain(run.run.id)
    const bn = await rpc<{ channels: { label: string }[]; feeds: unknown[] }>(
      b.req,
      BASE_B,
      'notify.v1.NotifyService/GetNotifySettings',
    )
    expect(bn.channels.map((x) => x.label)).not.toContain(channel)
    const bl = await rpc<{ items: { id: string }[] }>(
      b.req,
      BASE_B,
      'llmlog.v1.LlmLogService/ListLlmCalls',
      { limit: 500 },
    )
    const borisIds = new Set(bl.items.map((x) => x.id))
    expect(annaCalls.items.filter((x) => borisIds.has(x.id))).toEqual([])

    // … nor on his pages.
    await b.page.goto('/system/agents')
    await expect(b.page.getByTestId('system-agents')).toBeVisible()
    await expect(b.page.getByText(`Anna laptop ${s}`)).toHaveCount(0)
    await b.page.goto('/system/export')
    await expect(b.page.getByTestId('export-page')).toBeVisible()
    await expect(b.page.locator(`[data-testid="export-run"][data-id="${run.run.id}"]`)).toHaveCount(
      0,
    )
    await b.page.goto('/system/settings?section=notifications')
    await expect(b.page.getByTestId('notify-settings')).toBeVisible()
    await expect(b.page.getByText(channel)).toHaveCount(0)
    await b.page.goto('/system/llm-log')
    await expect(b.page.getByTestId('llmlog-page')).toBeVisible()
    for (const c of annaCalls.items.slice(0, 5)) {
      await expect(b.page.locator(`[data-testid="llmlog-call"][data-id="${c.id}"]`)).toHaveCount(0)
    }

    await rpc(request, BASE, 'mcp.v1.TokenService/RevokeMcpToken', { id: token.token.id })
    // At most 5 channels per person: the next run needs room for its own.
    await rpc(request, BASE, 'notify.v1.NotifyService/DeleteNotifyChannel', {
      id: created.notify_channel.id,
    })
    await b.context.close()
    await b.req.dispose()
  })
  // Home's sources line and «Источники» read one overview: the same «ok of all» for each spouse.
  test('Home and «Источники» agree on the sources, for both spouses', async ({ page, browser }) => {
    const b = await asBoris(browser)
    for (const p of [page, b.page]) {
      await p.goto('/system/sources')
      const kpi = p.getByTestId('syshealth-kpi-sources').locator('.kit-kpi-strip-value')
      await expect(kpi).toHaveText(/^\d+\/\d+$/)
      const [ok, total] = ((await kpi.textContent()) ?? '').split('/')
      await p.goto('/')
      await expect(p.getByTestId('home-sources')).toContainText(`Источники ${ok} из ${total}`)
    }
    await b.context.close()
    await b.req.dispose()
  })
  test('Boris sees none of Anna’s agent calls, tokens and autonomy policy', async ({
    page,
    request,
    browser,
  }) => {
    const s = stamp()
    const name = `Anna journal ${s}`
    const token = await rpc<{ token: { id: string }; secret: string }>(
      request,
      BASE,
      'mcp.v1.TokenService/CreateMcpToken',
      { name, allow_write: true },
    )
    await mcpCall(request, BASE, token.secret, 'list_tasks')
    await rpc(request, BASE, 'agent.v1.AgentPolicyService/SetAgentPolicy', {
      action_kind: 'tasks.update',
      surface: 'SURFACE_MCP',
      mode: 'MODE_FORBIDDEN',
    })
    const annaCalls = await rpc<{ items: { id: string; token_id?: string }[] }>(
      request,
      BASE,
      'agent.v1.AgentCallService/ListAgentCalls',
      { token_id: token.token.id },
    )
    expect(annaCalls.items.length).toBeGreaterThan(0)
    await page.goto('/system/agents/calls')
    await expect(page.getByTestId('agents-call').filter({ hasText: name }).first()).toBeVisible()

    const b = await asBoris(browser)
    const bc = await rpc<{ items: { id: string; token_id?: string; client_label: string }[] }>(
      b.req,
      BASE_B,
      'agent.v1.AgentCallService/ListAgentCalls',
      { page_size: 200 },
    )
    const ids = new Set(bc.items.map((x) => x.id))
    expect(annaCalls.items.filter((x) => ids.has(x.id))).toEqual([])
    expect(bc.items.map((x) => x.client_label)).not.toContain(name)
    const ba = await rpc<{
      kinds: { action_kind: string; surfaces: { surface: string; effective: string }[] }[]
      policies: { action_kind?: string; token_id?: string }[]
    }>(b.req, BASE_B, 'agent.v1.AgentPolicyService/GetAutonomy')
    expect(ba.policies.map((p) => p.token_id)).not.toContain(token.token.id)
    // Anna's forbidden is hers: Boris's own matrix still lets his agents apply.
    const tasks = ba.kinds.find((k) => k.action_kind === 'tasks.update')
    expect(tasks?.surfaces.find((x) => x.surface === 'SURFACE_MCP')?.effective).toBe(
      'MODE_AGENT_APPLY',
    )
    await b.page.goto('/system/agents/calls')
    await expect(b.page.getByTestId('agents-calls')).toBeVisible()
    await expect(b.page.getByText(name)).toHaveCount(0)
    await b.page.goto('/system/agents/autonomy')
    await expect(b.page.getByTestId('agents-autonomy')).toBeVisible()
    await expect(
      b.page.locator('[data-testid="agents-kind"][data-kind="tasks.update"] [data-surface="mcp"]'),
    ).toHaveAttribute('data-effective', 'AGENT_APPLY')

    // Anna's schedule and private instruction stay hers; her shared one Boris sees.
    const sched = await rpc<{ schedule: { id: string } }>(
      request,
      BASE,
      'agent.v1.AgentScheduleService/CreateSchedule',
      { schedule: { name: `Anna sched ${s}`, prompt: 'p', rrule: 'FREQ=DAILY;BYHOUR=7' } },
    )
    const priv = await rpc<{ instruction: { id: string } }>(
      request,
      BASE,
      'agent.v1.AgentInstructionService/CreateInstruction',
      { text: `Anna privat ${s}` },
    )
    const shared = await rpc<{ instruction: { id: string } }>(
      request,
      BASE,
      'agent.v1.AgentInstructionService/CreateInstruction',
      { text: `Anna shared ${s}`, visibility: 'VISIBILITY_HOUSEHOLD' },
    )
    const bs = await rpc<{ items: { id: string }[] }>(
      b.req,
      BASE_B,
      'agent.v1.AgentScheduleService/ListSchedules',
    )
    expect(bs.items.map((x) => x.id)).not.toContain(sched.schedule.id)
    const bi = await rpc<{ items: { id: string; pending: boolean }[] }>(
      b.req,
      BASE_B,
      'agent.v1.AgentInstructionService/ListInstructions',
    )
    expect(bi.items.map((x) => x.id)).not.toContain(priv.instruction.id)
    expect(bi.items.map((x) => x.id)).toContain(shared.instruction.id)
    // Anna's shared instruction does not steer Boris's agents until he accepts it.
    expect(bi.items.find((x) => x.id === shared.instruction.id)?.pending).toBe(true)
    await b.page.goto('/system/agents/schedules')
    await expect(b.page.getByTestId('agents-schedules')).toBeVisible()
    await expect(b.page.getByText(`Anna sched ${s}`)).toHaveCount(0)
    await b.page.goto('/system/agents/instructions')
    await expect(b.page.getByText(`Anna shared ${s}`)).toBeVisible()
    await expect(b.page.getByText(`Anna privat ${s}`)).toHaveCount(0)
    await b.page.getByText(`Anna shared ${s}`).click()
    const pending = b.page.getByTestId('agents-instruction-pending')
    await expect(pending).toContainText('принять / отклонить')
    await pending.getByTestId('agents-instruction-accept').click()
    await expect(pending).toHaveCount(0)
    const accepted = await rpc<{
      items: { id: string; pending: boolean; accepted_version: number }[]
    }>(b.req, BASE_B, 'agent.v1.AgentInstructionService/ListInstructions')
    const mine = accepted.items.find((x) => x.id === shared.instruction.id)
    expect(mine?.pending).toBe(false)
    expect(mine?.accepted_version).toBe(1)
    await rpc(request, BASE, 'agent.v1.AgentScheduleService/DeleteSchedule', {
      id: sched.schedule.id,
    })
    for (const id of [priv.instruction.id, shared.instruction.id]) {
      await rpc(request, BASE, 'agent.v1.AgentInstructionService/DeleteInstruction', { id })
    }

    await rpc(request, BASE, 'agent.v1.AgentPolicyService/SetAgentPolicy', {
      action_kind: 'tasks.update',
      surface: 'SURFACE_MCP',
    })
    await rpc(request, BASE, 'mcp.v1.TokenService/RevokeMcpToken', { id: token.token.id })
    await b.context.close()
    await b.req.dispose()
  })
})
