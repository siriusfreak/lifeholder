import type { ReactNode } from 'react'
import './PageHeader.css'

// Page title row from the artboards: h1 and optional page controls. Whose data the page shows
// (Мои / Общие / Все) is the shell header's, from the module manifest's scope mode.
export function PageHeader({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <header className="ui-page-header-header">
      <h1 className="ui-page-header-title" data-testid="page-title">
        {title}
      </h1>
      {children}
    </header>
  )
}
