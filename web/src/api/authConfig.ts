import { useSyncExternalStore } from 'react'

// How people sign in (GET /api/auth/config, httpx.AuthInfo on the server). The composition root
// loads it once at start; until it has arrived, and if it fails, the SPA behaves as in proxy mode:
// a 401 reloads the page and the proxy in front signs the person in on that load.
//   proxy: a proxy signs people in (login_url empty); logout_url is its sign-out path.
//   login: the app signs people in itself: a 401 sends the browser to login_url?return_to=<page>,
//          «Sign out» goes to logout_url (/auth/logout).
//   dev:   DEV_AUTH_USER, no sign-in and no sign-out.
//   demo:  a sandbox with synthetic data (AUTH_MODE=demo): login_url is the page that lists the
//          members (/auth/demo), «Sign out» goes back to it; the shell shows a banner.
export type AuthMode = 'proxy' | 'login' | 'dev' | 'demo'

export interface AuthConfig {
  mode: AuthMode
  login_url: string
  logout_url: string
  provider_name: string
}

export const AUTH_CONFIG_PATH = '/api/auth/config'

// Where «Sign out» went before the server said: Envoy Gateway's OIDC logout path.
export const PROXY_LOGOUT_URL = '/oauth2/logout'

let current: AuthConfig | undefined
let loading: Promise<AuthConfig | undefined> | undefined
const listeners = new Set<() => void>()

function publish(cfg: AuthConfig | undefined): void {
  current = cfg
  for (const fn of listeners) fn()
}

function isAuthConfig(v: unknown): v is AuthConfig {
  if (typeof v !== 'object' || v === null) return false
  const o = v as Record<string, unknown>
  return (
    typeof o.mode === 'string' &&
    typeof o.login_url === 'string' &&
    typeof o.logout_url === 'string' &&
    typeof o.provider_name === 'string'
  )
}

// loadAuthConfig asks the server once; later calls answer the same promise.
export function loadAuthConfig(
  fetchFn: typeof globalThis.fetch = (input, init) => globalThis.fetch(input, init),
): Promise<AuthConfig | undefined> {
  loading ??= fetchFn(AUTH_CONFIG_PATH, {
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  })
    .then(async (res) => {
      const body: unknown = res.ok ? await res.json() : undefined
      const cfg = isAuthConfig(body) ? body : undefined
      publish(cfg)
      return cfg
    })
    .catch(() => undefined)
  return loading
}

// authConfigReady is the configuration once loading has finished (undefined when it never started
// or failed: proxy behaviour).
export function authConfigReady(): Promise<AuthConfig | undefined> {
  return loading ?? Promise.resolve(current)
}

export function authConfig(): AuthConfig | undefined {
  return current
}

// setAuthConfig replaces the configuration (tests and stories).
export function setAuthConfig(cfg: AuthConfig | undefined): void {
  loading = Promise.resolve(cfg)
  publish(cfg)
}

function subscribe(fn: () => void): () => void {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

export function useAuthConfig(): AuthConfig | undefined {
  return useSyncExternalStore(subscribe, authConfig, authConfig)
}

// logoutHref is where «Sign out» goes: the server's logout_url, Envoy's path while the server has
// not answered, and nothing (no entry) when the mode has no sign-out.
export function logoutHref(cfg: AuthConfig | undefined): string | undefined {
  if (!cfg) return PROXY_LOGOUT_URL
  return cfg.logout_url || undefined
}

// loginRedirect is the sign-in URL that comes back to the page the person is on, or undefined when
// the page is to be reloaded instead (proxy and dev).
export function loginRedirect(
  cfg: AuthConfig | undefined,
  loc: Pick<Location, 'pathname' | 'search' | 'hash'>,
): string | undefined {
  if ((cfg?.mode !== 'login' && cfg?.mode !== 'demo') || !cfg.login_url) return undefined
  const back = `${loc.pathname}${loc.search}${loc.hash}`
  return `${cfg.login_url}?return_to=${encodeURIComponent(back)}`
}
