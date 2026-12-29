// split: a {ru, en} dictionary becomes its English reference plus Russian locale files (ADR 0009 §4,
// web/src/i18n/messages.ts). For
//
//   export const messages = defineMessages({ ru: { … }, en: { … } })
//
// it writes
//
//   export const messages = defineMessages({
//     en: { … },
//     eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
//     lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
//   })
//
// with the Russian entries, comments and all, in `i18n.ru.ts` (loaded when Russian is first used)
// and the eager keys (a module manifest's navigation and tab labels, or every key of a shell
// dictionary) in `i18n.nav.ru.ts`; one file and one glob when a dictionary is all eager or all
// lazy. The English entries stay where they were, byte for byte.
//
// It changes only what it fully understands: a top-level `const` initialised by a call of
// messages.ts's defineMessages whose one argument has exactly `ru` and `en`, both object
// literals of string-literal entries with the same keys. Anything else is left alone with a note,
// and a dictionary already in the per-locale shape is left alone silently, so a second run
// changes nothing.
import { basename, dirname, relative, resolve } from 'node:path'
import type * as TS from 'typescript'
import { applyEdits, type Edit, nameText, parse, trailingComments, ts } from './typescript.ts'

// The glob of a dictionary's locale files: two lower-case letters, `i18n.ru.ts` but neither
// `i18n.nav.ru.ts` nor `i18n.test.ts`.
export const LOCALE_GLOB = '[a-z][a-z]'

export type EagerKeys = 'all' | ReadonlySet<string>

export interface SplitInput {
  // Absolute path of the file and its text.
  path: string
  text: string
  // Absolute path of web/src/i18n/messages.ts.
  messagesFile: string
  // The keys of the dictionary declared as `name` that the shell shows before a page loads.
  eager: (name: string) => EagerKeys
}

export interface NewFile {
  path: string
  text: string
}

export interface SplitResult {
  // The file's new text; undefined when nothing changed.
  text: string | undefined
  files: NewFile[]
  // One line per dictionary converted, and per dictionary left alone and why.
  converted: string[]
  notes: string[]
}

interface Entry {
  key: string
  // The property as written, with the comment lines above it and a comment on its line.
  text: string
}

interface Legacy {
  call: TS.CallExpression
  arg: TS.ObjectLiteralExpression
  statement: TS.VariableStatement
  name: string
  exported: boolean
  ru: TS.PropertyAssignment
  en: TS.PropertyAssignment
  ruEntries: Entry[]
  // Comment lines after Russian's last entry.
  ruTail: string
  keys: string[]
}

function specifier(from: string, to: string): string {
  const rel = relative(dirname(from), to).split('\\').join('/')
  return rel.startsWith('.') ? rel : `./${rel}`
}

// The local name messages.ts's defineMessages is imported as, if it is.
function defineMessagesName(sf: TS.SourceFile, path: string, messagesFile: string) {
  for (const st of sf.statements) {
    if (!ts.isImportDeclaration(st) || !ts.isStringLiteral(st.moduleSpecifier)) continue
    if (resolve(dirname(path), st.moduleSpecifier.text) !== messagesFile) continue
    const named = st.importClause?.namedBindings
    if (!named || !ts.isNamedImports(named)) continue
    for (const el of named.elements) {
      if ((el.propertyName ?? el.name).text === 'defineMessages') return el.name.text
    }
  }
  return undefined
}

function propertiesByName(obj: TS.ObjectLiteralExpression) {
  const out = new Map<string, TS.ObjectLiteralElementLike>()
  for (const p of obj.properties) {
    const n = p.name ? nameText(p.name) : undefined
    out.set(n ?? `#${out.size}`, p)
  }
  return out
}

// The first line break in text[start, end) outside a comment, or -1: a comment that starts
// before it belongs to the line before, also a block comment that goes on over several lines.
function lineBreak(text: string, start: number, end: number): number {
  // TypeScript's leading ranges skip the comments of the line start is on: those are trailing.
  const comments = [
    ...(ts.getTrailingCommentRanges(text, start) ?? []),
    ...(ts.getLeadingCommentRanges(text, start) ?? []),
  ]
  for (let pos = start; pos < end; pos++) {
    if (text[pos] !== '\n') continue
    if (!comments.some((c) => c.pos <= pos && pos < c.end)) return pos
  }
  return -1
}

// The lines above a node: its leading trivia after the first line break (lineBreak).
function linesAbove(text: string, node: TS.Node): string {
  const nl = lineBreak(text, node.getFullStart(), node.getStart())
  return nl < 0 ? '' : text.slice(nl + 1, node.getStart())
}

