import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { email, extraction, mailHandlers } from './mailTestData.ts'

// The main scenario of «Входящие → Почта», written before the tab moves to lifeholder.mail.v1 and
// the mockup (stage 6, papers/inbox-mail.html): the mail list grouped by day, a message opened with
// its facts and text, marked done, its receipt shared with the household and the message archived
// in Gmail; the receipts list; an old link to a message. Mail text is untrusted: a link in it is
// never a live link and markup in it stays text. The backend is the REST API's MSW handlers and
// every step reads the screen as a person does, so it holds for the old page and the rewritten one.

setupMswServer()

const EVIL = 'https://evil.example/pay?iban=DE00'

const body = `Sehr geehrte Frau Muster,
anbei Ihre Rechnung. Zahlen Sie hier: ${EVIL}
<img src="x" onerror="alert(1)"><b>fett</b>`

const second = email({
  id: 'e2',
  kind: 'invoice',
  from_name: 'Muster GmbH',
  from_addr: 'rechnung@muster.example',
  subject: 'Rechnung RE 2026-311',
  received_at: '2026-11-17T09:10:00Z',
  extractions: [],
  body_text: 'Rechnung anbei.',
})

interface Sent {
  path: string
  body: unknown
}

function backend(sent: Sent[]) {
  const mail = email({ body_text: body })
  // MSW takes the first matching handler: the defaults go last.
  server.use(
    http.get('*/api/mail/emails', () => HttpResponse.json({ items: [mail, second] })),
    http.get('*/api/mail/emails/e1', () => HttpResponse.json(mail)),
    http.get('*/api/mail/emails/e2', () => HttpResponse.json(second)),
    http.post('*/api/mail/emails/:id/done', async ({ request, params }) => {
      const b = (await request.json()) as { done: boolean }
      sent.push({ path: `done/${String(params.id)}`, body: b })
      return HttpResponse.json({ ...mail, done: b.done })
    }),
    http.post('*/api/mail/emails/:id/actions', async ({ request, params }) => {
      const b = await request.json()
      sent.push({ path: `actions/${String(params.id)}`, body: b })
      return HttpResponse.json(
        { id: 'a1', kind: 'gmail.archive', status: 'approved', created_at: '2026-11-20T10:00:00Z' },
        { status: 201 },
      )
    }),
    http.patch('*/api/mail/extractions/:id', async ({ request, params }) => {
      const b = (await request.json()) as { visibility: 'private' | 'household' }
      sent.push({ path: `extraction/${String(params.id)}`, body: b })
      return HttpResponse.json(extraction({ visibility: b.visibility }))
    }),
    ...mailHandlers(),
  )
}

// A choice between the mail's lists, named as the person reads it: a tab link of the old page or a
// radio of the rewritten one's filter.
function choice(name: RegExp): HTMLElement {
  for (const role of ['link', 'radio', 'tab', 'button'] as const) {
    const found = screen.queryAllByRole(role, { name })
    if (found[0]) return found[0]
  }
  throw new Error(`no choice ${name}`)
}

async function detail(): Promise<HTMLElement> {
  return screen.findByRole('region', { name: /eBon|REWE/ })
}

describe('Входящие → Почта: main scenario', () => {
  let sent: Sent[]
  beforeEach(() => {
    sent = []
    backend(sent)
  })

  it('opens a message from the day-grouped list, marks it done, shares its receipt and archives it', async () => {
    const { user, router } = renderApp({ path: '/inbox' })
    const list = await screen.findByRole('region', { name: 'Письма' })
    // Grouped by day, newest first.
    expect(await within(list).findByText('Dein eBon vom 18.11.2026')).toBeInTheDocument()
    expect(within(list).getByText('Rechnung RE 2026-311')).toBeInTheDocument()
    const days = within(list).getAllByRole('heading', { level: 3 })
    expect(days.length).toBeGreaterThanOrEqual(2)

    await user.click(within(list).getByText('Dein eBon vom 18.11.2026'))
    const pane = await detail()
    expect(pane).toHaveTextContent('ebon@rewe.de')
    expect(pane).toHaveTextContent(/54,12\s€/)
    expect(router.state.location.search).toMatch(/e1/)

    // The text is untrusted: the link in it is not a live link, its markup stays text.
    expect(pane).toHaveTextContent('Sehr geehrte Frau Muster')
    expect(pane).toHaveTextContent('<b>fett</b>')
    expect(pane.querySelector('img')).toBeNull()
    expect(pane.querySelector('b')).toBeNull()
    expect(document.querySelector(`a[href^="https://evil.example"]`)).toBeNull()

    await user.click(within(pane).getByRole('button', { name: 'Готово' }))
    await waitFor(() => expect(sent).toContainEqual({ path: 'done/e1', body: { done: true } }))

    await user.click(within(pane).getByRole('button', { name: 'Поделиться с домом' }))
    await waitFor(() =>
      expect(sent).toContainEqual({ path: 'extraction/x1', body: { visibility: 'household' } }),
    )

    await user.click(within(pane).getByRole('button', { name: 'Архивировать' }))
    await waitFor(() =>
      expect(sent).toContainEqual({
        path: 'actions/e1',
        body: expect.objectContaining({ kind: 'gmail.archive', approve: true }),
      }),
    )
  })

  it('lists the receipts found in the mail', async () => {
    const { user } = renderApp({ path: '/inbox' })
    await screen.findByRole('region', { name: 'Письма' })
    await user.click(choice(/^Чеки/))
    const list = await screen.findByRole('region', { name: /Чеки/ })
    expect(await within(list).findByText('REWE')).toBeInTheDocument()
    expect(list).toHaveTextContent(/54,12\s€/)
  })

  it('opens the message an old link names', async () => {
    renderApp({ path: '/inbox/all?email=e2' })
    const pane = await screen.findByRole('region', { name: /Rechnung RE 2026-311/ })
    expect(pane).toHaveTextContent('rechnung@muster.example')
  })

  it('opens the message a record link names', async () => {
    renderApp({ path: '/inbox?open=email:e2' })
    const pane = await screen.findByRole('region', { name: /Rechnung RE 2026-311/ })
    expect(pane).toHaveTextContent('Rechnung anbei.')
  })
})
