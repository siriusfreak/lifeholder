// «＋ Добавить» (shell/shell-home.html, the ＋ menu; the phone's «＋» sheet): the quick captures
// of every page, in the order of the mockup. An item with sheet opens that module sheet over the
// current page (?add=cash, ModuleSheet.tsx); the others are pages that read their parameters
// (CapturePage ?camera=1 opens the camera).
export const QUICK_ADD = [
  { id: 'cash', icon: 'cash', href: '', sheet: 'cash' },
  { id: 'receipt', icon: 'camera', href: '/inbox/capture?camera=1', sheet: '' },
  { id: 'document', icon: 'upload', href: '/inbox/capture', sheet: '' },
  { id: 'task', icon: 'task', href: '/papers/tasks', sheet: '' },
] as const

// The link of an item from the current address.
export function quickAddHref(
  item: (typeof QUICK_ADD)[number],
  pathname: string,
  search: string,
): string {
  if (!item.sheet) return item.href
  const next = new URLSearchParams(search)
  next.set('add', item.sheet)
  return `${pathname}?${next}`
}
