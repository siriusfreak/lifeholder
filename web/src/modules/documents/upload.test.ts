import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client.ts'
import { uploadDocument } from './upload.ts'

// The session's end goes through the API clients' reload (once the tab is visible, at most once
// per cooldown): the offline outbox flushes on mount, so a reload of its own on every 401 would
// loop the page when the server rejects a fresh login's token.
const reloads = vi.hoisted(() => ({ n: 0 }))
vi.mock('../../api/client.ts', async (orig) => ({
  ...(await orig<typeof import('../../api/client.ts')>()),
  defaultReload: () => {
    reloads.n++
  },
}))

const file = () => new File(['%PDF-1.4'], 'scan.pdf', { type: 'application/pdf' })

afterEach(() => {
  vi.unstubAllGlobals()
  reloads.n = 0
})

describe('uploadDocument', () => {
  it('posts with manual redirects and answers a 401 with the clients’ reload', async () => {
    const fetch = vi.fn(async () => new Response(null, { status: 401 }))
    vi.stubGlobal('fetch', fetch)
    const err = await uploadDocument(file(), 'private', { key: 'k1' }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).status).toBe(401)
    expect(reloads.n).toBe(1)
    expect(fetch).toHaveBeenCalledWith(
      expect.stringMatching(/\/api\/documents$/),
      expect.objectContaining({ redirect: 'manual', method: 'POST' }),
    )
  })

  it('reads Envoy’s redirect to the login as a 401, not as the login page', async () => {
    const reload = vi.fn()
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => ({
        type: 'opaqueredirect',
        status: 0,
        json: async () => {
          throw new Error('html')
        },
      })),
    )
    const err = await uploadDocument(file(), 'private', { reload }).catch((e: unknown) => e)
    expect((err as ApiError).status).toBe(401)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(reloads.n).toBe(0)
  })

  it('returns the stored document', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => Response.json({ id: 'd1' }, { status: 201 })),
    )
    await expect(uploadDocument(file(), 'household')).resolves.toEqual({ id: 'd1' })
    expect(reloads.n).toBe(0)
  })
})
