// A mail's plain text as it is shown when the message has no HTML part (or the frame is not
// wanted): marketing senders write every link as «Text<https://tracker/…>», often with the
// brackets on lines of their own, and the stored text of an HTML-only mail is Markdown
// («[Text](https://…)»). tidyMailText turns both into a link part, keeps paragraphs, and drops the
// noise lines around them.

export interface MailTextPart {
  text: string
  // An http(s) address: shown as a chip with its domain that asks before it opens.
  url?: string
}

const URL_CHARS = String.raw`https?:\/\/[^\s<>"'\x60\]\[()]+(?:\([^\s<>()]*\)[^\s<>"'\x60\]\[()]*)*`
// «[label](url)», «<url>» (spaces and line breaks allowed inside the brackets) or a bare url.
const LINK_RE = new RegExp(
  String.raw`\[([^\]\n]{1,300})\]\(\s*(${URL_CHARS})\s*\)|<+\s*(${URL_CHARS})\s*>+|(${URL_CHARS})`,
  'gi',
)
const TRAILING = /[.,;:!?»]+$/

// tidy collapses what is left between the links: spaces before a line break, runs of empty lines
// (three or more line breaks become one empty line), and lines holding only a bracket.
function tidy(text: string): string {
  return text
    .replace(/[ \t]+\n/g, '\n')
    .replace(/\n[ \t]*[<>][ \t]*(?=\n)/g, '\n')
    .replace(/\n{3,}/g, '\n\n')
}

export function tidyMailText(raw: string): MailTextPart[] {
  const text = raw.replace(/\r\n?/g, '\n')
  const out: MailTextPart[] = []
  const push = (s: string) => {
    if (!s) return
    const last = out[out.length - 1]
    if (last && !last.url) last.text += s
    else out.push({ text: s })
  }
  let at = 0
  for (const m of text.matchAll(LINK_RE)) {
    const start = m.index ?? 0
    push(text.slice(at, start))
    let url = m[2] ?? m[3] ?? m[4] ?? ''
    let end = start + m[0].length
    if (m[4]) {
      const trimmed = url.replace(TRAILING, '')
      end -= url.length - trimmed.length
      url = trimmed
    }
    out.push({ text: m[1]?.trim() ?? '', url })
    at = end
  }
  push(text.slice(at))
  const parts = out.map((p) => (p.url ? p : { text: tidy(p.text) }))
  // A chip set right against a word («unterwegs<https://…>») gets a space on that side.
  parts.forEach((p, i) => {
    if (!p.url) return
    const before = parts[i - 1]
    if (before && !before.url && /[^\s([«„"'/]$/.test(before.text)) before.text += ' '
    const after = parts[i + 1]
    if (after && !after.url && /^[\p{L}\p{N}]/u.test(after.text)) after.text = ` ${after.text}`
  })
  const first = parts[0]
  if (first && !first.url) first.text = first.text.trimStart()
  const last = parts[parts.length - 1]
  if (last && !last.url) last.text = last.text.trimEnd()
  return parts.filter((p) => p.url || p.text !== '')
}
