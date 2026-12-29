// The kit's record lists as a test sees them (ui/kit/RecordTracker.tsx): a row's title cell is
// the button that opens its record.
export function openButton(row: HTMLElement): HTMLElement {
  const b = row.querySelector<HTMLElement>('button[data-record-open]')
  if (!b) throw new Error('no open button in the row')
  return b
}
