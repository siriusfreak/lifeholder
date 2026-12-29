import type { ReactNode } from 'react'
import { PageHeader } from '../../ui/PageHeader.tsx'
import s from './DataHeader.module.css'

// The head of the two sections of «Система → Экспорт и хранение» (export and retention): the
// section's title with its actions at the right and a lead under it, like the other hub pages
// (ds.css .page-head .page-lead), so both read as one family.
export function DataHeader({
  title,
  lead,
  children,
}: {
  title: string
  lead: string
  children?: ReactNode
}) {
  return (
    <div className={s.head}>
      <PageHeader title={title}>
        {children && <div className={s.actions}>{children}</div>}
      </PageHeader>
      <p className={s.lead}>{lead}</p>
    </div>
  )
}
