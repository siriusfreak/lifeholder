import { Code, ConnectError } from '@connectrpc/connect'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { forgetUpload, withUpload } from './queries.ts'

setupMswServer()

describe('withUpload', () => {
  it('sends a file once, and again when the server no longer has its upload', async () => {
    let n = 0
    server.use(
      http.post('*/api/invest/imports/uploads', () => HttpResponse.json({ id: `u${++n}` })),
    )
    const file = new File(['date,type\n'], 'tr.csv', { type: 'text/csv' })
    const seen: string[] = []
    // A preview, then the import: one upload.
    await withUpload(file, async (id) => seen.push(id))
    await withUpload(file, async (id) => seen.push(id))
    expect(seen).toEqual(['u1', 'u1'])
    // The upload expired: the file goes up again and the call is retried once.
    const got = await withUpload(file, async (id) => {
      seen.push(id)
      if (id === 'u1') throw new ConnectError('upload not found', Code.NotFound)
      return id
    })
    expect(got).toBe('u2')
    expect(seen).toEqual(['u1', 'u1', 'u1', 'u2'])
    // Any other error is the caller's.
    await expect(
      withUpload(file, async () => {
        throw new ConnectError('bad', Code.InvalidArgument)
      }),
    ).rejects.toThrow('bad')
    forgetUpload(file)
  })
})
