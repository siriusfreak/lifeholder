import type { ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { links } from '../../app/links.ts'

// Navigation state of the /papers/documents/:id viewer: fromList when it was opened from the documents
// list, returnTo when it was opened from elsewhere (mail, tax, search) so «Назад» and Esc lead
// back there instead of to the list.
export interface DocNavState {
  fromList?: boolean
  returnTo?: string
}

export function documentPath(id: string): string {
  return links.document(id)
}

// returnTo of the current page; a document page passes on what it was given.
function useReturnTo(): string {
  const loc = useLocation()
  const st = loc.state as DocNavState | null
  if (loc.pathname.startsWith('/papers/documents/') && st?.returnTo) return st.returnTo
  return loc.pathname + loc.search + loc.hash
}

export function useDocState(): DocNavState {
  return { returnTo: useReturnTo() }
}

// A link to the viewer that keeps the way back to the page it is on.
export function DocLink({
  id,
  children,
  className,
  title,
  testId,
}: {
  id: string
  children: ReactNode
  className?: string | undefined
  title?: string | undefined
  testId?: string | undefined
}) {
  const state = useDocState()
  return (
    <Link
      to={documentPath(id)}
      state={state}
      className={className}
      title={title}
      data-testid={testId}
    >
      {children}
    </Link>
  )
}
