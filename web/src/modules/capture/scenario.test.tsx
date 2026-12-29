import { act, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { setInbox } from './CapturePage.tsx'
import { fakeIndexedDB } from './fakeIdb.ts'
import { INBOX_DB, INBOX_STORE, shareInbox } from './inbox.ts'
import { memoryOutbox } from './outbox.ts'
import { setOutboxStore } from './useOutbox.ts'

// The main scenario of «Входящие → Захват», written before the tab moves to the mockup (stage 6,
// mobile/mobile-capture.html and mobile-share.html): a PDF picked from the files and a file shared
// from another app («Поделиться» → lifeholder) are filed as private documents through the outbox;
// without a network they wait in the queue and go once the phone is online, each upload with its
// Idempotency-Key. Every step reads the screen as a person does (labels, texts, buttons), so it
// holds for the old page and the rewritten one.

setupMswServer()

afterEach(() => {
  setInbox(null)
  setOutboxStore(null)
})

interface Upload {
  key: string | null
  visibility: FormDataEntryValue | null
  name: string | undefined
}

function uploadsBackend(state: { online: boolean }, uploads: Upload[]) {
  server.use(
    http.post('*/api/documents', async ({ request }) => {
      if (!state.online) return HttpResponse.error()
      const form = await request.formData()
      const file = form.get('file')
      uploads.push({
        key: request.headers.get('Idempotency-Key'),
        visibility: form.get('visibility'),
        name: file instanceof File ? file.name : undefined,
      })
      return HttpResponse.json({ id: `doc-${uploads.length}` }, { status: 201 })
    }),
  )
}

async function sharedPdf() {
  const idb = fakeIndexedDB()
  await new Promise<void>((resolve) => {
    const open = idb.open(INBOX_DB, 1)
    open.onupgradeneeded = () => open.result.createObjectStore(INBOX_STORE, { keyPath: 'id' })
    open.onsuccess = () => {
      const r = open.result
        .transaction(INBOX_STORE, 'readwrite')
        .objectStore(INBOX_STORE)
        .put({
          id: 'share-1',
          received_at: 1,
          title: 'Rechnung November',
          text: '',
          url: '',
          files: [
            {
              name: 'Rechnung_11_2026.pdf',
              type: 'application/pdf',
              blob: new Blob(['%PDF-1.7 rechnung']),
            },
          ],
        })
      r.onsuccess = () => resolve()
    }
  })
  const box = shareInbox(idb)
  setInbox(() => box)
  return box
}

// Files a waiting capture as a document: one button on the old page, «Что это» then «Сохранить» on
// the rewritten one.
async function fileAsDocument(user: ReturnType<typeof renderApp>['user'], item: HTMLElement) {
  const direct = within(item).queryByRole('button', { name: /^Документ$/ })
  if (direct) {
    await user.click(direct)
    return
  }
  await user.click(within(item).getByRole('radio', { name: /^Документ/ }))
  await user.click(within(item).getByRole('button', { name: 'Сохранить' }))
}

async function online() {
  await act(async () => {
    window.dispatchEvent(new Event('online'))
  })
}

describe('Входящие → Захват: main scenario', () => {
  it('files a PDF from the files as a private document; offline it waits in the queue', async () => {
    setInbox(() => null)
    setOutboxStore(memoryOutbox())
    const state = { online: false }
    const uploads: Upload[] = []
    uploadsBackend(state, uploads)
    const { user } = renderApp({ path: '/inbox/capture' })
    const pdf = new File(['%PDF-1.7 scan'], 'Mietvertrag.pdf', { type: 'application/pdf' })
    await user.upload(await screen.findByLabelText(/PDF или фото/), pdf)
    const item = await screen.findByRole('article', { name: /Mietvertrag\.pdf/ })
    await fileAsDocument(user, item)

    // No network: the file waits in the queue on the phone.
    await waitFor(() =>
      expect(screen.queryByRole('article', { name: /Mietvertrag\.pdf/ })).toBeNull(),
    )
    const heading = await screen.findByRole('heading', { name: /Очередь отправки/ })
    const queue = heading.closest('section') as HTMLElement
    expect(within(queue).getByText(/Mietvertrag\.pdf/)).toBeInTheDocument()
    expect(document.body).toHaveTextContent(/нет (связи|сети)/i)

    // Back online: sent once, private, with its key.
    state.online = true
    await online()
    await waitFor(() => expect(uploads).toHaveLength(1))
    expect(uploads[0]).toMatchObject({ visibility: 'private', name: 'Mietvertrag.pdf' })
    expect(uploads[0]?.key).toMatch(/^cap-/)
    expect(await screen.findByText('Отправлено: 1')).toBeInTheDocument()
  })

  it('files what was shared from another app and empties the share inbox', async () => {
    const box = await sharedPdf()
    setOutboxStore(memoryOutbox())
    const state = { online: true }
    const uploads: Upload[] = []
    uploadsBackend(state, uploads)
    const { user } = renderApp({ path: '/capture?share=share-1' })
    const item = await screen.findByRole('article', { name: /Rechnung November/ })
    expect(item).toHaveTextContent('Rechnung_11_2026.pdf')
    // A PDF is no photo of a cash receipt.
    expect(within(item).queryByRole('button', { name: /наличн/i })).toBeNull()
    expect(within(item).queryByRole('radio', { name: /наличн/i })).toBeNull()
    await fileAsDocument(user, item)
    await waitFor(() => expect(uploads).toHaveLength(1))
    expect(uploads[0]).toMatchObject({ visibility: 'private', name: 'Rechnung_11_2026.pdf' })
    expect(await box?.list()).toEqual([])
  })

  it('says why a share did not arrive', async () => {
    setInbox(() => null)
    setOutboxStore(memoryOutbox())
    renderApp({ path: '/capture?shared=too_big' })
    expect(await screen.findByRole('alert')).toHaveTextContent('до 20 файлов и 60 МБ')
  })
})
