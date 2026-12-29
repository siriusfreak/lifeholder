import { act, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, describe, expect, it } from 'vitest'
import { CashService } from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import cashModule from '../cash/index.ts'
import { memoryStore } from '../cash/queue.ts'
import { setQueueStore } from '../cash/useQueue.ts'
import { setInbox } from './CapturePage.tsx'
import { fakeIndexedDB } from './fakeIdb.ts'
import { INBOX_DB, INBOX_STORE, shareInbox } from './inbox.ts'
import captureModule from './index.ts'
import { memoryOutbox } from './outbox.ts'
import { setOutboxStore } from './useOutbox.ts'

setupMswServer()

const eur = (amount: string) => ({ amount, currency: 'EUR' })

afterEach(() => {
  setInbox(null)
  setOutboxStore(null)
  setQueueStore(null)
})

// A share inbox holding one shared PDF, written the way the worker writes it.
async function inboxWithPdf() {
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
          title: 'Mietvertrag',
          text: '',
          url: '',
          files: [
            { name: 'vertrag.pdf', type: 'application/pdf', blob: new Blob(['%PDF-1.7 vertrag']) },
          ],
        })
      r.onsuccess = () => resolve()
    }
  })
  const box = shareInbox(idb)
  setInbox(() => box)
  return box
}

interface Upload {
  key: string | null
  csrf: string | null
  visibility: FormDataEntryValue | null
  name: string | undefined
}

describe('CapturePage', () => {
  it('files a shared PDF as a private document with an Idempotency-Key, offline first', async () => {
    const box = await inboxWithPdf()
    setOutboxStore(memoryOutbox())
    const uploads: Upload[] = []
    let online = false
    server.use(
      http.post('*/api/documents', async ({ request }) => {
        if (!online) return HttpResponse.error()
        const form = await request.formData()
        const file = form.get('file')
        uploads.push({
          key: request.headers.get('Idempotency-Key'),
          csrf: request.headers.get('X-Lifeholder-CSRF'),
          visibility: form.get('visibility'),
          name: file instanceof File ? file.name : undefined,
        })
        return HttpResponse.json({ id: 'doc-1' }, { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [captureModule], path: '/capture?share=share-1' })
    const item = await screen.findByTestId('capture-item')
    expect(item).toHaveTextContent('Mietvertrag')
    expect(item).toHaveTextContent('vertrag.pdf')
    // A PDF cannot be a cash receipt photo; whose it is is not a choice: the capture is private.
    expect(within(item).queryByRole('radio', { name: 'Наличные' })).toBeNull()
    expect(item).toHaveTextContent('видите только вы')
    await user.click(within(item).getByRole('radio', { name: 'Документ' }))
    await user.click(within(item).getByTestId('capture-save'))

    // Offline: the file left the inbox and waits in the outbox.
    expect(await screen.findByTestId('capture-outbox-item')).toHaveTextContent('vertrag.pdf')
    expect(screen.getByTestId('capture-outbox')).toHaveTextContent('ждёт сети')
    expect(screen.getByTestId('capture-offline')).toHaveTextContent('Нет сети')
    expect(await box?.list()).toEqual([])
    expect(screen.queryByTestId('capture-item')).toBeNull()

    // Back online: sent once, private, with the key.
    online = true
    await act(async () => {
      window.dispatchEvent(new Event('online'))
    })
    await waitFor(() => expect(uploads).toHaveLength(1))
    expect(uploads[0]).toMatchObject({ csrf: '1', visibility: 'private', name: 'vertrag.pdf' })
    expect(uploads[0]?.key).toMatch(/^cap-/)
    expect(await screen.findByTestId('capture-sent')).toHaveTextContent('Отправлено: 1')
    expect(screen.queryByTestId('capture-outbox-item')).toBeNull()
  })

  it('records a photo as cash spending through the cash queue, private also on a household wallet', async () => {
    setInbox(() => null)
    setOutboxStore(memoryOutbox())
    setQueueStore(memoryStore())
    const posts: { path: string; body?: unknown; key?: string | null }[] = []
    const transport = createTestTransport((router) =>
      router.service(CashService, {
        getCashOverview: () => ({
          wallets: [
            {
              id: 'w1',
              name: 'Портмоне',
              balance: eur('20.00'),
              monthIn: eur('0.00'),
              monthOut: eur('0.00'),
              entries: 0,
              visibility: Visibility.HOUSEHOLD,
              isMine: true,
              feeds: false,
              otherEntries: false,
            },
          ],
        }),
        createCashEntry: (req) => {
          posts.push({ path: 'cash', body: req, key: req.clientId ?? null })
          return { entry: { id: 'e1' }, created: true }
        },
      }),
    )
    server.use(
      http.get('*/api/finance/categories', () =>
        HttpResponse.json([
          {
            key: 'groceries',
            kind: 'expense',
            name_de: 'L',
            name_ru: 'Продукты',
            name_en: 'Groceries',
          },
        ]),
      ),
      http.post('*/api/documents', async ({ request }) => {
        posts.push({
          path: 'documents',
          body: (await request.formData()).get('visibility'),
          key: request.headers.get('Idempotency-Key'),
        })
        return HttpResponse.json({ id: 'doc-photo' }, { status: 201 })
      }),
    )
    const { user } = renderApp({
      modules: [captureModule, cashModule],
      path: '/capture',
      transport,
    })
    await screen.findByTestId('capture-camera')
    const photo = new File(['jpeg-bytes'], 'bon.jpg', { type: 'image/jpeg' })
    await user.upload(screen.getByTestId('capture-pick-input'), photo)
    const item = await screen.findByTestId('capture-item')
    await user.click(within(item).getByRole('radio', { name: 'Наличные' }))
    await user.type(await screen.findByTestId('capture-cash-amount'), '4,20')
    await user.selectOptions(screen.getByTestId('capture-cash-category'), 'groceries')
    await user.click(screen.getByTestId('capture-cash-save'))
    await waitFor(() => expect(posts.map((p) => p.path)).toEqual(['documents', 'cash']))
    expect(posts[0]?.body).toBe('private')
    expect(posts[1]?.body).toMatchObject({
      walletId: 'w1',
      amount: '4.20',
      category: 'groceries',
      receiptDocumentId: 'doc-photo',
    })
    // Both requests of the cash queue carry the entry's offline key (§9.59): the photo's upload
    // its Idempotency-Key, the entry its client id.
    const clientId = (posts[1]?.body as { clientId?: string } | undefined)?.clientId
    expect(clientId).toBeTruthy()
    expect(posts[1]?.key).toBe(clientId)
    expect(posts[0]?.key).toBe(`${clientId}.photo`)
    await waitFor(() => expect(screen.queryByTestId('capture-item')).toBeNull())
  })

  it('explains a share that did not arrive, in English', async () => {
    setInbox(() => null)
    setOutboxStore(memoryOutbox())
    renderApp({ modules: [captureModule], path: '/inbox/capture?shared=lost', locale: 'en' })
    expect(await screen.findByTestId('capture-notice')).toHaveTextContent('did not arrive')
    // The outbox card is always there (beside the camera on a wide screen): empty, it says what
    // happens to a file.
    expect(screen.getByTestId('capture-outbox-empty')).toHaveTextContent('The queue is empty.')
    expect(screen.getByTestId('capture-outbox')).toHaveTextContent('What happens to a file')
    expect(screen.getByRole('link', { name: 'Open documents' })).toHaveAttribute(
      'href',
      '/papers/documents',
    )
  })
})
