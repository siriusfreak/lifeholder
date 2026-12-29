import type { ReactNode } from 'react'
import { hubLabel } from '../../app/hubs.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { PageHeader } from '../../ui/PageHeader.tsx'
import s from './PapersHeader.module.css'

export const messages = defineMessages({
  en: { lead: 'Documents, personal papers, tasks with deadlines and taxes in one place.' },
  lazy: import.meta.glob('./PapersHeader.[a-z][a-z].ts', { import: 'default' }),
})

// The head of the «Бумаги и дела» pages (papers/documents-list.html .page-head): the hub's name
// and its lead, the page's own actions at the right; the tabs below are the shell's.
export function PapersHeader({ children }: { children?: ReactNode }) {
  const t = useT(messages)
  const { locale } = useLocale()
  return (
    <div className={s.head}>
      <PageHeader title={hubLabel('papers', locale)}>
        {children && <div className={s.actions}>{children}</div>}
      </PageHeader>
      <p className={s.lead}>{t('lead')}</p>
    </div>
  )
}
