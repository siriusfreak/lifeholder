// «История» (ARCHITECTURE.md §9.55): the shared per-record drawer and the runs card. Modules hook the
// drawer into their detail views with one line (or the list into a RecordDrawer tab); nothing else of this folder is needed outside it.

export type { ValueLabel } from './format.ts'
export { HistoryButton } from './HistoryButton.tsx'
export { HistoryCard } from './HistoryCard.tsx'
export { HistoryDrawer, type HistoryDrawerProps, HistoryList } from './HistoryDrawer.tsx'
export type { HistoryTable } from './queries.ts'
