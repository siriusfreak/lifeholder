import { describe, expect, it, vi } from 'vitest'
import { contentUrl, uploadDocument } from '../modules/documents/upload.ts'
import { createXhrUploader, type Uploader, UploadNetworkError, type XhrLike } from './upload.ts'

// Scriptable XMLHttpRequest: the test decides progress, status and body.
class FakeXhr implements XhrLike {
  static last: FakeXhr | undefined
  method = ''
  url = ''
  headers: Record<string, string> = {}
  body: FormData | undefined
  withCredentials = false
  status = 0
  responseText = ''
  upload: { onprogress: ((ev: ProgressEvent) => unknown) | null } = { onprogress: null }
  onload: ((ev: ProgressEvent) => unknown) | null = null
  onerror: ((ev: ProgressEvent) => unknown) | null = null
  onabort: ((ev: ProgressEvent) => unknown) | null = null

  constructor() {
    FakeXhr.last = this
  }
  open(method: string, url: string) {
    this.method = method
    this.url = url
  }
  setRequestHeader(name: string, value: string) {
    this.headers[name] = value
  }
  send(body: FormData) {
    this.body = body
  }
  progress(loaded: number, total: number) {
    this.upload.onprogress?.({ lengthComputable: true, loaded, total } as ProgressEvent)
  }
  respond(status: number, text: string) {
    this.status = status
    this.responseText = text
    this.onload?.({} as ProgressEvent)
  }
}

describe('createXhrUploader', () => {
  it('posts the form with headers, reports progress and parses the answer', async () => {
    const upload = createXhrUploader(FakeXhr)
    const seen: number[] = []
    const form = new FormData()
    form.append('visibility', 'private')
    const done = upload({
      url: '/api/documents',
      form,
      headers: { 'X-Lifeholder-CSRF': '1' },
      onProgress: (f) => seen.push(f),
    })
    const xhr = FakeXhr.last as FakeXhr
    expect(xhr.method).toBe('POST')
    expect(xhr.url).toBe('/api/documents')
    expect(xhr.headers).toEqual({ 'X-Lifeholder-CSRF': '1' })
    expect(xhr.withCredentials).toBe(true)
    expect(xhr.body).toBe(form)
    xhr.progress(5, 10)
    xhr.upload.onprogress?.({ lengthComputable: false, loaded: 1, total: 0 } as ProgressEvent)
    xhr.respond(201, '{"id":"x"}')
    await expect(done).resolves.toEqual({ status: 201, body: { id: 'x' } })
    expect(seen).toEqual([0.5])
  })

  it('keeps a non-JSON body as null and rejects on network errors', async () => {
    const upload = createXhrUploader(FakeXhr)
    const first = upload({ url: '/u', form: new FormData(), headers: {} })
    FakeXhr.last?.respond(502, '<html>bad gateway</html>')
    await expect(first).resolves.toEqual({ status: 502, body: null })
    const second = upload({ url: '/u', form: new FormData(), headers: {} })
    FakeXhr.last?.onerror?.({} as ProgressEvent)
    await expect(second).rejects.toBeInstanceOf(UploadNetworkError)
  })
})

describe('a document upload through an uploader', () => {
  const file = new File(['%PDF'], 'a.pdf')
  const base = 'http://app.test/api'

  it('returns the document on 200 and 201', async () => {
    const uploader: Uploader = async (req) => ({ status: 201, body: { id: 'd', url: req.url } })
    await expect(uploadDocument(file, 'household', { uploader, baseUrl: base })).resolves.toEqual({
      id: 'd',
      url: 'http://app.test/api/documents',
    })
  })

  it('throws the problem and reloads on 401', async () => {
    const reload = vi.fn()
    const problem = { type: 'about:blank', title: 'Unsupported', status: 415, detail: 'PDF only' }
    let status = 415
    const uploader: Uploader = async () => ({ status, body: status === 415 ? problem : null })
    const up = () => uploadDocument(file, 'private', { uploader, reload, baseUrl: base })
    await expect(up()).rejects.toMatchObject({
      status: 415,
      message: 'PDF only',
    })
    status = 401
    await expect(up()).rejects.toMatchObject({ status: 401 })
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('builds the content URL', () => {
    expect(contentUrl('a/b', false, base)).toBe('http://app.test/api/documents/a%2Fb/content')
  })
})
