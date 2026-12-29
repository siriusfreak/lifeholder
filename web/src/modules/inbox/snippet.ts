// cleanSnippet turns a stored mail preview into plain text for a list row. Previews of HTML-only
// mail are cut from the body converted to Markdown, and older ones from raw HTML, so they can
// carry tags («<br />»), link syntax («[Track](https://…)»), images and entities; long bare
// URLs are shortened to their host.
const ENTITIES: Record<string, string> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
  nbsp: ' ',
  ensp: ' ',
  emsp: ' ',
  thinsp: ' ',
  ndash: '–',
  mdash: '—',
  hellip: '…',
  laquo: '«',
  raquo: '»',
  lsquo: '‘',
  rsquo: '’',
  sbquo: '‚',
  ldquo: '“',
  rdquo: '”',
  bdquo: '„',
  bull: '•',
  middot: '·',
  euro: '€',
  copy: '©',
  reg: '®',
  trade: '™',
  // Invisible: marketing preheaders pad themselves with runs of these.
  zwnj: '',
  zwj: '',
  shy: '',
  lrm: '',
  rlm: '',
}

// decodeEntity turns one character reference into its text, or keeps it when it is unknown.
function decodeEntity(ref: string, name: string): string {
  if (name[0] === '#') {
    const hex = name[1] === 'x' || name[1] === 'X'
    const code = Number.parseInt(name.slice(hex ? 2 : 1), hex ? 16 : 10)
    if (
      !Number.isFinite(code) ||
      code <= 0 ||
      code > 0x10ffff ||
      (code >= 0xd800 && code <= 0xdfff)
    ) {
      return ref
    }
    return String.fromCodePoint(code)
  }
  return ENTITIES[name.toLowerCase()] ?? ref
}

// INVISIBLE: characters that render as nothing (zero-width ones, soft hyphens, the combining
// grapheme joiner and the BOM), also when the preview carries them as such rather than as entities.
const INVISIBLE = /[\u00AD\u180E\u200B-\u200F\u2060-\u2064\uFEFF]|\u034F/g

// shortenUrl writes a bare URL with a long path or query as its host and «/…». A URL with a short
// tail, or none, stays whole: cutting into the host would make it unreadable.
function shortenUrl(url: string, host: string, tail: string | undefined): string {
  return tail && tail.length >= 24 ? `${host}/…` : url
}

export function cleanSnippet(s: string): string {
  return (
    s
      .replace(/<!--[\s\S]*?(?:-->|$)/g, ' ')
      // Tags, also one cut off at the end of the preview.
      .replace(/<\/?[a-z][a-z0-9-]*(?:\s[^<>]*)?\/?(?:>|$)/gi, ' ')
      .replace(/<!doctype[^>]*>/gi, ' ')
      // Images carry no text; links keep theirs. A link cut off by the preview's end too.
      .replace(/!\[[^\]]*\]\([^)]*(?:\)|$)/g, ' ')
      .replace(/\[([^\]]*)\]\([^)\s]*(?:\s+"[^"]*")?(?:\)|$)/g, ' $1 ')
      .replace(/<(https?:\/\/[^>\s]+)>/g, ' $1 ')
      .replace(/&(#\d{1,7}|#x[\da-f]{1,6}|[a-z]+);/gi, decodeEntity)
      .replace(INVISIBLE, '')
      // Emphasis, headings and rules of the Markdown body.
      .replace(/(\*\*|__)(\S(?:.*?\S)?)\1/g, '$2')
      .replace(/(^|\s)#{1,6}\s/g, '$1')
      .replace(/(^|\s)(?:-{3,}|\*{3,}|_{3,})(?=\s|$)/g, '$1')
      .replace(/https?:\/\/([^/?#\s]+)([/?#]\S*)?/g, shortenUrl)
      .replace(/\s+/g, ' ')
      .trim()
  )
}
