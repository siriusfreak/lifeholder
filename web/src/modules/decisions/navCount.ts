import { useHomeQueue } from './useHomeQueue.ts'

// The badge of «Главная» (sidebar, hub tab and the phone bar): every row of Home's queue — the
// plans waiting for the caller's decision and what people have to do — under the header's scope,
// so it is the number the page's heading shows and the rows the list shows.
export function useDecisionsCount(): number | undefined {
  return useHomeQueue().total
}
