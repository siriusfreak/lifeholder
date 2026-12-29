// Search highlights in a rendered pdf.js text layer: each text div's matches are wrapped in <mark>.
// A match that spans two divs (a word broken across text runs) is not highlighted; counting uses
// the same per-item rule, so "3 / 12" and the marks agree.

export function normalise(s: string): string {
  return s.toLocaleLowerCase()
}

// Positions of q in text (case-insensitive), non-overlapping.
export function findAll(text: string, q: string): number[] {
  const needle = normalise(q)
  if (!needle) return []
  const hay = normalise(text)
  const out: number[] = []
  let i = hay.indexOf(needle)
  while (i >= 0) {
    out.push(i)
    i = hay.indexOf(needle, i + needle.length)
  }
  return out
}

export function countMatches(items: readonly string[], q: string): number {
  let n = 0
  for (const s of items) n += findAll(s, q).length
  return n
}

// Wraps matches in the divs; the active (0-based on this page) one gets the "sel" class and is
// returned so the caller can scroll it into view.
export function highlightDivs(
  divs: readonly HTMLElement[],
  q: string,
  active: number | null,
): HTMLElement | null {
  let n = 0
  let selected: HTMLElement | null = null
  for (const div of divs) {
    // Restore the plain text first (a previous query may have wrapped it).
    if (div.dataset.lhText !== undefined) div.textContent = div.dataset.lhText
    const text = div.textContent ?? ''
    const hits = q ? findAll(text, q) : []
    if (hits.length === 0) continue
    div.dataset.lhText = text
    const frag = document.createDocumentFragment()
    let pos = 0
    for (const h of hits) {
      if (h > pos) frag.append(text.slice(pos, h))
      const mark = document.createElement('mark')
      mark.className = n === active ? 'pv-hit sel' : 'pv-hit'
      mark.textContent = text.slice(h, h + q.length)
      if (n === active) selected = mark
      frag.append(mark)
      pos = h + q.length
      n++
    }
    if (pos < text.length) frag.append(text.slice(pos))
    div.replaceChildren(frag)
  }
  return selected
}
