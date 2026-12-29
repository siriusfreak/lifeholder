import { HttpResponse, http } from 'msw'
import { describe, expect, it, vi } from 'vitest'
import { server, setupMswServer } from '../test/msw.ts'
import { ApiError, CSRF_HEADER } from './client.ts'
import { postForBlob, postForm } from './plainHttp.ts'

setupMswServer()

describe('plain HTTP beside the RPC API', () => {
  it('uploads a form with the CSRF header and answers its JSON', async () => {
    let csrf: string | null = null
    let name: string | undefined
    server.use(
      http.post('*/api/finance/imports/uploads', async ({ request }) => {
        csrf = request.headers.get(CSRF_HEADER)
        name = ((await request.formData()).get('file') as File).name
        return HttpResponse.json({ id: 'u1', filename: 'a.csv' }, { status: 201 })
      }),
    )
    const form = new FormData()
    form.append('file', new File(['x'], 'a.csv'), 'a.csv')
    expect(await postForm<{ id: string }>('/finance/imports/uploads', form)).toMatchObject({
      id: 'u1',
    })
    expect(csrf).toBe('1')
    expect(name).toBe('a.csv')
  })

  it('goes through the XHR uploader when given, and reports progress', async () => {
    const uploader = vi.fn(async (req: { onProgress?: ((f: number) => void) | undefined }) => {
      req.onProgress?.(0.5)
      return { status: 201, body: { id: 'u2' } }
    })
    const progress = vi.fn()
    const r = await postForm<{ id: string }>('/finance/imports/uploads', new FormData(), {
      uploader,
      onProgress: progress,
    })
    expect(r.id).toBe('u2')
    expect(progress).toHaveBeenCalledWith(0.5)
  })

  it('throws the problem of a failed upload and reloads on 401', async () => {
    server.use(
      http.post('*/api/finance/imports/uploads', () =>
        HttpResponse.json(
          { type: 'x', title: 'too large', status: 413, code: 'too_large' },
          {
            status: 413,
          },
        ),
      ),
    )
    await expect(postForm('/finance/imports/uploads', new FormData())).rejects.toBeInstanceOf(
      ApiError,
    )
    const reload = vi.fn()
    const uploader = async () => ({ status: 401, body: null })
    await expect(
      postForm('/finance/imports/uploads', new FormData(), { uploader, reload }),
    ).rejects.toBeInstanceOf(ApiError)
    expect(reload).toHaveBeenCalled()
  })

  it('downloads the file a JSON request answers', async () => {
    server.use(
      http.post('*/api/finance/transactions/export', async ({ request }) => {
        expect(await request.json()).toEqual({ filter: { q: 'x' } })
        return new HttpResponse('a;b\r\n', { headers: { 'Content-Type': 'text/csv' } })
      }),
    )
    const blob = await postForBlob('/finance/transactions/export', { filter: { q: 'x' } })
    expect(await blob.text()).toBe('a;b\r\n')
  })
})
