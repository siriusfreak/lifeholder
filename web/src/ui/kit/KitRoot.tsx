import { lazy, type ReactNode, Suspense } from 'react'
import { RouterProvider } from 'react-aria-components'
import { useHref, useNavigate } from 'react-router'

// The toast region is React Aria's Toast, Button and focus code, needed only once something
// toasts: it loads as its own chunk beside the first page instead of sitting in the main bundle
// every first load parses.
const ToastRegion = lazy(() => import('./Toast.tsx').then((m) => ({ default: m.ToastRegion })))

// linkKind sorts a kit link's target: an app path ("/money", "?tab=x", "rules") goes to the
// router; an http(s):, mailto: or webcal: URL (or a protocol-relative one) to the browser; any
// other scheme (javascript:, data:, vbscript:, …) goes nowhere: a link built from record content
// must not run script or load a document.
export type LinkKind = 'app' | 'external' | 'blocked'

const EXTERNAL = /^(https?|mailto|webcal):/i

export function linkKind(href: string): LinkKind {
  // Browsers drop leading spaces and control characters, and tabs and newlines anywhere, before
  // reading the scheme ("java\tscript:" is javascript:).
  let h = ''
  for (const ch of href) {
    const c = ch.charCodeAt(0)
    if (c === 9 || c === 10 || c === 13 || (h === '' && c <= 32)) continue
    h += ch
  }
  if (h.startsWith('//')) return 'external'
  if (!/^[a-z][a-z0-9+.-]*:/i.test(h)) return 'app'
  return EXTERNAL.test(h) ? 'external' : 'blocked'
}

// appPath tells an app path from a URL the browser opens (or one that goes nowhere).
export function appPath(href: string): boolean {
  return linkKind(href) === 'app'
}

// useKitHref is react-router's useHref for app paths; an allowed external URL stays as written; a
// blocked one becomes "#".
function useKitHref(to: string): string {
  const kind = linkKind(to)
  const href = useHref(kind === 'app' ? to : '.')
  return kind === 'app' ? href : kind === 'external' ? to : '#'
}

// Mounted once inside the router (AppShell): kit links (ButtonLink, MenuItem href) navigate with
// react-router instead of reloading the page, and the toast region is on screen. A link to an
// allowed scheme (a webcal:// feed, an https:// page, mailto:) is left to the browser; any other
// scheme navigates nowhere.
export function KitRoot({ children }: { children: ReactNode }) {
  const navigate = useNavigate()
  return (
    <RouterProvider
      navigate={(to) => {
        const kind = linkKind(to)
        if (kind === 'app') navigate(to)
        else if (kind === 'external') window.location.assign(to)
      }}
      useHref={useKitHref}
    >
      {children}
      <Suspense fallback={null}>
        <ToastRegion />
      </Suspense>
    </RouterProvider>
  )
}
