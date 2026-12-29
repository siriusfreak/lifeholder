// intl: the binary locale branches become web/src/i18n/format.ts's helpers (ADR 0009 §4), each
// with the same answer for every string the old branch was given:
//
//   L === 'ru' ? 'ru-RU' : 'en-GB'             → intlLocale(L)
//   L !== 'ru' ? 'en-GB' : 'ru-RU'             → intlLocale(L)
//   { ru: 'ru-RU', en: 'en-GB' } (as const)    → INTL_LOCALE
//   new Intl.PluralRules(<either>).select(n)   → pluralCategory(L, n)
//   L === 'ru' ? x.replace('.', ',') : x       → localizeDecimal(x, L)
//
// A branch that sends every other locale to Russian (`L === 'en' ? 'en-GB' : 'ru-RU'`) is not the
// same and stays, as does any other `=== 'ru'`; they are listed as notes. A helper whose name the
// file already uses for something else is not introduced there (the branch stays, with a note).
import { dirname, relative } from 'node:path'
import type * as TS from 'typescript'
import { applyEdits, type Edit, nameText, parse, ts } from './typescript.ts'

export interface IntlInput {
  path: string
  text: string
  // Absolute path of web/src/i18n/format.ts.
  formatFile: string
}

export interface IntlResult {
  text: string | undefined
  rewritten: string[]
  notes: string[]
}

const HELPERS = ['intlLocale', 'INTL_LOCALE', 'pluralCategory', 'localizeDecimal'] as const
type Helper = (typeof HELPERS)[number]

function str(n: TS.Node | undefined, value: string): boolean {
  return !!n && (ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n)) && n.text === value
}

function unparen(n: TS.Expression): TS.Expression {
  return ts.isParenthesizedExpression(n) ? unparen(n.expression) : n
}

// `L === 'ru'` → [L, true]; `L !== 'ru'` → [L, false]; also with 'ru' on the left.
function isRu(n: TS.Expression): [TS.Expression, boolean] | undefined {
  const e = unparen(n)
  if (!ts.isBinaryExpression(e)) return undefined
  const op = e.operatorToken.kind
  const eq = op === ts.SyntaxKind.EqualsEqualsEqualsToken
  if (!eq && op !== ts.SyntaxKind.ExclamationEqualsEqualsToken) return undefined
  if (str(e.right, 'ru')) return [e.left, eq]
  if (str(e.left, 'ru')) return [e.right, eq]
  return undefined
}

// The locale expression of `L === 'ru' ? 'ru-RU' : 'en-GB'` (or its negation).
function intlBranch(n: TS.Node): TS.Expression | undefined {
  if (!ts.isConditionalExpression(n)) return undefined
  const c = isRu(n.condition)
  if (!c) return undefined
  const [ruSide, otherSide] = c[1] ? [n.whenTrue, n.whenFalse] : [n.whenFalse, n.whenTrue]
  return str(unparen(ruSide), 'ru-RU') && str(unparen(otherSide), 'en-GB') ? c[0] : undefined
}

// `x.replace('.', ',')` → x. Not `x?.replace(…)`: localizeDecimal takes a string, and
// undefined there would throw where the branch answered undefined.
function commaOf(n: TS.Expression): TS.Expression | undefined {
  const e = unparen(n)
  if (!ts.isCallExpression(e) || e.arguments.length !== 2 || ts.isOptionalChain(e)) return undefined
  if (!ts.isPropertyAccessExpression(e.expression) || e.expression.name.text !== 'replace')
    return undefined
  return str(e.arguments[0], '.') && str(e.arguments[1], ',') ? e.expression.expression : undefined
}

function decimalBranch(n: TS.Node): [TS.Expression, TS.Expression] | undefined {
  if (!ts.isConditionalExpression(n)) return undefined
  const c = isRu(n.condition)
  if (!c) return undefined
  const [ruSide, otherSide] = c[1] ? [n.whenTrue, n.whenFalse] : [n.whenFalse, n.whenTrue]
  const value = commaOf(ruSide)
  if (!value || value.getText() !== unparen(otherSide).getText()) return undefined
  return [value, c[0]]
}

function isIntlMap(n: TS.Node): boolean {
  if (!ts.isObjectLiteralExpression(n) || n.properties.length !== 2) return false
  const got = new Map<string, TS.Expression>()
  for (const p of n.properties) {
    if (!ts.isPropertyAssignment(p)) return false
    const k = nameText(p.name)
    if (k === undefined) return false
    got.set(k, p.initializer)
  }
  return str(got.get('ru'), 'ru-RU') && str(got.get('en'), 'en-GB')
}

// Every identifier the file declares or imports: a helper of the same name is not added.
function boundNames(sf: TS.SourceFile, formatSpec: string): Set<string> {
  const out = new Set<string>()
  const visit = (n: TS.Node) => {
    if (
      (ts.isFunctionDeclaration(n) ||
        ts.isVariableDeclaration(n) ||
        ts.isParameter(n) ||
        ts.isClassDeclaration(n) ||
        ts.isImportSpecifier(n) ||
        ts.isNamespaceImport(n) ||
        ts.isImportClause(n) ||
        ts.isBindingElement(n)) &&
      n.name &&
      ts.isIdentifier(n.name)
    ) {
      const fromFormat =
        ts.isImportSpecifier(n) &&
        ts.isStringLiteral(n.parent.parent.parent.moduleSpecifier) &&
        n.parent.parent.parent.moduleSpecifier.text === formatSpec
      if (!fromFormat) out.add(n.name.text)
    }
    ts.forEachChild(n, visit)
  }
  visit(sf)
  return out
}

