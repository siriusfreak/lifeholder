import { MethodOptions_IdempotencyLevel as Idempotency } from '@bufbuild/protobuf/wkt'
import { createClient } from '@connectrpc/connect'
import { describe, expect, it } from 'vitest'
import { createTransport } from '../../api/transport.ts'
import { SearchScope, SearchService } from '../../gen/lifeholder/search/v1/search_pb.ts'
import { searchScope } from './queries.ts'

describe('SearchService over the app transport', () => {
  it('posts the query (a personal filter stays out of the access log), reads coverage with GET', async () => {
    expect(SearchService.method.search.idempotency).toBe(Idempotency.IDEMPOTENT)
    expect(SearchService.method.searchCoverage.idempotency).toBe(Idempotency.NO_SIDE_EFFECTS)
    const seen: { method: string; url: string; body: string }[] = []
    const fetch: typeof globalThis.fetch = async (input, init) => {
      seen.push({
        method: init?.method ?? 'GET',
        url: String(input),
        body: ArrayBuffer.isView(init?.body)
          ? new TextDecoder().decode(init.body)
          : String(init?.body ?? ''),
      })
      return new Response('{}', { headers: { 'Content-Type': 'application/json' } })
    }
    const client = createClient(
      SearchService,
      createTransport({ baseUrl: 'https://lh.test', fetch, reload: () => undefined }),
    )
    await client.search({ q: 'Arztrechnung', scope: SearchScope.MINE })
    await client.searchCoverage({ scope: SearchScope.MINE })
    expect(seen[0]?.method).toBe('POST')
    expect(seen[0]?.url).toBe('https://lh.test/lifeholder.search.v1.SearchService/Search')
    expect(seen[0]?.body).toContain('Arztrechnung')
    expect(seen[1]?.method).toBe('GET')
    expect(seen[1]?.url).toContain('/lifeholder.search.v1.SearchService/SearchCoverage?')
    expect(seen.map((x) => x.url).join(' ')).not.toContain('Arztrechnung')
  })

  it('maps the shell scope to the search scope', () => {
    expect(searchScope('mine')).toBe(SearchScope.MINE)
    expect(searchScope('household')).toBe(SearchScope.HOUSEHOLD)
    expect(searchScope('all')).toBe(SearchScope.ALL)
  })
})
