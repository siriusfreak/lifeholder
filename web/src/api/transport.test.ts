import { Code, ConnectError, createClient } from '@connectrpc/connect'
import { describe, expect, it, vi } from 'vitest'
import { EchoService } from '../test/echoService.ts'
import { CSRF_HEADER } from './client.ts'
import { isUnreachable } from './rpcErrors.ts'
import { createTransport, DEFAULT_TIMEOUT_MS } from './transport.ts'

type Call = { url: URL; init: RequestInit }

// A fetch fake that records each call and answers with the given response.
function fakeFetch(answer: () => Response | Promise<Response>) {
  const calls: Call[] = []
  const fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: new URL(String(input)), init: init ?? {} })
    return answer()
  })
  return { fetch: fetch as unknown as typeof globalThis.fetch, calls }
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

const headers = (c: Call | undefined) => new Headers(c?.init.headers)

describe('createTransport', () => {
  it('sends NO_SIDE_EFFECTS methods as GET with the message in the query', async () => {
    const { fetch, calls } = fakeFetch(() => json({ display_name: 'Ada', count: 2 }))
    const client = createClient(EchoService, createTransport({ baseUrl: 'http://app.test', fetch }))
    const res = await client.getEcho({ itemId: 'x1', pageSize: 5 })
    expect(res).toMatchObject({ displayName: 'Ada', count: 2 })

    const call = calls[0]
    expect(call?.init.method).toBe('GET')
    expect(call?.url.pathname).toBe('/lh.test.v1.EchoService/GetEcho')
    expect(call?.url.searchParams.get('connect')).toBe('v1')
    expect(call?.url.searchParams.get('encoding')).toBe('json')
    // Proto field names on the wire, as the server writes them and the REST API spells them.
    expect(JSON.parse(call?.url.searchParams.get('message') ?? '')).toEqual({
      item_id: 'x1',
      page_size: 5,
    })
    expect(call?.init.body ?? null).toBeNull()
    expect(headers(call).get(CSRF_HEADER)).toBe('1')
  })

  it('sends other methods as POST with the session settings', async () => {
    const { fetch, calls } = fakeFetch(() => json({ display_name: 'Ada' }))
    const client = createClient(EchoService, createTransport({ baseUrl: 'http://app.test', fetch }))
    await client.setEcho({ itemId: 'x1' })

    const call = calls[0]
    expect(call?.init.method).toBe('POST')
    expect(call?.url.pathname).toBe('/lh.test.v1.EchoService/SetEcho')
    expect(JSON.parse(new TextDecoder().decode(call?.init.body as Uint8Array))).toEqual({
      item_id: 'x1',
    })
    expect(call?.init.redirect).toBe('manual')
    expect(call?.init.credentials).toBe('same-origin')
    const h = headers(call)
    expect(h.get(CSRF_HEADER)).toBe('1')
    expect(h.get('Connect-Protocol-Version')).toBe('1')
    expect(h.get('Content-Type')).toBe('application/json')
    expect(h.get('Connect-Timeout-Ms')).toBe(String(DEFAULT_TIMEOUT_MS))
  })

  it('sends every call with keepalive when asked to', async () => {
    const { fetch, calls } = fakeFetch(() => json({ display_name: 'Ada' }))
    const plain = createClient(EchoService, createTransport({ baseUrl: 'http://app.test', fetch }))
    const kept = createClient(
      EchoService,
      createTransport({ baseUrl: 'http://app.test', fetch, keepalive: true }),
    )
    await plain.setEcho({ itemId: 'x1' })
    await kept.setEcho({ itemId: 'x1' })
    expect(calls[0]?.init.keepalive).toBeUndefined()
    expect(calls[1]?.init.keepalive).toBe(true)
  })

  it('reads responses with fields this build does not know yet', async () => {
    const { fetch } = fakeFetch(() => json({ display_name: 'Ada', added_later: { x: 1 } }))
    const client = createClient(EchoService, createTransport({ baseUrl: 'http://app.test', fetch }))
    await expect(client.setEcho({})).resolves.toMatchObject({ displayName: 'Ada' })
  })

  it('reloads the page once when the session is gone (401)', async () => {
    const { fetch } = fakeFetch(() => new Response(null, { status: 401 }))
    const reload = vi.fn()
    const client = createClient(
      EchoService,
      createTransport({ baseUrl: 'http://app.test', fetch, reload }),
    )
    const results = await Promise.allSettled([client.setEcho({}), client.getEcho({})])
    for (const r of results) {
      expect(r.status).toBe('rejected')
      if (r.status === 'rejected')
        expect(ConnectError.from(r.reason).code).toBe(Code.Unauthenticated)
    }
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('treats an opaque redirect (expired Envoy session) like 401', async () => {
    const { fetch } = fakeFetch(() => {
      const res = new Response(null, { status: 200 })
      Object.defineProperty(res, 'type', { value: 'opaqueredirect' })
      return res
    })
    const reload = vi.fn()
    const client = createClient(
      EchoService,
      createTransport({ baseUrl: 'http://app.test', fetch, reload }),
    )
    await expect(client.getEcho({})).rejects.toMatchObject({ code: Code.Unauthenticated })
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('reports a failed fetch as unreachable and does not reload', async () => {
    const reload = vi.fn()
    const fetch = vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    }) as unknown as typeof globalThis.fetch
    const client = createClient(
      EchoService,
      createTransport({ baseUrl: 'http://app.test', fetch, reload }),
    )
    const err = await client.getEcho({}).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ConnectError)
    expect(isUnreachable(err)).toBe(true)
    expect(reload).not.toHaveBeenCalled()
  })
})
