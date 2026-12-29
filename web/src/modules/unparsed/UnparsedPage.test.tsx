import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  DocumentService,
  DocumentStatus,
  DuplexConfidence,
  DuplexOrder,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

const SHA_F = 'a'.repeat(64)
const SHA_B = 'b'.repeat(64)

const pair = {
  id: '00000000-0000-4000-8000-0000000000p1',
  fronts: { id: 'f1', filename: 'Scan_0411.pdf', pageCount: 2, sha256: SHA_F },
  backs: { id: 'b1', filename: 'Scan_0412.pdf', pageCount: 2, sha256: SHA_B },
  order: DuplexOrder.REVERSED,
  confidence: DuplexConfidence.HIGH,
  pages: 2,
}

const failed = {
  id: 'd-failed',
  filename: 'Scan_0398.jpg',
  label: 'Scan_0398',
  status: DocumentStatus.FAILED,
  isMine: true,
}
const locked = {
  id: 'd-locked',
  filename: 'Vertrag_Telekom.pdf',
  label: 'Vertrag',
  status: DocumentStatus.NEEDS_PASSWORD,
  isMine: true,
}

interface Calls {
  scopes: ListScope[]
  accepted: unknown[]
  dismissed: string[]
  retried: string[]
}

function transport(calls: Calls, empty = false) {
  return createTestTransport((router) =>
    router.service(DocumentService, {
      listDuplexPairs: () => ({ items: empty ? [] : [pair] }),
      listDocuments: (req) => {
        calls.scopes.push(req.scope)
        if (empty) return { items: [] }
        if (req.status === DocumentStatus.FAILED) return { items: [failed] }
        if (req.status === DocumentStatus.NEEDS_PASSWORD) return { items: [locked] }
        return { items: [] }
      },
      acceptDuplexPair: (req) => {
        calls.accepted.push({
          id: req.id,
          order: req.order,
          frontsSha256: req.frontsSha256,
          backsSha256: req.backsSha256,
          drop: req.dropBacks,
        })
        return {
          document: { id: 'merged', filename: 'Scan_0411.pdf', label: 'Scan' },
          created: true,
        }
      },
      dismissDuplexPair: (req) => {
        calls.dismissed.push(req.id)
        return {}
      },
      retryDocumentExtraction: (req) => {
        calls.retried.push(req.id)
        return { document: { ...failed, status: DocumentStatus.UPLOADED } }
      },
    } satisfies Partial<ServiceImpl<typeof DocumentService>>),
  )
}

const fresh = (): Calls => ({ scopes: [], accepted: [], dismissed: [], retried: [] })

describe('Входящие → Не распознано', () => {
  it('lists the caller’s own failed and locked files and reads a failed one again', async () => {
    const calls = fresh()
    const { user } = renderApp({ path: '/inbox/unparsed', transport: transport(calls) })
    const rows = await screen.findAllByTestId('failed-doc')
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining('Scan_0398.jpg'),
      expect.stringContaining('Vertrag_Telekom.pdf'),
    ])
    // Only the caller's own files: the spouse's could not be retried or unlocked anyway.
    expect(new Set(calls.scopes)).toEqual(new Set([ListScope.MINE]))
    expect(rows[1]).toHaveTextContent('защищён паролем')
    expect(
      within(rows[1] as HTMLElement).getByRole('link', { name: 'Ввести пароль…' }),
    ).toHaveAttribute('href', '/papers/documents/d-locked')
    await user.click(within(rows[0] as HTMLElement).getByRole('button', { name: 'Повторить' }))
    await waitFor(() => expect(calls.retried).toEqual(['d-failed']))
    expect(screen.getByText(/не видны другим/)).toBeInTheDocument()
  })

  it('merges a duplex pair as proposed, with the scans it showed', async () => {
    const calls = fresh()
    const { user, router } = renderApp({ path: '/inbox/unparsed', transport: transport(calls) })
    const card = await screen.findByRole('article', { name: 'Склеить 2 скана в один документ' })
    expect(card).toHaveTextContent('Scan_0411.pdf · 2 стр.')
    expect(card).toHaveTextContent('порядок определён уверенно')
    await user.click(within(card).getByRole('button', { name: 'Склеить' }))
    await waitFor(() =>
      expect(calls.accepted).toEqual([
        {
          id: pair.id,
          order: DuplexOrder.REVERSED,
          frontsSha256: SHA_F,
          backsSha256: SHA_B,
          drop: undefined,
        },
      ]),
    )
    await waitFor(() => expect(router.state.location.pathname).toBe('/papers/documents/merged'))
  })

  it('keeps two scans apart after a confirmation', async () => {
    const calls = fresh()
    const { user } = renderApp({ path: '/inbox/unparsed', transport: transport(calls) })
    const card = await screen.findByRole('article', { name: 'Склеить 2 скана в один документ' })
    await user.click(within(card).getByRole('button', { name: 'Это разные…' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Это разные бумаги?' })
    await user.click(within(dialog).getByRole('button', { name: 'Разные' }))
    await waitFor(() => expect(calls.dismissed).toEqual([pair.id]))
  })

  it('says when everything was read', async () => {
    renderApp({ path: '/inbox/unparsed', transport: transport(fresh(), true) })
    expect(await screen.findByText(/Всё распознано/)).toBeInTheDocument()
  })
})
