import { Fragment, type ReactNode } from 'react'
import { Link } from 'react-router'
import { ExternalLink } from '../../ui/kit/ExternalLink.tsx'

// A small Markdown renderer for agent answers. It builds React elements only (never HTML strings,
// never dangerouslySetInnerHTML), so text from mail, documents or web pages that reached an answer
// cannot inject markup: raw HTML shows as text. Supported: paragraphs, headings, lists, tables,
// fenced code, quotes, rules; **bold**, *italic*, `code`, links (http(s) and in-app paths only)
// and citation markers [[kind:id]], which become numbered chips when the citation resolved.
//
// An answer can carry what an injected instruction asked for (AGENT-FIRST §1.5, A0.6): an
// external link shows its domain and opens only after the person confirmed the address
// (ExternalLink), and one with a query string, the shape that would carry data out
// (https://evil/?q=<IBAN>), is shown as text and never becomes a link.

export interface Citation {
  n: number
  title: string
  url: string
}

export type CitationLookup = (key: string) => Citation | undefined

interface Ctx {
  cite: CitationLookup
}

// ---------- blocks ----------

type Block =
  | { t: 'p'; text: string }
  | { t: 'h'; level: number; text: string }
  | { t: 'ul' | 'ol'; items: string[] }
  | { t: 'code'; text: string }
  | { t: 'quote'; text: string }
  | { t: 'table'; head: string[]; rows: string[][] }
  | { t: 'hr' }

const ulItem = /^\s*[-*+]\s+(.*)$/
const olItem = /^\s*\d+[.)]\s+(.*)$/
const heading = /^(#{1,6})\s+(.*)$/
const tableSep = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/

function cells(line: string): string[] {
  let s = line.trim()
  if (s.startsWith('|')) s = s.slice(1)
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1)
  return s.split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, '|'))
}

export function parseBlocks(src: string): Block[] {
  const lines = src.replace(/\r\n/g, '\n').split('\n')
  const out: Block[] = []
  let para: string[] = []
  const flush = () => {
    if (para.length > 0) out.push({ t: 'p', text: para.join('\n') })
    para = []
  }
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i] ?? ''
    if (line.trim().startsWith('```')) {
      flush()
      const code: string[] = []
      i++
      while (i < lines.length && !(lines[i] ?? '').trim().startsWith('```')) {
        code.push(lines[i] ?? '')
        i++
      }
      out.push({ t: 'code', text: code.join('\n') })
      continue
    }
    if (line.trim() === '') {
      flush()
      continue
    }
    const h = heading.exec(line)
    if (h) {
      flush()
      out.push({ t: 'h', level: (h[1] ?? '#').length, text: h[2] ?? '' })
      continue
    }
    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) {
      flush()
      out.push({ t: 'hr' })
      continue
    }
    const next = lines[i + 1] ?? ''
    if (line.includes('|') && tableSep.test(next)) {
      flush()
      const head = cells(line)
      const rows: string[][] = []
      i += 2
      while (i < lines.length && (lines[i] ?? '').includes('|') && (lines[i] ?? '').trim() !== '') {
        rows.push(cells(lines[i] ?? ''))
        i++
      }
      i--
      out.push({ t: 'table', head, rows })
      continue
    }
    const listRe = ulItem.test(line) ? ulItem : olItem.test(line) ? olItem : null
    if (listRe) {
      flush()
      const items: string[] = []
      while (i < lines.length && listRe.test(lines[i] ?? '')) {
        items.push(listRe.exec(lines[i] ?? '')?.[1] ?? '')
        // Indented continuation lines belong to the item.
        while (
          i + 1 < lines.length &&
          /^\s{2,}\S/.test(lines[i + 1] ?? '') &&
          !listRe.test(lines[i + 1] ?? '')
        ) {
          items[items.length - 1] += `\n${(lines[i + 1] ?? '').trim()}`
          i++
        }
        i++
      }
      i--
      out.push({ t: listRe === ulItem ? 'ul' : 'ol', items })
      continue
    }
    if (line.startsWith('>')) {
      flush()
      const quote: string[] = []
      while (i < lines.length && (lines[i] ?? '').startsWith('>')) {
        quote.push((lines[i] ?? '').replace(/^>\s?/, ''))
        i++
      }
      i--
      out.push({ t: 'quote', text: quote.join('\n') })
      continue
    }
    para.push(line)
  }
  flush()
  return out
}

// ---------- inline ----------

