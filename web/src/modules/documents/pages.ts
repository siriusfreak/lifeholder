import type { PageProposal } from '../../gen/lifeholder/documents/v1/documents_pb.ts'

// The page clean-up of a scan (§9.50) as a plan: parts are runs of kept pages cut at the starts,
// dropped pages belong to none. AcceptDocumentPages takes it as it is.
export interface PagePlan {
  parts: { pages: number[]; title?: string }[]
  drop: number[]
}

export function planOf(
  pages: number,
  starts: ReadonlySet<number>,
  drop: ReadonlySet<number>,
  titles: ReadonlyMap<number, string>,
): PagePlan {
  const parts: PagePlan['parts'] = []
  let cur: { pages: number[]; title?: string } | null = null
  for (let p = 1; p <= pages; p++) {
    if (drop.has(p)) continue
    if (cur === null || starts.has(p)) {
      const title = titles.get(p)?.trim()
      cur = title ? { pages: [], title } : { pages: [] }
      parts.push(cur)
    }
    cur.pages.push(p)
  }
  return { parts, drop: [...drop].sort((a, b) => a - b) }
}

// The starts, drops and titles a proposal stands for.
export function editFromProposal(p: PageProposal): {
  starts: Set<number>
  drop: Set<number>
  titles: Map<number, string>
} {
  const starts = new Set<number>()
  const titles = new Map<number, string>()
  for (const part of p.parts) {
    const first = part.pages[0]
    if (first === undefined) continue
    starts.add(first)
    if (part.title) titles.set(first, part.title)
  }
  return { starts, drop: new Set(p.drop), titles }
}
