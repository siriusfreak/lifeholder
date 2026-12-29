import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { EmailKind, MailService } from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

const TRACKER_TEXT = 'Neu im Shop\n\nJetzt ansehen<\nhttps://c.gle/AbCdEf123\n>\n'

function transport(html: { hasHtml: boolean; remoteImages?: number; height?: number }) {
  return createTestTransport((router) => {
    router.service(MailService, {
      getGoogleAccount: () => ({ account: { configured: true, linked: false } }),
      getMailSummary: () => ({ summary: {} }),
      listEmails: () => ({ items: [] }),
      listEmailMonths: () => ({ items: [] }),
      getEmail: (req) => ({
        email: {
          id: req.id,
          subject: 'Angebot der Muster GmbH',
          fromName: 'Muster GmbH',
          fromAddr: 'news@muster.example',
          kind: EmailKind.NEWSLETTER,
          bodyText: TRACKER_TEXT,
        },
      }),
      getEmailHtml: () => html,
      listExtractions: () => ({ items: [] }),
      listExtractionMonths: () => ({ items: [] }),
    })
  })
}

const ID = '0b8f3a64-4c4e-4a43-9a3e-6b1f0c2d9e11'

describe('the body of a message', () => {
  it('shows the HTML in a frame that runs nothing, images from the web only when asked', async () => {
    const { user } = renderApp({
      path: `/inbox?view=all&open=email:${ID}`,
      transport: transport({ hasHtml: true, remoteImages: 3 }),
    })
    const frame = await screen.findByTestId('mail-html')
    expect(frame.tagName).toBe('IFRAME')
    expect(frame.getAttribute('sandbox')).toBe('allow-popups allow-popups-to-escape-sandbox')
    expect(frame.getAttribute('referrerpolicy')).toBe('no-referrer')
    expect(frame.getAttribute('src')).toBe(`/api/mail/emails/${ID}/html`)
    // As tall as its text suggests (the CSS bounds it): six short lines.
    expect(frame.style.getPropertyValue('--mail-frame-guess')).toBe('240px')
    await user.click(screen.getByRole('button', { name: 'Показать картинки · 3' }))
    expect(screen.getByTestId('mail-html').getAttribute('src')).toBe(
      `/api/mail/emails/${ID}/html?images=1`,
    )
    expect(screen.queryByTestId('mail-images')).toBeNull()
    // The stored text stays one click away.
    await user.click(screen.getByRole('button', { name: 'Показать текстом' }))
    expect(screen.queryByTestId('mail-html')).toBeNull()
    expect(screen.getByTestId('mail-body')).toHaveTextContent('Jetzt ansehen')
  })

  it('sizes the frame by the server’s guess of the page’s height', async () => {
    renderApp({
      path: `/inbox?view=all&open=email:${ID}`,
      transport: transport({ hasHtml: true, height: 412 }),
    })
    const frame = await screen.findByTestId('mail-html')
    expect(frame.style.getPropertyValue('--mail-frame-guess')).toBe('412px')
  })

  it('tidies the text of a message without HTML: a tracker link is a chip with its domain', async () => {
    const { user } = renderApp({
      path: `/inbox?view=all&open=email:${ID}`,
      transport: transport({ hasHtml: false }),
    })
    const body = await screen.findByTestId('mail-body')
    expect(screen.queryByTestId('mail-html')).toBeNull()
    expect(body.textContent).not.toMatch(/[<>]|AbCdEf123/)
    const link = within(body).getByRole('button', { name: /c\.gle/ })
    await user.click(link)
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('https://c.gle/AbCdEf123')
  })
})

describe('/inbox/link', () => {
  it('asks before it opens an address from a mail', async () => {
    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    const { user } = renderApp({
      path: `/inbox/link?url=${encodeURIComponent('https://c.gle/AbC?x=1')}`,
      transport: transport({ hasHtml: false }),
    })
    const page = await screen.findByTestId('mail-link')
    expect(page).toHaveTextContent('на c.gle')
    expect(page).toHaveTextContent('https://c.gle/AbC?x=1')
    expect(open).not.toHaveBeenCalled()
    await user.click(within(page).getByRole('button', { name: 'Открыть' }))
    await waitFor(() => expect(open).toHaveBeenCalledWith('https://c.gle/AbC?x=1', '_self'))
    open.mockRestore()
  })

  it('opens nothing for an address that is not http(s)', async () => {
    renderApp({
      path: `/inbox/link?url=${encodeURIComponent('javascript:alert(1)')}`,
      transport: transport({ hasHtml: false }),
    })
    const page = await screen.findByTestId('mail-link')
    expect(page).toHaveTextContent('Это не адрес в интернете')
    expect(within(page).queryByRole('button', { name: 'Открыть' })).toBeNull()
  })
})
