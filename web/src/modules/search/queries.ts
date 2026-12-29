import { timestampMs } from '@bufbuild/protobuf/wkt'
import { enumOf } from '../../api/restShape.ts'
import type { Scope } from '../../app/scope.tsx'
import {
  type SearchCoverageResponse,
  type SearchHit,
  type SearchResponse,
  SearchScope,
  SearchScopeSchema,
  SearchService,
} from '../../gen/lifeholder/search/v1/search_pb.ts'

// The ⌘K palette's record search on lifeholder.search.v1.SearchService. Search is declared
// IDEMPOTENT, not NO_SIDE_EFFECTS, so the transport sends it as a POST: the query is a personal
// filter and stays out of Envoy's access log (ARCH-V2 §2.8). Coverage carries only the scope and
// goes as a GET. The server answers only records the caller may see.

export type { SearchCoverageResponse, SearchHit, SearchResponse }
export { SearchService }

// How many hits the palette asks for.
export const SEARCH_LIMIT = 30

// The search scope of the shell's scope switch.
export function searchScope(scope: Scope): SearchScope {
  return (enumOf(SearchScopeSchema, scope) ?? SearchScope.ALL) as SearchScope
}

// Groups hits by record kind, keeping the order in which each kind first appears (best first).
export function groupHits(hits: readonly SearchHit[]): { kind: string; hits: SearchHit[] }[] {
  const groups = new Map<string, SearchHit[]>()
  for (const h of hits) {
    const kind = h.ref?.kind ?? ''
    const list = groups.get(kind)
    if (list) list.push(h)
    else groups.set(kind, [h])
  }
  // Within a kind the dated records come newest first (they are all matches; a list of bookings
  // read in date order), the undated ones keep the server's order after them.
  const dated = (h: SearchHit) => (h.occurredAt ? timestampMs(h.occurredAt) : undefined)
  return [...groups].map(([kind, list]) => ({
    kind,
    hits: list
      .map((h, i) => ({ h, i }))
      .sort((a, b) => {
        const x = dated(a.h)
        const y = dated(b.h)
        if (x !== undefined && y !== undefined && x !== y) return y - x
        if (x !== undefined && y === undefined) return -1
        if (x === undefined && y !== undefined) return 1
        return a.i - b.i
      })
      .map((x) => x.h),
  }))
}

// Share of the caller's searchable passages that are in the semantic index, as a whole percent
// rounded down (99.6% is still "99%": not done yet). undefined when there is nothing to report:
// semantic search is off, nothing is indexed, or everything is embedded.
export function indexingPercent(
  c: Pick<SearchCoverageResponse, 'semantic' | 'total' | 'embedded'> | undefined,
): number | undefined {
  if (!c?.semantic || c.total === 0 || c.embedded >= c.total) return undefined
  return Math.floor((c.embedded / c.total) * 100)
}
