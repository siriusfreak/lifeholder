import { Fragment } from 'react'
import { ExternalLink } from './ExternalLink.tsx'
import './Untrusted.css'

// An http(s) address in a text: up to whitespace, quotes or angle brackets; a closing
// punctuation mark that ends a sentence is not part of it.
const URL_RE = /https?:\/\/[^\s<>"'`]+/gi
const TRAILING = /[.,;:!?)\]}»]+$/

export interface UntrustedPart {
  text: string
  url?: string
}

// splitUntrusted cuts a text into plain runs and the http(s) addresses in it.
export function splitUntrusted(text: string): UntrustedPart[] {
  const out: UntrustedPart[] = []
  let at = 0
  for (const m of text.matchAll(URL_RE)) {
    const start = m.index ?? 0
    const raw = m[0]
    const url = raw.replace(TRAILING, '')
    if (start > at) out.push({ text: text.slice(at, start) })
    out.push({ text: url, url })
    at = start + url.length
  }
  if (at < text.length) out.push({ text: text.slice(at) })
  return out
}

// Text from outside (a mail, a scan's transcription, a statement's purpose; owner decision
// fe-untrusted_render): rendered as text only — markup in it stays characters, never elements —
// with line breaks kept, and an http(s) address in it is an ExternalLink, which shows its domain
// and opens only after the person confirmed the address. Nothing else in it is ever a link.
export function Untrusted({ text, testId }: { text: string; testId?: string }) {
  return (
    <div className="kit-untrusted" data-testid={testId}>
      {splitUntrusted(text).map((p, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the parts of one fixed text, in order.
        <Fragment key={i}>
          {p.url ? <ExternalLink href={p.url}>{p.text}</ExternalLink> : p.text}
        </Fragment>
      ))}
    </div>
  )
}
