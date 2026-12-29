import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  type Candidate,
  EmergencyService,
  type Field,
  FieldType,
  type Item,
  type Overview,
  Section,
  SectionSchema,
  type Settings,
} from '../../gen/lifeholder/emergency/v1/emergency_pb.ts'

// «Бумаги и дела → Notfallordner» on lifeholder.emergency.v1: the service, the sections in the
// binder's order and their short names (section.contacts), the binder's address.

export type { Candidate, Field, Item, Overview, Settings }
export { EmergencyService, FieldType, Section }

export const SECTIONS: readonly Section[] = [
  Section.CONTACTS,
  Section.ACCOUNTS,
  Section.BROKERS,
  Section.INSURANCE,
  Section.HEALTH,
  Section.PENSION,
  Section.INCOME,
  Section.HOUSING,
  Section.CONTRACTS,
  Section.SUBSCRIPTIONS,
  Section.CLAIMS,
  Section.DOCUMENTS,
  Section.OTHER,
]

export type SectionName =
  | 'contacts'
  | 'accounts'
  | 'brokers'
  | 'insurance'
  | 'health'
  | 'pension'
  | 'income'
  | 'housing'
  | 'contracts'
  | 'subscriptions'
  | 'claims'
  | 'documents'
  | 'other'

export const sectionName = (s: Section) => (enumName(SectionSchema, s) || 'other') as SectionName

// The fields a person may type on a manual entry (emergency.ManualFieldKeys).
export const MANUAL_FIELDS = [
  'phone',
  'email',
  'address',
  'website',
  'provider',
  'reference',
] as const

export type BinderLang = 'ru' | 'en' | 'de'
export type Whose = 'all' | 'mine' | 'partner'

// binderUrl is the same-origin link to the printable binder (GET /api/emergency/binder.html, a
// download that stays plain HTTP, ARCH-V2 §2.5), opened in a new tab or saved.
export function binderUrl(
  lang: BinderLang,
  whose: Whose,
  download: boolean,
  // Relative: the kit's links run their href through the router, which keeps a path as it is.
  base = '/api',
): string {
  const q = new URLSearchParams({ lang })
  if (whose !== 'all') q.set('whose', whose)
  if (download) q.set('download', 'true')
  return `${base}/emergency/binder.html?${q.toString()}`
}

export function useInvalidateEmergency(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(EmergencyService) }),
    [queryClient],
  )
}
