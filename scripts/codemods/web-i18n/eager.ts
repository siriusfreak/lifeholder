// Which entries of a dictionary stay in the main bundle in every locale (ADR 0009 §4: "only
// navigation and tab labels are eager"):
//
//   - every entry of a dictionary of the shell: web/src/app, web/src/i18n and web/src/ui (the kit),
//     except the document viewer, which only pages open;
//   - of a manifest's dictionary (`messages:` in web/src/{modules,plugins,packs}/<m>/index.ts), the
//     keys its manifest names: every string literal of index.ts and of the files of the module it imports
//     (kinds.ts and the like: navigation and tab labels, decision kind titles and field labels),
//     which the shell renders before the module's page has loaded.
//
// Everything else loads with the page that uses it.
import { readFileSync } from 'node:fs'
import { dirname, resolve, sep } from 'node:path'
import type * as TS from 'typescript'
import type { EagerKeys } from './split.ts'
import { nameText, parse, ts } from './typescript.ts'

export interface EagerPlan {
  // The eager keys of the dictionary `name` declared in the file at path.
  keys(path: string, name: string): EagerKeys
  notes: string[]
}

const SHELL_DIRS = ['app', 'i18n', 'ui']
const LAZY_DIRS = [`ui${sep}viewer`]

function under(path: string, dir: string): boolean {
  return path === dir || path.startsWith(dir + sep)
}

function resolveImport(from: string, spec: string): string {
  return resolve(dirname(from), spec)
}

function literals(node: TS.Node, out: Set<string>) {
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) out.add(node.text)
  ts.forEachChild(node, (n) => literals(n, out))
}

// The manifest's `messages:` dictionary: the file it is imported from and its exported name.
function manifestDictionary(path: string, sf: TS.SourceFile) {
  let local: string | undefined
  const find = (n: TS.Node) => {
    const call = n.parent?.parent
    const inManifest =
      call !== undefined &&
      ts.isCallExpression(call) &&
      ts.isIdentifier(call.expression) &&
      call.expression.text === 'defineModule'
    if (inManifest && ts.isShorthandPropertyAssignment(n) && n.name.text === 'messages')
      local = n.name.text
    else if (
      inManifest &&
      ts.isPropertyAssignment(n) &&
      nameText(n.name) === 'messages' &&
      ts.isIdentifier(n.initializer)
    )
      local = n.initializer.text
    ts.forEachChild(n, find)
  }
  find(sf)
  if (!local) return undefined
  for (const st of sf.statements) {
    if (!ts.isImportDeclaration(st) || !ts.isStringLiteral(st.moduleSpecifier)) continue
    const named = st.importClause?.namedBindings
    if (!named || !ts.isNamedImports(named)) continue
    for (const el of named.elements) {
      if (el.name.text === local)
        return {
          file: resolveImport(path, st.moduleSpecifier.text),
          name: (el.propertyName ?? el.name).text,
        }
    }
  }
  return undefined
}

// planEager reads the given manifests (web/src/{modules,plugins,packs}/*/index.ts).
export function planEager(src: string, manifests: readonly string[]): EagerPlan {
  const notes: string[] = []
  const byDictionary = new Map<string, Set<string>>()
  for (const manifest of manifests) {
    const sf = parse(manifest, readFileSync(manifest, 'utf8'))
    const dict = manifestDictionary(manifest, sf)
    if (!dict) {
      notes.push(`${manifest}: no \`messages:\` dictionary found, its labels stay lazy`)
      continue
    }
    const keys = new Set<string>()
    literals(sf, keys)
    const moduleDir = dirname(manifest)
    for (const st of sf.statements) {
      if (!ts.isImportDeclaration(st) || !ts.isStringLiteral(st.moduleSpecifier)) continue
      if (st.importClause?.isTypeOnly) continue
      const file = resolveImport(manifest, st.moduleSpecifier.text)
      if (!st.moduleSpecifier.text.startsWith('.') || !under(file, moduleDir)) continue
      if (file === dict.file || !/\.tsx?$/.test(file)) continue
      try {
        literals(parse(file, readFileSync(file, 'utf8')), keys)
      } catch {
        notes.push(`${manifest}: cannot read ${file}`)
      }
    }
    // A label key the manifest computes cannot be found here: it would read English until the
    // page's texts load.
    const computed = (n: TS.Node) => {
      if (
        ts.isPropertyAssignment(n) &&
        /^(navLabelKey|labelKey|titleKey)$/.test(nameText(n.name) ?? '') &&
        !ts.isStringLiteral(n.initializer) &&
        !ts.isNoSubstitutionTemplateLiteral(n.initializer)
      )
        notes.push(`${manifest}: ${n.getText()} is not a literal, that label stays lazy`)
      ts.forEachChild(n, computed)
    }
    computed(sf)
    const id = `${dict.file}#${dict.name}`
    const set = byDictionary.get(id) ?? new Set<string>()
    for (const k of keys) set.add(k)
    byDictionary.set(id, set)
  }
  const shell = SHELL_DIRS.map((d) => resolve(src, d))
  const lazy = LAZY_DIRS.map((d) => resolve(src, d))
  const none: ReadonlySet<string> = new Set()
  return {
    notes,
    keys(path, name) {
      const file = path.replace(/\.tsx?$/, '')
      for (const ext of ['.ts', '.tsx']) {
        const set = byDictionary.get(`${file}${ext}#${name}`)
        if (set) return set
      }
      if (lazy.some((d) => under(path, d))) return none
      if (shell.some((d) => under(path, d))) return 'all'
      return none
    },
  }
}
