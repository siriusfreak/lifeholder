import { PlanLead, paramList, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { messages } from '../i18n.ts'
import { isPlanType } from '../kinds.ts'

// documents.meta's lead: per document, its new name (the agent's text, shown whole and plain), its
// type in the list's words and the cases it goes into or out of. Documents and cases are named by
// the server's diff (the records as the reader sees them); one the diff does not name — the
// spouse's card shows only the shared rows — is named generically.
export function MetaLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const label = (entity: string, id: string) =>
    d.diff.find((r) => r.entity === entity && r.id === id && r.label !== '')?.label
  const items = paramList(d.params?.changes).map((c) => {
    const id = paramStr(c.document_id)
    const parts: string[] = []
    const title = paramStr(c.title)
    if (title) parts.push(t('decision.meta.lead.title', { title }))
    const type = paramStr(c.type)
    if (type)
      parts.push(
        t('decision.meta.lead.type', {
          type: t(isPlanType(type) ? `type.${type}` : 'type.unknown'),
        }),
      )
    const cases = (key: 'link_cases' | 'unlink_cases') =>
      (Array.isArray(c[key]) ? (c[key] as unknown[]) : [])
        .filter((x): x is string => typeof x === 'string')
        .map((x) => label('case', x) ?? t('decision.meta.lead.aCase'))
    const into = cases('link_cases')
    if (into.length > 0) parts.push(t('decision.meta.lead.into', { cases: into.join(', ') }))
    const outOf = cases('unlink_cases')
    if (outOf.length > 0) parts.push(t('decision.meta.lead.outOf', { cases: outOf.join(', ') }))
    return `${label('document', id) ?? t('decision.meta.lead.aDocument')}: ${parts.join(' · ')}`
  })
  return (
    <PlanLead label={t('decision.meta.lead.label')} items={items} testId="document-meta-lead" />
  )
}
