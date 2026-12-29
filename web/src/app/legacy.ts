// Where the pages of the old sidebar (one item per module, up to stage 2 of the redesign) live
// now that the modules sit in seven hubs (PLAN §2.2). Each old path prefix maps to its new one:
// the rest of the path, the query and the hash are kept, so bookmarks, links in mail and
// notifications, server-built record URLs (Ref.url: /tasks?task=…, /documents/<id>) and the old
// «Избранное» keep working. The list is history: entries are only ever added, never removed
// before the old URLs have been dead for a year (ARCH-V2 §5.5).
export const LEGACY_PREFIXES: readonly (readonly [from: string, to: string])[] = [
  ['/today', '/'],
  // «Состояние» of stage 2's first shell: its cards are on Home now.
  ['/status', '/'],
  ['/review', '/money/analysis'],
  ['/fees', '/money/analysis/fees'],
  ['/prices', '/money/analysis/prices'],
  ['/cash', '/money/cash'],
  ['/money/forecast', '/plan/forecast'],
  ['/budget', '/plan/budget'],
  ['/networth', '/plan/networth'],
  ['/invest', '/plan/invest'],
  ['/pension', '/plan/pension'],
  ['/settle', '/plan/settle'],
  ['/subscriptions', '/obligations/subscriptions'],
  ['/subscriptions/contracts', '/obligations/contracts'],
  // «Договоры» was a sub-page of «Подписки» in stage 2's hub; it is a tab of its own (PLAN §2.2).
  ['/obligations/subscriptions/contracts', '/obligations/contracts'],
  ['/rent', '/obligations/rent'],
  ['/utilities', '/obligations/utilities'],
  ['/inventory', '/obligations/inventory'],
  ['/warranty', '/obligations/warranty'],
  ['/receivables', '/obligations/receivables'],
  ['/dunning', '/obligations/dunning'],
  ['/documents', '/papers/documents'],
  ['/share', '/papers/documents/links'],
  // «Поделиться» was a section of «Документы» up to stage 6; its links are a subpage now.
  ['/papers/share', '/papers/documents/links'],
  ['/permits', '/papers/permits'],
  ['/tasks', '/papers/tasks'],
  // «Задачи», «Сроки» and «Дела» are one tab since stage 6, «Дела и сроки» (?task= and ?case= of
  // the old pages open the record there).
  ['/deadlines', '/papers/tasks'],
  ['/cases', '/papers/tasks'],
  ['/papers/deadlines', '/papers/tasks'],
  ['/papers/cases', '/papers/tasks'],
  ['/tax', '/papers/tax'],
  ['/emergency', '/papers/emergency'],
  ['/health', '/papers/health'],
  ['/capture', '/inbox/capture'],
  ['/chat', '/assistant'],
  ['/settings', '/system/settings'],
  ['/health-sources', '/system/sources'],
  ['/pipelines', '/system/automation'],
  ['/llm-log', '/system/llm-log'],
  ['/export', '/system/export'],
  ['/retention', '/system/retention'],
  // Stage 8, «Система»: the module ids people typed, the tokens that left Settings for
  // «Система → Агенты», «Экспорт и хранение» as one tab, and Settings' sections as paths (the
  // settings page turns /system/settings/<section> into ?section=<section>).
  ['/syshealth', '/system/sources'],
  ['/system/syshealth', '/system/sources'],
  ['/system/health', '/system/sources'],
  ['/llmlog', '/system/llm-log'],
  ['/system/llmlog', '/system/llm-log'],
  ['/system/pipelines', '/system/automation'],
  ['/automation', '/system/automation'],
  ['/system/data', '/system/export'],
  ['/mcp-tokens', '/system/agents'],
  ['/system/mcp', '/system/agents'],
  ['/settings/mcp', '/system/agents'],
  ['/system/settings/mcp', '/system/agents'],
  ['/system/settings/redaction', '/system/llm-log'],
  ['/system/settings/sources', '/system/sources'],
]

function owns(prefix: string, pathname: string): boolean {
  return pathname === prefix || pathname.startsWith(`${prefix}/`)
}

// The new pathname of an old one, null when the path did not move. The longest old prefix wins
// (/money/forecast before /money, /health-sources is not /health).
export function legacyPathname(pathname: string): string | null {
  let best: readonly [string, string] | undefined
  for (const entry of LEGACY_PREFIXES) {
    if (owns(entry[0], pathname) && (!best || entry[0].length > best[0].length)) best = entry
  }
  if (!best) return null
  const rest = pathname.slice(best[0].length)
  if (best[1] === '/') return rest === '' ? '/' : rest
  return best[1] + rest
}

// A URL with an old path (a server-built Ref.url) moved to its page today; other URLs unchanged.
export function currentUrl(url: string): string {
  const cut = url.search(/[?#]/)
  const pathname = cut < 0 ? url : url.slice(0, cut)
  const moved = legacyPathname(pathname)
  return moved === null ? url : moved + (cut < 0 ? '' : url.slice(cut))
}
