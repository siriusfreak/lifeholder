import {
  AccessAction,
  BundleStatus,
  Lang,
  Purpose,
  type SummaryKind,
} from '../../gen/lifeholder/share/v1/share_pb.ts'

// lifeholder.share.v1 in the words of the pages: the enums by the names the messages use.

export const PURPOSES = [
  Purpose.FLAT_APPLICATION,
  Purpose.TAX_ADVISOR,
  Purpose.INSURANCE,
  Purpose.AUTHORITY,
  Purpose.OTHER,
] as const

export type PurposeName = 'flat_application' | 'tax_advisor' | 'insurance' | 'authority' | 'other'

export function purposeName(p: Purpose): PurposeName {
  switch (p) {
    case Purpose.FLAT_APPLICATION:
      return 'flat_application'
    case Purpose.TAX_ADVISOR:
      return 'tax_advisor'
    case Purpose.INSURANCE:
      return 'insurance'
    case Purpose.AUTHORITY:
      return 'authority'
    default:
      return 'other'
  }
}

export const LANGS: readonly { id: Lang; label: string }[] = [
  { id: Lang.DE, label: 'Deutsch' },
  { id: Lang.EN, label: 'English' },
  { id: Lang.RU, label: 'Русский' },
]

export const DAY_CHOICES: readonly number[] = [1, 3, 7, 14, 30, 60, 90]
export const DEFAULT_DAYS = 14

export type StatusName = 'active' | 'expired' | 'revoked' | 'locked'

export function statusName(s: BundleStatus): StatusName {
  switch (s) {
    case BundleStatus.EXPIRED:
      return 'expired'
    case BundleStatus.REVOKED:
      return 'revoked'
    case BundleStatus.LOCKED:
      return 'locked'
    default:
      return 'active'
  }
}

export type ActionName = 'view' | 'download' | 'download_all' | 'pin_failed' | 'locked' | 'refused'

export function actionName(a: AccessAction): ActionName {
  switch (a) {
    case AccessAction.DOWNLOAD:
      return 'download'
    case AccessAction.DOWNLOAD_ALL:
      return 'download_all'
    case AccessAction.PIN_FAILED:
      return 'pin_failed'
    case AccessAction.LOCKED:
      return 'locked'
    case AccessAction.REFUSED:
      return 'refused'
    default:
      return 'view'
  }
}

export const summaryId = (s: { kind: SummaryKind; key: string }) => `${s.kind}:${s.key}`

// The document types the candidates' filter offers.
export const DOC_TYPES = [
  'payslip',
  'tax_notice',
  'contract',
  'insurance',
  'bank_letter',
  'invoice',
  'receipt',
  'other',
] as const
export type DocType = (typeof DOC_TYPES)[number]

export function isDocType(v: string | undefined): v is DocType {
  return (DOC_TYPES as readonly string[]).includes(v ?? '')
}

// A document picked for a link before the candidates load (from the list's selection or a
// document's page): enough to show it and to know whether it needs the mail consent.
export interface PickedDoc {
  id: string
  title: string
  // From the caller's own mail: goes out only with its own consent.
  fromMail: boolean
  // From the spouse's mail: never goes out (the server refuses it too).
  foreign: boolean
}
