import type { ReactNode } from 'react'
import { hubLabel } from '../../app/hubs.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { PageHeader } from '../../ui/PageHeader.tsx'
import s from './PlanHeader.module.css'

export const messages = defineMessages({
  en: { lead: 'The month’s budget, the balance ahead and the household’s net worth.' },
  lazy: import.meta.glob('./PlanHeader.[a-z][a-z].ts', { import: 'default' }),
})

// The head of every «План и капитал» page (money/budget.html .page-head): the hub's name and its
// lead, the page's own controls (the period, «＋») at the right; the tabs below are the shell's.
export function PlanHeader({ children }: { children?: ReactNode }) {
  const t = useT(messages)
  const { locale } = useLocale()
  return (
    <div className={s.head}>
      <PageHeader title={hubLabel('plan', locale)}>
        {children && <div className={s.actions}>{children}</div>}
      </PageHeader>
      <p className={s.lead}>{t('lead')}</p>
    </div>
  )
}