export function rewriteIntl(input: IntlInput): IntlResult {
  const { path, text } = input
  const result: IntlResult = { text: undefined, rewritten: [], notes: [] }
  if (!/(['"]ru-RU['"]|===?\s*['"]ru['"]|['"]ru['"]\s*!==?)/.test(text)) return result
  const sf = parse(path, text)
  let spec = relative(dirname(path), input.formatFile).split('\\').join('/')
  if (!spec.startsWith('.')) spec = `./${spec}`
  const taken = boundNames(sf, spec)
  const used = new Set<Helper>()
  const edits: Edit[] = []
  const line = (n: TS.Node) => sf.getLineAndCharacterOfPosition(n.getStart()).line + 1
  const where = (n: TS.Node) => `${path.split('/').slice(-2).join('/')}:${line(n)}`
  const can = (h: Helper, n: TS.Node) => {
    if (!taken.has(h)) return true
    result.notes.push(`${where(n)}: left alone, the file has its own ${h}`)
    return false
  }

  const visit = (n: TS.Node): void => {
    // new Intl.PluralRules(<branch>).select(x)
    if (
      ts.isCallExpression(n) &&
      ts.isPropertyAccessExpression(n.expression) &&
      n.expression.name.text === 'select' &&
      n.arguments.length === 1
    ) {
      const ctor = unparen(n.expression.expression)
      if (
        ts.isNewExpression(ctor) &&
        ctor.expression.getText() === 'Intl.PluralRules' &&
        ctor.arguments?.length === 1
      ) {
        const arg = ctor.arguments[0]
        const loc = arg && intlBranch(unparen(arg))
        const count = n.arguments[0]
        if (loc && count && can('pluralCategory', n)) {
          edits.push({
            start: n.getStart(),
            end: n.getEnd(),
            text: `pluralCategory(${loc.getText()}, ${count.getText()})`,
          })
          used.add('pluralCategory')
          result.rewritten.push(`${where(n)}: pluralCategory`)
          return
        }
      }
    }
    const loc = intlBranch(n)
    if (loc) {
      if (can('intlLocale', n)) {
        edits.push({ start: n.getStart(), end: n.getEnd(), text: `intlLocale(${loc.getText()})` })
        used.add('intlLocale')
        result.rewritten.push(`${where(n)}: intlLocale`)
      }
      return
    }
    const dec = decimalBranch(n)
    if (dec) {
      if (can('localizeDecimal', n)) {
        edits.push({
          start: n.getStart(),
          end: n.getEnd(),
          text: `localizeDecimal(${dec[0].getText()}, ${dec[1].getText()})`,
        })
        used.add('localizeDecimal')
        result.rewritten.push(`${where(n)}: localizeDecimal`)
      }
      return
    }
    if (isIntlMap(n)) {
      // `{ … } as const` loses the `as const` with it: INTL_LOCALE is a value, not a literal.
      const target =
        ts.isAsExpression(n.parent) && n.parent.type.getText() === 'const' ? n.parent : n
      if (can('INTL_LOCALE', n)) {
        edits.push({ start: target.getStart(), end: target.getEnd(), text: 'INTL_LOCALE' })
        used.add('INTL_LOCALE')
        result.rewritten.push(`${where(n)}: INTL_LOCALE`)
      }
      return
    }
    if (ts.isBinaryExpression(n) && isRu(n)) result.notes.push(`${where(n)}: ${n.getText()} stays`)
    ts.forEachChild(n, visit)
  }
  visit(sf)
  if (edits.length === 0) return result

  // The helpers into the file's import from format.ts, or a new import.
  const names = [...used].sort()
  const existing = sf.statements.find(
    (st): st is TS.ImportDeclaration =>
      ts.isImportDeclaration(st) &&
      ts.isStringLiteral(st.moduleSpecifier) &&
      st.moduleSpecifier.text === spec &&
      !st.importClause?.isTypeOnly &&
      !!st.importClause?.namedBindings &&
      ts.isNamedImports(st.importClause.namedBindings),
  )
  if (
    existing?.importClause?.namedBindings &&
    ts.isNamedImports(existing.importClause.namedBindings)
  ) {
    const nb = existing.importClause.namedBindings
    const have = new Set(nb.elements.map((e) => e.name.text))
    const add = names.filter((h) => !have.has(h))
    if (add.length > 0) {
      const all = [...nb.elements.map((e) => e.getText()), ...add]
      edits.push({ start: nb.getStart(), end: nb.getEnd(), text: `{ ${all.join(', ')} }` })
    }
  } else {
    const lastImport = [...sf.statements].reverse().find((st) => ts.isImportDeclaration(st))
    const at = lastImport ? lastImport.getEnd() : 0
    edits.push({
      start: at,
      end: at,
      text: `${at === 0 ? '' : '\n'}import { ${names.join(', ')} } from '${spec}'${at === 0 ? '\n' : ''}`,
    })
  }
  result.text = applyEdits(text, edits)
  return result
}
