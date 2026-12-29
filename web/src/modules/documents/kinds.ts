import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { messages } from './i18n.ts'

type Key = keyof (typeof messages)['ru']

// The types a plan may set (view.ts has the list's, with «unknown»; this one stays out of it so the
// manifest, in the main bundle, does not pull in the generated documents service).
const PLAN_TYPES = [
  'receipt',
  'invoice',
  'contract',
  'bank_letter',
  'broker_statement',
  'payslip',
  'tax_notice',
  'insurance',
  'other',
] as const

type PlanType = (typeof PLAN_TYPES)[number]

export function isPlanType(v: string): v is PlanType {
  return (PLAN_TYPES as readonly string[]).includes(v)
}

// A document plan's values in the reader's words: a type as the list names it, a case entry as
// «в деле» / «не в деле».
function useDocumentsDecisionValue() {
  const t = useT(messages)
  return useCallback(
    (field: string, value: string): string | undefined => {
      if (field === 'type') return isPlanType(value) ? t(`type.${value}`) : t('type.unknown')
      if (field === 'document' && (value === 'in' || value === 'out'))
        return t(value === 'in' ? 'decision.meta.in' : 'decision.meta.out')
      return undefined
    },
    [t],
  )
}

// The documents module's plan kinds (internal/documents/tools_meta.go, duplex.go) and how a
// decision card renders them: the title, the diff's fields and values in the reader's words, and
// for documents.meta the lead (each document's new name, type and cases).
export const DOCUMENTS_DECISION_KINDS = {
  'documents.duplex_merge': { titleKey: 'decision.duplexMerge', icon: 'split' },
  'documents.meta': {
    titleKey: 'decision.meta',
    icon: 'doc',
    fields: {
      title: 'decision.meta.field.title',
      type: 'decision.meta.field.type',
      document: 'decision.meta.field.case',
    },
    useValue: useDocumentsDecisionValue,
    lead: () => import('./decisions/MetaLead.tsx').then((m) => ({ default: m.MetaLead })),
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The kinds «Документы» lists as the agent's plans for its documents.
export const DOCUMENTS_PLAN_KINDS: readonly string[] = Object.keys(DOCUMENTS_DECISION_KINDS)
