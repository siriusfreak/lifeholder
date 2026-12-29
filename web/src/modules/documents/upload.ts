import { useMemo } from 'react'
import {
  ApiError,
  CSRF_HEADER,
  defaultBaseUrl,
  defaultReload,
  isProblem,
} from '../../api/client.ts'
import type { Uploader } from '../../api/upload.ts'
import { useShellDeps } from '../../app/deps.tsx'

// A document's file goes up over plain HTTP (POST /api/documents, multipart with progress, ARCH-V2
// §2.5) and comes down from GET /api/documents/<id>/content; everything else about documents is
// lifeholder.documents.v1. The path is the one the service worker's share target and the offline
// outbox have always used.

export type UploadVisibility = 'private' | 'household'

export interface UploadDocumentOptions {
  // XHR transport for upload progress; without it the file goes up with fetch.
  uploader?: Uploader | undefined
  onProgress?: ((fraction: number) => void) | undefined
  // An Idempotency-Key (§9.59): a retried upload with the same key is answered with the first
  // upload's document instead of storing the file again (offline queues send one).
  key?: string | undefined
  baseUrl?: string
  // Called when the session is gone (401, or Envoy's redirect to the login). The default is the API
  // clients' own: once the tab is visible and at most once per cooldown, so a token the server
  // rejects right after a login cannot loop the page through the outbox's flush on mount.
  reload?: () => void
}

// The uploaded document as the handler answers it (its REST JSON; callers read the id).
export interface UploadedDocument {
  id: string
}

export async function uploadDocument(
  file: File,
  visibility: UploadVisibility,
  opts: UploadDocumentOptions = {},
): Promise<UploadedDocument> {
  const form = new FormData()
  form.append('visibility', visibility)
  form.append('file', file, file.name)
  const url = `${opts.baseUrl ?? defaultBaseUrl()}/documents`
  const headers: Record<string, string> = { [CSRF_HEADER]: '1' }
  if (opts.key) headers['Idempotency-Key'] = opts.key
  let status: number
  let body: unknown
  if (opts.uploader) {
    const res = await opts.uploader({ url, form, headers, onProgress: opts.onProgress })
    status = res.status
    body = res.body
  } else {
    // A network failure throws (TypeError): the offline queues keep the file for later.
    // An expired Envoy session answers with a 302 to Keycloak: manual => opaqueredirect, read as
    // a 401 instead of the login page's HTML.
    const res = await fetch(url, {
      method: 'POST',
      body: form,
      credentials: 'same-origin',
      redirect: 'manual',
      headers,
    })
    status = res.type === 'opaqueredirect' ? 401 : res.status
    body = status === 401 ? null : await res.json().catch(() => null)
  }
  if (status === 200 || status === 201) return body as UploadedDocument
  if (status === 401) {
    ;(opts.reload ?? defaultReload)()
    throw new ApiError({ type: 'about:blank', title: 'Unauthorized', status: 401 })
  }
  if (isProblem(body)) throw new ApiError(body)
  throw new ApiError({ type: 'about:blank', title: `HTTP ${status}`, status })
}

// Same-origin link to a document's file; the server checks visibility on every request. inline is
// what the viewer reads, the default downloads.
export function contentUrl(id: string, inline = false, base: string = defaultBaseUrl()): string {
  const url = `${base}/documents/${encodeURIComponent(id)}/content`
  return inline ? `${url}?disposition=inline` : url
}

// useUploadDocument uploads with the app's XHR uploader (progress) when it has one.
export function useUploadDocument(): (
  file: File,
  visibility: UploadVisibility,
  opts?: Omit<UploadDocumentOptions, 'uploader'>,
) => Promise<UploadedDocument> {
  const { upload } = useShellDeps()
  return useMemo(
    () => (file, visibility, opts) =>
      uploadDocument(file, visibility, { ...opts, uploader: upload }),
    [upload],
  )
}
