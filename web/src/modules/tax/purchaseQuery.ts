import type { MessageInitShape } from '@bufbuild/protobuf'
import {
  ListTaxPurchasesRequestDecision as Decision,
  type ListTaxPurchasesRequestSchema,
} from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'

// The decision filters of «Расходы → Покупки» (?decision=) and their request values.
export const DECISIONS = ['pending', 'accepted', 'rejected', 'uncertain', 'all'] as const
export type DecisionFilter = (typeof DECISIONS)[number]

const DECISION: Record<DecisionFilter, Decision> = {
  pending: Decision.PENDING,
  accepted: Decision.ACCEPTED,
  rejected: Decision.REJECTED,
  uncertain: Decision.UNCERTAIN,
  all: Decision.ALL,
}

// The purchase register's request for a year and the section's filters. The menu's count asks the
// default one (the lines that wait), so the section opens from the cache.
export function purchaseInput(
  year: number,
  f: { decision?: DecisionFilter; person?: string; q?: string; includeNone?: boolean } = {},
): MessageInitShape<typeof ListTaxPurchasesRequestSchema> {
  return {
    year,
    decision: DECISION[f.decision ?? 'pending'],
    includeNone: f.includeNone ?? false,
    ...(f.person ? { person: f.person } : {}),
    ...(f.q ? { q: f.q } : {}),
  }
}