// Order matters: escapes, code and citations first so their contents are not parsed further.
const inlineRe =
  /\\([\\`*_[\]()<>#|!-])|`([^`]+)`|\[\[([a-z][a-z0-9_]*:[0-9a-fA-F-]{36})\]\]|\[([^\]]+)\]\(((?:[^()\s]|\([^()\s]*\))+)\)|\*\*([^*]+)\*\*|__([^_]+)__|\*([^*\s][^*]*)\*|_([^_\s][^_]*)_|\n/g

// safeHref keeps http(s) links and in-app paths; anything else (javascript:, data:, //host)
// renders as plain text. query: an external link with a query string or fragment, shown as text.
export function safeHref(
  href: string,
): { href: string; internal: boolean; query?: boolean } | null {
  if (href.startsWith('/') && !href.startsWith('//')) return { href, internal: true }
  try {
    const u = new URL(href)
    if (u.protocol === 'http:' || u.protocol === 'https:')
      return { href: u.href, internal: false, query: u.search !== '' || u.hash !== '' }
  } catch {
    // not a URL
  }
  return null
}

function inline(text: string, ctx: Ctx, keyPrefix: string): ReactNode[] {
  const out: ReactNode[] = []
  let last = 0
  let n = 0
  const key = () => `${keyPrefix}.${n++}`
  for (const m of text.matchAll(inlineRe)) {
    const at = m.index ?? 0
    if (at > last) out.push(text.slice(last, at))
    last = at + m[0].length
    const [whole, esc, code, cite, linkText, linkHref, b1, b2, i1, i2] = m
    if (esc !== undefined) out.push(esc)
    else if (code !== undefined) out.push(<code key={key()}>{code}</code>)
    else if (cite !== undefined) {
      const c = ctx.cite(cite.toLowerCase())
      if (c) {
        out.push(
          <Link key={key()} className="cite" to={c.url} title={c.title} data-testid="chat-cite">
            {c.n}
          </Link>,
        )
      }
    } else if (linkText !== undefined && linkHref !== undefined) {
      const safe = safeHref(linkHref)
      const label = inline(linkText, ctx, key())
      if (!safe) out.push(<Fragment key={key()}>{label}</Fragment>)
      else if (safe.internal)
        out.push(
          <Link key={key()} to={safe.href}>
            {label}
          </Link>,
        )
      else if (safe.query)
        out.push(
          <Fragment key={key()}>
            {label} (<code>{safe.href}</code>)
          </Fragment>,
        )
      else
        out.push(
          <ExternalLink key={key()} href={safe.href}>
            {label}
          </ExternalLink>,
        )
    } else if (b1 !== undefined || b2 !== undefined)
      out.push(<strong key={key()}>{inline(b1 ?? b2 ?? '', ctx, key())}</strong>)
    else if (i1 !== undefined || i2 !== undefined)
      out.push(<em key={key()}>{inline(i1 ?? i2 ?? '', ctx, key())}</em>)
    else if (whole === '\n') out.push(<br key={key()} />)
  }
  if (last < text.length) out.push(text.slice(last))
  return out
}

// ---------- render ----------

export function Markdown({ source, cite }: { source: string; cite: CitationLookup }) {
  const ctx: Ctx = { cite }
  return (
    <>
      {parseBlocks(source).map((b, i) => {
        const k = `b${i}`
        switch (b.t) {
          case 'p':
            return <p key={k}>{inline(b.text, ctx, k)}</p>
          case 'h': {
            // Answers sit below the page's h1 and are short: two heading sizes are enough.
            const Tag = b.level <= 3 ? 'h3' : 'h4'
            return <Tag key={k}>{inline(b.text, ctx, k)}</Tag>
          }
          case 'ul':
          case 'ol': {
            const Tag = b.t
            return (
              <Tag key={k}>
                {b.items.map((it, j) => (
                  // biome-ignore lint/suspicious/noArrayIndexKey: items have no identity beyond position
                  <li key={j}>{inline(it, ctx, `${k}.${j}`)}</li>
                ))}
              </Tag>
            )
          }
          case 'code':
            return (
              <pre key={k}>
                <code>{b.text}</code>
              </pre>
            )
          case 'quote':
            return <blockquote key={k}>{inline(b.text, ctx, k)}</blockquote>
          case 'hr':
            return <hr key={k} />
          case 'table':
            return (
              <div key={k} className="tblwrap">
                <table className="md-table">
                  <thead>
                    <tr>
                      {b.head.map((h, j) => (
                        // biome-ignore lint/suspicious/noArrayIndexKey: columns are positional
                        <th key={j}>{inline(h, ctx, `${k}.h${j}`)}</th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {b.rows.map((r, j) => (
                      // biome-ignore lint/suspicious/noArrayIndexKey: rows are positional
                      <tr key={j}>
                        {r.map((c, x) => (
                          // biome-ignore lint/suspicious/noArrayIndexKey: columns are positional
                          <td key={x}>{inline(c, ctx, `${k}.${j}.${x}`)}</td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )
        }
        return null
      })}
    </>
  )
}
