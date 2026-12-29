import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  type AuthConfig,
  authConfig,
  authConfigReady,
  loginRedirect,
  logoutHref,
  setAuthConfig,
} from './authConfig.ts'
import { defaultReload } from './client.ts'

const login: AuthConfig = {
  mode: 'login',
  login_url: '/auth/login',
  logout_url: '/auth/logout',
  provider_name: 'Example ID',
}
const proxy: AuthConfig = {
  mode: 'proxy',
  login_url: '',
  logout_url: '/oauth2/logout',
  provider_name: 'Example ID',
}

describe('auth config', () => {
  afterEach(() => setAuthConfig(undefined))

  it('loads once from /api/auth/config and keeps what it read', async () => {
    const fetchFn = vi.fn(async () => new Response(JSON.stringify(login), { status: 200 }))
    // A fresh module state: setAuthConfig left a resolved promise behind.
    vi.resetModules()
    const fresh = await import('./authConfig.ts')
    await expect(fresh.loadAuthConfig(fetchFn)).resolves.toEqual(login)
    await fresh.loadAuthConfig(fetchFn)
    expect(fetchFn).toHaveBeenCalledTimes(1)
    expect(fetchFn).toHaveBeenCalledWith(
      '/api/auth/config',
      expect.objectContaining({ credentials: 'same-origin' }),
    )
    expect(fresh.authConfig()).toEqual(login)
  })

  it('falls back to proxy behaviour when the answer is missing or malformed', async () => {
    for (const res of [
      new Response('nope', { status: 404 }),
      new Response(JSON.stringify({ mode: 'login' }), { status: 200 }),
    ]) {
      vi.resetModules()
      const fresh = await import('./authConfig.ts')
      await expect(fresh.loadAuthConfig(async () => res)).resolves.toBeUndefined()
      expect(fresh.logoutHref(fresh.authConfig())).toBe('/oauth2/logout')
    }
    vi.resetModules()
    const fresh = await import('./authConfig.ts')
    await expect(
      fresh.loadAuthConfig(async () => {
        throw new TypeError('offline')
      }),
    ).resolves.toBeUndefined()
  })

  it('names the sign-in with the page to come back to only in login mode', () => {
    const loc = { pathname: '/finance', search: '?tab=review', hash: '#x' }
    expect(loginRedirect(login, loc)).toBe('/auth/login?return_to=%2Ffinance%3Ftab%3Dreview%23x')
    expect(loginRedirect({ ...login, mode: 'demo', login_url: '/auth/demo' }, loc)).toBe(
      '/auth/demo?return_to=%2Ffinance%3Ftab%3Dreview%23x',
    )
    expect(loginRedirect(proxy, loc)).toBeUndefined()
    expect(loginRedirect(undefined, loc)).toBeUndefined()
    expect(loginRedirect({ ...login, login_url: '' }, loc)).toBeUndefined()
  })

  it('names the sign-out', () => {
    expect(logoutHref(undefined)).toBe('/oauth2/logout')
    expect(logoutHref(login)).toBe('/auth/logout')
    expect(logoutHref({ ...proxy, logout_url: '/oauth2/sign_out' })).toBe('/oauth2/sign_out')
    expect(logoutHref({ ...proxy, mode: 'dev', logout_url: '' })).toBeUndefined()
  })

  it('setAuthConfig publishes to authConfig and authConfigReady', async () => {
    setAuthConfig(proxy)
    expect(authConfig()).toEqual(proxy)
    await expect(authConfigReady()).resolves.toEqual(proxy)
  })
})

describe('defaultReload', () => {
  afterEach(() => {
    setAuthConfig(undefined)
    vi.unstubAllGlobals()
    try {
      window.sessionStorage.clear()
    } catch {
      // jsdom always has storage
    }
  })

  function stubLocation() {
    const loc = {
      pathname: '/tasks',
      search: '?view=open',
      hash: '',
      assign: vi.fn(),
      reload: vi.fn(),
    }
    vi.stubGlobal('location', loc)
    vi.spyOn(window, 'location', 'get').mockReturnValue(loc as unknown as Location)
    return loc
  }

  it('sends the browser to the sign-in in login mode', async () => {
    const loc = stubLocation()
    setAuthConfig(login)
    defaultReload()
    await vi.waitFor(() =>
      expect(loc.assign).toHaveBeenCalledWith('/auth/login?return_to=%2Ftasks%3Fview%3Dopen'),
    )
    expect(loc.reload).not.toHaveBeenCalled()
  })

  it('reloads behind a proxy, as before', async () => {
    const loc = stubLocation()
    setAuthConfig(proxy)
    defaultReload()
    await vi.waitFor(() => expect(loc.reload).toHaveBeenCalled())
    expect(loc.assign).not.toHaveBeenCalled()
  })
})
