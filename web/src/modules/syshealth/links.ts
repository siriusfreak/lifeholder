// Links into «Источники» for other pages: a Settings connection card or a stamp opens the one
// source it is about (the page highlights its row and opens its drawer). id is the source's short
// name: gmail, drive, calendar, bank, ibkr, dhl, embeddings, ecb, llm, jobs.
export const SOURCES_PATH = '/system/sources'

export function sourceLink(id: string): string {
  return `${SOURCES_PATH}?source=${encodeURIComponent(id)}`
}
