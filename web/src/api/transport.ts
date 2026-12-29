import { Code, ConnectError, type Interceptor, type Transport } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import { CSRF_HEADER, defaultReload } from './client.ts'

// The Connect transport of the RPC API (ARCH-V2 §5.1): the procedures live at the page origin
// (/lifeholder.<module>.v1.<Service>/<Method>) next to /api, behind the same auth, CSRF and
// session handling as the REST client in client.ts, which stays beside it while modules move.

export interface TransportOptions {
  // Origin the procedures are served from; defaults to the page origin.
  baseUrl?: string
  fetch?: typeof globalThis.fetch
  // Called once when the session is gone; Envoy then runs the OIDC login on the full page load.
  reload?: () => void
  // Deadline of a unary call, sent as Connect-Timeout-Ms (the server cuts the call there too).
  timeoutMs?: number
  // Every call is sent with fetch's keepalive, so it still reaches the server when the page goes
  // away right after it (the UI language switched right before a reload or a link out of the SPA).
  keepalive?: boolean
}

export const DEFAULT_TIMEOUT_MS = 30_000

// The CSRF header goes on every call, GET included: httpx.CSRF rejects unsafe calls without it, and
// Envoy's OIDC filter answers 401 instead of a login redirect when it sees it (denyRedirect).
export const csrfInterceptor: Interceptor = (next) => (req) => {
  req.header.set(CSRF_HEADER, '1')
  return next(req)
}

// sessionInterceptor reloads the page (once) when a call says the session is gone. A 401 from
// Envoy or the auth middleware carries no Connect body; connect-web maps the status to
// Unauthenticated, the same code the rpcauth interceptor answers without a scope.
export function sessionInterceptor(reload: () => void): Interceptor {
  let reloading = false
  return (next) => async (req) => {
    try {
      return await next(req)
    } catch (e) {
      const err = ConnectError.from(e)
      if (err.code === Code.Unauthenticated && !reloading) {
        reloading = true
        reload()
      }
      throw err
    }
  }
}

// sessionFetch never follows redirects: an expired Envoy session answers a request without the
// CSRF header (or from a proxy that drops it) with a 302 to Keycloak, which connect-web's default
// redirect: "error" would turn into a network error. An opaque redirect becomes a plain 401, which
// connect-web reports as Unauthenticated, as client.ts does for REST.
export function sessionFetch(fetch: typeof globalThis.fetch): typeof globalThis.fetch {
  return async (input, init) => {
    const res = await fetch(input, { ...init, redirect: 'manual', credentials: 'same-origin' })
    if (res.type !== 'opaqueredirect') return res
    return new Response(null, { status: 401, statusText: 'Unauthorized' })
  }
}

// Read-only methods (idempotency_level = NO_SIDE_EFFECTS) go as GET with the message in the query,
// so they need no request body and read as reads in the access log (the server answers every call
// with Cache-Control: no-store, so neither the browser nor Envoy keeps household data); every
// other method is a POST. Search and personal filters stay POST on purpose: Envoy's access log writes the query
// (ARCH-V2 §2.8), so those methods are declared IDEMPOTENT instead.
export function createTransport(options: TransportOptions = {}): Transport {
  // Late-bound so test fakes that patch globalThis.fetch after creation still apply.
  const base = options.fetch ?? ((input, init) => globalThis.fetch(input, init))
  const fetch: typeof globalThis.fetch = options.keepalive
    ? (input, init) => base(input, { ...init, keepalive: true })
    : base
  return createConnectTransport({
    baseUrl: options.baseUrl ?? window.location.origin,
    useBinaryFormat: false,
    useHttpGet: true,
    defaultTimeoutMs: options.timeoutMs ?? DEFAULT_TIMEOUT_MS,
    fetch: sessionFetch(fetch),
    // The server writes proto field names (snake_case, the REST wire names): reads take both, and
    // writes use them too so a GET query reads like the REST API's. A tab opened before a deploy
    // must still read responses with fields it does not know yet.
    jsonOptions: { ignoreUnknownFields: true, useProtoFieldName: true },
    interceptors: [csrfInterceptor, sessionInterceptor(options.reload ?? defaultReload)],
  })
}
