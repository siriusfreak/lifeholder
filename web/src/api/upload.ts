// File uploads with progress. fetch cannot report upload progress, so the browser path uses
// XMLHttpRequest; the transport is injected (ShellDeps.upload) so tests and non-browser
// environments fall back to the typed fetch client.

export interface UploadRequest {
  url: string
  form: FormData
  headers: Record<string, string>
  // Fraction 0..1 of the request body sent so far.
  onProgress?: ((fraction: number) => void) | undefined
}

export interface UploadResponse {
  status: number
  // Parsed JSON body, or null when the body was empty or not JSON.
  body: unknown
}

export type Uploader = (req: UploadRequest) => Promise<UploadResponse>

// The subset of XMLHttpRequest the uploader uses, so tests can pass a fake constructor.
export interface XhrLike {
  open(method: string, url: string): void
  setRequestHeader(name: string, value: string): void
  send(body: FormData): void
  withCredentials: boolean
  readonly status: number
  readonly responseText: string
  readonly upload: { onprogress: ((ev: ProgressEvent) => unknown) | null }
  onload: ((ev: ProgressEvent) => unknown) | null
  onerror: ((ev: ProgressEvent) => unknown) | null
  onabort: ((ev: ProgressEvent) => unknown) | null
}

export class UploadNetworkError extends Error {
  constructor() {
    super('network error during upload')
    this.name = 'UploadNetworkError'
  }
}

export function createXhrUploader(Xhr: new () => XhrLike): Uploader {
  return ({ url, form, headers, onProgress }) =>
    new Promise((resolve, reject) => {
      const xhr = new Xhr()
      xhr.open('POST', url)
      xhr.withCredentials = true
      for (const [k, v] of Object.entries(headers)) xhr.setRequestHeader(k, v)
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable && ev.total > 0) onProgress?.(ev.loaded / ev.total)
      }
      xhr.onload = () => {
        let body: unknown = null
        try {
          body = xhr.responseText ? JSON.parse(xhr.responseText) : null
        } catch {
          body = null
        }
        resolve({ status: xhr.status, body })
      }
      // A redirect to the login page of an expired session is cross-origin and surfaces here.
      xhr.onerror = () => reject(new UploadNetworkError())
      xhr.onabort = () => reject(new UploadNetworkError())
      xhr.send(form)
    })
}

export const browserUploader: Uploader | undefined =
  typeof XMLHttpRequest === 'undefined'
    ? undefined
    : createXhrUploader(XMLHttpRequest as unknown as new () => XhrLike)