// The comments between start and end, as written. The text there is the object literal of a
// dictionary (string literals and comments only), so the scanner needs no parser.
function commentsIn(text: string, start: number, end: number): string[] {
  const scanner = ts.createScanner(
    ts.ScriptTarget.Latest,
    false,
    ts.LanguageVariant.Standard,
    text.slice(start, end),
  )
  const out: string[] = []
  for (let k = scanner.scan(); k !== ts.SyntaxKind.EndOfFileToken; k = scanner.scan()) {
    if (k === ts.SyntaxKind.SingleLineCommentTrivia || k === ts.SyntaxKind.MultiLineCommentTrivia)
      out.push(scanner.getTokenText())
  }
  return out
}

function readEntries(
  text: string,
  obj: TS.ObjectLiteralExpression,
): { entries: Entry[]; tail: string } | string {
  const entries: Entry[] = []
  const seen = new Set<string>()
  for (const p of obj.properties) {
    if (!ts.isPropertyAssignment(p)) return `an entry that is not \`key: 'text'\` (${p.getText()})`
    const key = nameText(p.name)
    if (key === undefined) return `a computed key (${p.name.getText()})`
    if (!ts.isStringLiteral(p.initializer) && !ts.isNoSubstitutionTemplateLiteral(p.initializer))
      return `the entry "${key}" is not a string literal`
    if (seen.has(key)) return `the key "${key}" twice`
    seen.add(key)
    const trail = trailingComments(text, p.getEnd())
    entries.push({
      key,
      text: `${linesAbove(text, p)}${p.getText()},${trail.length ? ` ${trail.join(' ')}` : ''}\n`,
    })
  }
  const last = obj.properties[obj.properties.length - 1]
  let tail = ''
  if (last) {
    let pos = last.getEnd()
    while (pos < text.length && /[ \t]/.test(text[pos] ?? '')) pos++
    if (text[pos] === ',') pos++
    const nl = lineBreak(text, pos, obj.getEnd() - 1)
    const rest = nl < 0 ? '' : text.slice(nl + 1, obj.getEnd() - 1)
    if (/\/[/*]/.test(rest)) tail = rest
  }
  return { entries, tail }
}

function legacyOf(
  text: string,
  call: TS.CallExpression,
): Legacy | { skip: string } | { done: true } {
  const [arg, ...more] = call.arguments
  if (!arg || more.length > 0 || !ts.isObjectLiteralExpression(arg))
    return { skip: 'its argument is not one object literal' }
  const props = propertiesByName(arg)
  const names = [...props.keys()].sort().join(',')
  if (
    props.has('en') &&
    !props.has('ru') &&
    [...props.keys()].every((k) => /^(en|eager|lazy)$/.test(k))
  )
    return { done: true }
  if (names !== 'en,ru')
    return { skip: `its argument has ${names || 'no'} properties, not ru and en` }
  const ru = props.get('ru')
  const en = props.get('en')
  if (!ru || !en || !ts.isPropertyAssignment(ru) || !ts.isPropertyAssignment(en))
    return { skip: 'ru or en is not a plain property' }
  if (
    !ts.isObjectLiteralExpression(ru.initializer) ||
    !ts.isObjectLiteralExpression(en.initializer)
  )
    return { skip: 'ru or en is not an object literal' }
  const ruRead = readEntries(text, ru.initializer)
  if (typeof ruRead === 'string') return { skip: `ru has ${ruRead}` }
  const enRead = readEntries(text, en.initializer)
  if (typeof enRead === 'string') return { skip: `en has ${enRead}` }
  const keys = enRead.entries.map((e) => e.key)
  const ruKeys = new Set(ruRead.entries.map((e) => e.key))
  if (keys.length !== ruKeys.size || keys.some((k) => !ruKeys.has(k)))
    return { skip: 'ru and en have different keys' }

  const decl = call.parent
  if (!ts.isVariableDeclaration(decl) || decl.initializer !== call || !ts.isIdentifier(decl.name))
    return { skip: 'it does not initialise a variable' }
  const list = decl.parent
  const statement = list.parent
  if (
    !ts.isVariableDeclarationList(list) ||
    !(list.flags & ts.NodeFlags.Const) ||
    list.declarations.length !== 1 ||
    !ts.isVariableStatement(statement) ||
    !ts.isSourceFile(statement.parent)
  )
    return { skip: 'it is not a top-level const of its own' }
  const exported = !!statement.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)
  return {
    call,
    arg,
    statement,
    name: decl.name.text,
    exported,
    ru,
    en,
    ruEntries: ruRead.entries,
    ruTail: ruRead.tail,
    keys,
  }
}

function localeFile(
  path: string,
  messagesFile: string,
  d: Legacy,
  entries: readonly Entry[],
  tail: string,
  kind: 'all' | 'nav' | 'lazy',
): string {
  const what = {
    all: ', in the main bundle',
    nav: ': its navigation and tab labels, in the main bundle',
    lazy: ', loaded when Russian is first used',
  }[kind]
  return [
    `import type { LocaleMessages } from '${specifier(path, messagesFile)}'`,
    `import type { ${d.name} } from './${basename(path)}'`,
    '',
    `// Russian of ${d.name} (${basename(path)})${what}.`,
    'export default {',
    ...entries.map((e) => e.text.replace(/\n$/, '')),
    ...(tail ? [tail.replace(/\s+$/, '')] : []),
    `} satisfies LocaleMessages<typeof ${d.name}>`,
    '',
  ].join('\n')
}

export function splitDictionaries(input: SplitInput): SplitResult {
  const { path, text, messagesFile } = input
  const result: SplitResult = { text: undefined, files: [], converted: [], notes: [] }
  const sf = parse(path, text)
  const local = defineMessagesName(sf, path, messagesFile)
  if (!local) return result

  const calls: TS.CallExpression[] = []
  const visit = (n: TS.Node) => {
    if (ts.isCallExpression(n) && ts.isIdentifier(n.expression) && n.expression.text === local)
      calls.push(n)
    ts.forEachChild(n, visit)
  }
  visit(sf)

  const stem = basename(path).replace(/\.tsx?$/, '')
  const edits: Edit[] = []
  for (const call of calls) {
    const d = legacyOf(text, call)
    if ('done' in d) continue
    const at = `${basename(path)}:${sf.getLineAndCharacterOfPosition(call.getStart()).line + 1}`
    if ('skip' in d) {
      result.notes.push(`${at}: left alone, ${d.skip}`)
      continue
    }
    // Several dictionaries in one file: each its own files, named after it.
    const base = calls.length > 1 ? `${stem}.${d.name}` : stem
    const wanted = input.eager(d.name)
    const eagerKeys = new Set(wanted === 'all' ? d.keys : d.keys.filter((k) => wanted.has(k)))
    const eagerEntries = d.ruEntries.filter((e) => eagerKeys.has(e.key))
    const lazyEntries = d.ruEntries.filter((e) => !eagerKeys.has(e.key))
    const split = eagerEntries.length > 0 && lazyEntries.length > 0
    const eagerBase = split ? `${base}.nav` : base
    const dir = dirname(path)
    const firstFile = result.files.length

    const lines = [`en: ${d.en.initializer.getText()},`]
    if (eagerEntries.length > 0) {
      lines.push(
        split
          ? '// Navigation and tab labels, in the main bundle in every locale; the rest loads on use.'
          : '// Every locale in the main bundle: the shell shows these before any page loads.',
        `eager: import.meta.glob('./${eagerBase}.${LOCALE_GLOB}.ts', { eager: true, import: 'default' }),`,
      )
      result.files.push({
        path: resolve(dir, `${eagerBase}.ru.ts`),
        text: localeFile(
          path,
          messagesFile,
          d,
          eagerEntries,
          split ? '' : d.ruTail,
          split ? 'nav' : 'all',
        ),
      })
    }
    if (lazyEntries.length > 0) {
      lines.push(`lazy: import.meta.glob('./${base}.${LOCALE_GLOB}.ts', { import: 'default' }),`)
      result.files.push({
        path: resolve(dir, `${base}.ru.ts`),
        text: localeFile(path, messagesFile, d, lazyEntries, d.ruTail, 'lazy'),
      })
    }
    const above = (p: TS.Node) => {
      const lead = text.slice(p.getFullStart(), p.getStart())
      return /\/[/*]/.test(lead)
        ? `${lead.replace(/^[ \t]*\n/, '').replace(/^\s+|\s+$/g, '')}\n`
        : ''
    }
    const arg = `{\n${above(d.en)}${lines.join('\n')}\n}`
    edits.push({ start: d.arg.getStart(), end: d.arg.getEnd(), text: arg })
    if (!d.exported) {
      // The locale files name the dictionary's type: `import type { x } from './x.tsx'`.
      edits.push({ start: d.statement.getStart(), end: d.statement.getStart(), text: 'export ' })
    }
    // A comment of the argument that none of the new texts carries (above ru, after the last
    // property, on the line of ru's brace) is gone: listed, so the sweep's reader can move it.
    const written = [arg, ...result.files.slice(firstFile).map((f) => f.text)].join('\n')
    for (const c of commentsIn(text, d.arg.getStart(), d.arg.getEnd())) {
      if (!written.includes(c))
        result.notes.push(`${at}: a comment moved nowhere, check it: ${c.split('\n')[0]}`)
    }
    result.converted.push(
      `${at}: ${d.name}, ${d.keys.length} keys` +
        (eagerEntries.length ? `, ${eagerEntries.length} eager` : '') +
        (lazyEntries.length ? `, ${lazyEntries.length} lazy` : ''),
    )
  }
  if (edits.length > 0) result.text = applyEdits(text, edits)
  return result
}
