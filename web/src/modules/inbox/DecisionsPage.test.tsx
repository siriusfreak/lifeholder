import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ActionsService } from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

describe('Входящие → Решения', () => {
  it('asks for the plans of the mail and the scans and says when none wait', async () => {
    const kinds: string[][] = []
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          kinds.push([...req.kinds])
          return { items: [] }
        },
      } satisfies Partial<ServiceImpl<typeof ActionsService>>),
    )
    renderApp({ path: '/inbox/decisions', transport })
    expect(await screen.findByText('Решать нечего — всё разобрано.')).toBeInTheDocument()
    await waitFor(() =>
      expect(kinds).toContainEqual(['gmail.label', 'gmail.archive', 'documents.duplex_merge']),
    )
    expect(screen.getByRole('link', { name: 'Все решения' })).toHaveAttribute('href', '/')
  })
})
