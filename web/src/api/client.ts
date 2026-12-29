import { authConfigReady, loginRedirect } from './authConfig.ts'
import type { components } from './gen/common.ts'

export type Problem = components['schemas']['Problem']

// The backend rejects unsafe methods without this header (ARCHITECTURE.md §9.4 CSRF). It is sent on
// every request so GET and POST look the same to the middleware and nothing can forget it.
export const CSRF_HEADER = 'X-Lifeholder-CSRF'

export class ApiError extends Error {
  readonly status: number
  readonly problem: Problem

  constructor(problem: Problem) {
    super(problem.detail ?? problem.title)
    this.name = 'ApiError'
    this.status = problem.status
    this.problem = problem
  }
}

export function isProblem(value: unknown): value is Problem {
  if (typeof value !== 'object' || value === null) return false
  const v = value as Record<string, unknown>
  return typeof v.title === 'string' && typeof v.status === 'number'
}

export function toApiError(body: unknown, response: Response): ApiError {
  if (isProblem(body)) return new ApiError(body)
  return new ApiError({
    type: 'about:blank',
    title: response.statusText || `HTTP ${response.status}`,
    status: response.status,
  })
}

export function defaultBaseUrl(): string {
  return new URL('/api', window.location.origin).href
}

const RELOAD_KEY = 'lh.authReloadAt'
const RELOAD_COOLDOWN_MS = 30_000

// Reloads at most once per cooldown. A 401 right after a fresh login means the server rejects the
// token itself (not an expired Envoy session); reloading again would only loop the page.
export function reloadOncePerCooldown(
  reload: () => void,
  storage: Pick<Storage, 'getItem' | 'setItem'> | undefined,
  now: number,
): boolean {
  try {
    const last = Number(storage?.getItem(RELOAD_KEY) ?? 0)
    if (now - last < RELOAD_COOLDOWN_MS) return false
    storage?.setItem(RELOAD_KEY, String(now))
  } catch {
    // Storage blocked: fall through to a plain reload.
  }
  reload()
  return true
}

type VisibilityDoc = Pick<Document, 'visibilityState' | 'addEventListener' | 'removeEventListener'>

// Runs fn now if the tab is visible, otherwise once it next becomes visible. A session that ends in
// a background tab must not redirect to Keycloak right away: the login page would sit there, and a
// login finished after Envoy's login cookies expire fails with "OAuth flow failed.". Reloading when
// the person comes back starts a fresh login (or none, while Keycloak's own session lives).
export function whenVisible(fn: () => void, doc: VisibilityDoc = document): void {
  if (doc.visibilityState === 'visible') {
    fn()
    return
  }
  const onChange = () => {
    if (doc.visibilityState !== 'visible') return
    doc.removeEventListener('visibilitychange', onChange)
    fn()
  }
  doc.addEventListener('visibilitychange', onChange)
}

// The reload of the RPC transport and the plain-HTTP helpers when the session is gone. When the
// app signs people in itself (AUTH_MODE=login) it goes to the sign-in instead, coming back to this
// page; behind a proxy the reload lets the proxy sign the person in.
export function defaultReload(): void {
  whenVisible(() => {
    let storage: Storage | undefined
    try {
      storage = window.sessionStorage
    } catch {
      storage = undefined
    }
    reloadOncePerCooldown(
      () => {
        void authConfigReady().then((cfg) => {
          const login = loginRedirect(cfg, window.location)
          if (login) window.location.assign(login)
          else window.location.reload()
        })
      },
      storage,
      Date.now(),
    )
  })
}
