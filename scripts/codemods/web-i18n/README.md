# web-i18n: the web dictionaries codemod (sweep S3)

Moves the web's dictionaries from the `{ru, en}` shape to the per-locale shape of ADR 0009 §4
(`web/src/i18n/messages.ts`), and the binary locale branches to `web/src/i18n/format.ts`.

```bash
node scripts/codemods/web-i18n/main.ts            # what it would change (writes nothing)
node scripts/codemods/web-i18n/main.ts --write    # change it, then biome check --write the files
node scripts/codemods/web-i18n/main.ts --check    # exit 1 while anything is left to change
```

Options: `--only split` or `--only intl`, `--no-format` (skip biome), and file or directory
arguments to narrow it (default: `web/src` without tests, stories, `src/test` and generated
code). It reads TypeScript from `web/node_modules` and runs `web/node_modules/.bin/biome`, so
`web/node_modules` must be installed; it needs Node 26 (type stripping), nothing else.

## What it changes

**split** — a dictionary

```ts
export const messages = defineMessages({ ru: { … }, en: { … } })
```

becomes its English reference plus Russian locale files next to it:

```ts
export const messages = defineMessages({
  en: { … },                                   // unchanged, byte for byte
  // Navigation and tab labels, in the main bundle in every locale; the rest loads on use.
  eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
  lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})
```

`i18n.ru.ts` (and `i18n.nav.ru.ts`) hold the Russian entries with their comments, as
`export default { … } satisfies LocaleMessages<typeof messages>`. A new locale is new files
beside them (`i18n.de.ts`, `i18n.nav.de.ts`); no dictionary changes.

Which entries are eager (ADR 0009 §4: only navigation and tab labels):

- every entry of a dictionary under `web/src/app`, `web/src/i18n` and `web/src/ui` (the shell and
  the kit) except `web/src/ui/viewer`: one eager file, no lazy one;
- of a manifest's dictionary (`messages` in `web/src/{modules,plugins,packs}/<m>/index.ts`), the keys
  that appear as string literals in `index.ts` and in the module's own files it imports
  (`kinds.ts`: decision titles and field labels): the labels the shell renders before the page
  has loaded. A label key the manifest computes is noted (it would read English until the page's
  texts arrive);
- nothing else: the rest of a dictionary loads with the first page that renders it.

A file with several dictionaries names the files after each: `systemI18n.kindNames.ru.ts`. A
dictionary that was not exported is exported (its locale files name its type).

It also adds `import '../i18n/testing.ts'` to `web/src/test/setup.ts` once a lazy locale file
exists: in the unit tests a dictionary's lazy locale files are read as it registers (Node's loader,
synchronously, also for a page a test imports on the way), so the tests keep rendering Russian at
once (the ~3,700 Russian assertions) and need no change.

**intl** — each rewrite gives the old answer for every string the branch could see:

| Before                                                                 | After                   |
| ---------------------------------------------------------------------- | ----------------------- |
| `L === 'ru' ? 'ru-RU' : 'en-GB'` (or `L !== 'ru' ? 'en-GB' : 'ru-RU'`) | `intlLocale(L)`         |
| `{ ru: 'ru-RU', en: 'en-GB' }` (with or without `as const`)            | `INTL_LOCALE`           |
| `new Intl.PluralRules(<either>).select(n)`                             | `pluralCategory(L, n)`  |
| `L === 'ru' ? x.replace('.', ',') : x`                                 | `localizeDecimal(x, L)` |

The helpers are imported from `web/src/i18n/format.ts` (merged into an existing import).

## Safety

- It changes only what it fully understands. A dictionary is converted when it is a top-level
  `const` initialised by `defineMessages` imported from `web/src/i18n/messages.ts`, whose one
  argument has exactly `ru` and `en`, both object literals of `key: 'text'` entries with the same
  keys. Anything else (a spread, a computed text, a call inside an expression, `let`) is left
  alone and listed as a note.
- Comments go with their entries into the locale files (a comment on an entry's line, also a
  block comment that goes on over several lines, stays with that entry). A comment of the
  argument that no new text carries (above `ru`, on the line of `ru`'s brace, after the last
  property) is listed as a note, so the reader of the sweep can move it by hand.
- A branch that answers differently for a third locale (`L === 'en' ? 'en-GB' : 'ru-RU'`), any
  other `=== 'ru'`, an optional `x?.replace('.', ',')` (`localizeDecimal` takes a string), and a
  helper whose name the file already uses are left alone and listed.
- A locale file that would overwrite an existing file leaves the whole dictionary alone.
- It is idempotent: a dictionary in the per-locale shape and code without branches are not
  touched, so a second run (or `--check` after a run) finds nothing.
- Files are formatted and import-sorted by `biome check --write --linter-enabled=false` (no lint
  fix touches code the sweep did not) and then checked with `biome check`; a file biome still
  rejects fails the run.

## Running it as sweep S3

After every wave-3 merge, on a clean tree:

```bash
node scripts/codemods/web-i18n/main.ts            # read the notes
node scripts/codemods/web-i18n/main.ts --write
node scripts/codemods/web-i18n/main.ts --check    # nothing left
cd web && npm run typecheck && npx vitest run --project unit && npm run build && npx biome ci .
```

then the en and ru e2e specs. One mechanical commit.

## Tests

`web/src/i18n/codemod.test.ts` (part of the web unit tests) runs the transforms on fixtures; the
codemod type-checks with `web/node_modules/.bin/tsc -p scripts/codemods/web-i18n`.
