import { ApiError, CSRF_HEADER, defaultBaseUrl, isProblem } from './client.ts'
import type { Uploader } from './upload.ts'

// What stays plain HTTP beside the RPC API (ARCH-V2 §2.5): file uploads (multipart, answered with
// an UploadResult) and file downloads. Errors are the REST problem the handlers write.

function fail(status: number, body: unknown): never {
  if (isProblem(body)) throw new ApiError(body)
  throw new ApiError({ type: 'about:blank', title: `HTTP ${status}`, status })
}

export interface UploadOptions {
  // XHR transport for upload progress; without it the file goes up with fetch.
  uploader?: Uploader | undefined
  onProgress?: ((fraction: number) => void) | undefined
  // Called when the session is gone (401).
  reload?: () => void
}

// postForm sends a multipart form to path (under /api) and answers its JSON body.
export async function postForm<R>(
  path: string,
  form: FormData,
  opts: UploadOptions = {},
): Promise<R> {
  const url = `${defaultBaseUrl()}${path}`
  let status: number
  let body: unknown
  if (opts.uploader) {
    const res = await opts.uploader({
      url,
      form,
      headers: { [CSRF_HEADER]: '1' },
      onProgress: opts.onProgress,
    })
    status = res.status
    body = res.body
  } else {
    const res = await fetch(url, {
      method: 'POST',
      body: form,
      credentials: 'same-origin',
      headers: { [CSRF_HEADER]: '1' },
    })
    status = res.status
    body = await res.json().catch(() => null)
  }
  if (status >= 200 && status < 300) return body as R
  if (status === 401) (opts.reload ?? (() => window.location.reload()))()
  return fail(status, body)
}

// postForEvents sends a JSON body to path (under /api) and answers the text/event-stream body it
// opens (the chat turn: EventSource cannot POST). A session gone (401, or a redirect to the login
// that redirect: "manual" makes opaque) calls onUnauthorized and fails as unauthenticated.
export async function postForEvents(
  path: string,
  json: unknown,
  opts: { signal?: AbortSignal; onUnauthorized?: () => Promise<void> | void } = {},
): Promise<ReadableStream<Uint8Array>> {
  const res = await fetch(`${defaultBaseUrl()}${path}`, {
    method: 'POST',
    body: JSON.stringify(json),
    credentials: 'same-origin',
    redirect: 'manual',
    headers: {
      [CSRF_HEADER]: '1',
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
    },
    ...(opts.signal ? { signal: opts.signal } : {}),
  })
  if (res.status === 401 || res.type === 'opaqueredirect') {
    await opts.onUnauthorized?.()
    throw new ApiError({
      type: 'about:blank',
      title: 'Unauthorized',
      status: 401,
      code: 'unauthenticated',
    })
  }
  if (res.ok && res.body) return res.body
  return fail(res.status, await res.json().catch(() => null))
}

// postForBlob sends a JSON body to path (under /api) and answers the file it returns.
export async function postForBlob(path: string, json: unknown): Promise<Blob> {
  const res = await fetch(`${defaultBaseUrl()}${path}`, {
    method: 'POST',
    body: JSON.stringify(json),
    credentials: 'same-origin',
    headers: { [CSRF_HEADER]: '1', 'Content-Type': 'application/json' },
  })
  if (res.ok) return res.blob()
  return fail(res.status, await res.json().catch(() => null))
}
