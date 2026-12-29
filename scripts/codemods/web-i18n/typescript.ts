// The web's own TypeScript (web/node_modules): the parser the codemod reads sources with is the one
// tsc checks them with. The codemod has no node_modules of its own.
import { createRequire } from 'node:module'
import type * as TS from 'typescript'

const require = createRequire(new URL('../../../web/package.json', import.meta.url))

export const ts: typeof TS = require('typescript')

export function parse(path: string, text: string): TS.SourceFile {
  const kind = path.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  return ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true, kind)
}

// The text of a property name or a string literal: `'nav.title'`, `nav`, `"x"`.
export function nameText(node: TS.Node): string | undefined {
  if (ts.isIdentifier(node) || ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node))
    return node.text
  return undefined
}

export interface Edit {
  start: number
  end: number
  text: string
}

// applyEdits replaces the ranges (which must not overlap) in text.
export function applyEdits(text: string, edits: readonly Edit[]): string {
  let out = text
  for (const e of [...edits].sort((a, b) => b.start - a.start)) {
    out = out.slice(0, e.start) + e.text + out.slice(e.end)
  }
  return out
}

// The comments between pos and the next token (the ones above a property), each as written.
export function leadingComments(text: string, pos: number): string[] {
  return (ts.getLeadingCommentRanges(text, pos) ?? []).map((r) => text.slice(r.pos, r.end))
}

// The comments after end on the same line, past a comma: `'a': 'b', // why`.
export function trailingComments(text: string, end: number): string[] {
  let pos = end
  while (pos < text.length && (text[pos] === ' ' || text[pos] === '\t')) pos++
  if (text[pos] === ',') pos++
  return (ts.getTrailingCommentRanges(text, pos) ?? []).map((r) => text.slice(r.pos, r.end))
}
