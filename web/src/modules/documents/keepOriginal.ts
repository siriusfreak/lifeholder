import { KeepOriginal } from '../../gen/lifeholder/documents/v1/documents_pb.ts'

// Which papers must be kept as originals (§9.44): the kinds the server names and the law behind
// each, for the version panel's hint.
export type KeepName =
  | 'testament'
  | 'will_notarial'
  | 'residence'
  | 'civil_status'
  | 'pension'
  | 'signed_contract'

export function keepName(k: KeepOriginal | undefined): KeepName | null {
  switch (k) {
    case KeepOriginal.TESTAMENT:
      return 'testament'
    case KeepOriginal.WILL_NOTARIAL:
      return 'will_notarial'
    case KeepOriginal.RESIDENCE:
      return 'residence'
    case KeepOriginal.CIVIL_STATUS:
      return 'civil_status'
    case KeepOriginal.PENSION:
      return 'pension'
    case KeepOriginal.SIGNED_CONTRACT:
      return 'signed_contract'
    default:
      return null
  }
}

// The law behind each «keep the original» hint (checked on gesetze-im-internet.de, 2026-11-21).
export const KEEP_ORIGINAL_LAW: Readonly<Record<KeepName, { law: string; url: string }>> = {
  testament: { law: '§2247 BGB', url: 'https://www.gesetze-im-internet.de/bgb/__2247.html' },
  will_notarial: {
    law: '§§2232, 2276 BGB, §34 BeurkG',
    url: 'https://www.gesetze-im-internet.de/beurkg/__34.html',
  },
  residence: {
    law: '§48 Abs. 1 AufenthG',
    url: 'https://www.gesetze-im-internet.de/aufenthg_2004/__48.html',
  },
  civil_status: {
    law: '§82 Abs. 1 AufenthG, §10 StAG',
    url: 'https://www.gesetze-im-internet.de/aufenthg_2004/__82.html',
  },
  pension: {
    law: '§149 Abs. 4 SGB VI',
    url: 'https://www.gesetze-im-internet.de/sgb_6/__149.html',
  },
  signed_contract: { law: '§416 ZPO', url: 'https://www.gesetze-im-internet.de/zpo/__416.html' },
}
