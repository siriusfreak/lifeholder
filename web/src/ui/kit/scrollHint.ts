import { type RefObject, useLayoutEffect } from 'react'

// useScrollHint marks a strip that scrolls sideways (tabs that do not fit) with data-more-start
// and data-more-end while there is more to scroll to on that side; the strip's CSS fades that edge,
// so a cut tab reads as «there is more», not as the end of the row. selector picks the strip inside
// the ref'd element (React Aria's TabList takes no ref). key re-arms it when the items change.
export function useScrollHint(
  ref: RefObject<HTMLElement | null>,
  selector?: string,
  key?: unknown,
) {
  // biome-ignore lint/correctness/useExhaustiveDependencies: key is the trigger.
  useLayoutEffect(() => {
    const host = ref.current
    const el = selector ? host?.querySelector<HTMLElement>(selector) : host
    if (!el) return
    const update = () => {
      const max = el.scrollWidth - el.clientWidth
      el.toggleAttribute('data-more-start', max > 1 && el.scrollLeft > 1)
      el.toggleAttribute('data-more-end', max > 1 && el.scrollLeft < max - 1)
    }
    update()
    el.addEventListener('scroll', update, { passive: true })
    let ro: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(update)
      ro.observe(el)
      for (const child of el.children) ro.observe(child)
    }
    return () => {
      el.removeEventListener('scroll', update)
      ro?.disconnect()
    }
  }, [ref, selector, key])
}
