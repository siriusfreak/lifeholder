import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { svcKey } from '../../../api/rpcKeys.ts'
import type { Money } from '../../../gen/lifeholder/common/v1/money_pb.ts'
import {
  EpPerYearFrom,
  FindingKind,
  FutureMode,
  InfoStatus,
  PensionService,
  PeriodKind,
  ProductKind,
  ProductSource,
  ProductStatus,
  Regime,
  RetirementFrom,
  StatementKind,
  StatementStatus,
  TargetMode,
} from '../../../gen/lifeholder/pension/v1/pension_pb.ts'

// «Пенсия» on lifeholder.pension.v1 (stage 5): the service and the short names the messages are
// keyed by («st.kind.renteninformation», «pr.kind.bav», «period.gap», …).

export {
  FindingKind,
  FutureMode,
  InfoStatus,
  PensionService,
  ProductKind,
  ProductSource,
  ProductStatus,
  StatementKind,
  StatementStatus,
  TargetMode,
}

export function useInvalidatePension(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(PensionService) }),
    [queryClient],
  )
}

export const amt = (m: Money | undefined): string => m?.amount ?? '0'
export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)

export type StatementKindName = 'renteninformation' | 'rentenauskunft' | 'versicherungsverlauf'
export const STATEMENT_KINDS: readonly StatementKindName[] = [
  'renteninformation',
  'rentenauskunft',
  'versicherungsverlauf',
]
const STATEMENT_KIND_OF: Record<StatementKindName, StatementKind> = {
  renteninformation: StatementKind.RENTENINFORMATION,
  rentenauskunft: StatementKind.RENTENAUSKUNFT,
  versicherungsverlauf: StatementKind.VERSICHERUNGSVERLAUF,
}
export const statementKindOf = (n: StatementKindName): StatementKind => STATEMENT_KIND_OF[n]
export function statementKindName(k: StatementKind | undefined): StatementKindName {
  return k === StatementKind.RENTENAUSKUNFT
    ? 'rentenauskunft'
    : k === StatementKind.VERSICHERUNGSVERLAUF
      ? 'versicherungsverlauf'
      : 'renteninformation'
}

export type ProductKindName = 'bav' | 'riester' | 'ruerup' | 'private' | 'other'
export const PRODUCT_KINDS: readonly ProductKindName[] = [
  'bav',
  'riester',
  'ruerup',
  'private',
  'other',
]
const PRODUCT_KIND_OF: Record<ProductKindName, ProductKind> = {
  bav: ProductKind.BAV,
  riester: ProductKind.RIESTER,
  ruerup: ProductKind.RUERUP,
  private: ProductKind.PRIVATE,
  other: ProductKind.OTHER,
}
export const productKindOf = (n: ProductKindName): ProductKind => PRODUCT_KIND_OF[n]
export function productKindName(k: ProductKind): ProductKindName {
  return (Object.entries(PRODUCT_KIND_OF).find(([, v]) => v === k)?.[0] ??
    'other') as ProductKindName
}

export type SourceName = 'register' | 'payroll' | 'manual'
export function sourceName(s: ProductSource): SourceName {
  return s === ProductSource.REGISTER
    ? 'register'
    : s === ProductSource.PAYROLL
      ? 'payroll'
      : 'manual'
}

export type PeriodKindName =
  | 'contribution'
  | 'credit'
  | 'child'
  | 'unemployment'
  | 'school'
  | 'illness'
  | 'foreign'
  | 'gap'
  | 'other'
const PERIOD_NAME: Record<PeriodKind, PeriodKindName> = {
  [PeriodKind.UNSPECIFIED]: 'other',
  [PeriodKind.CONTRIBUTION]: 'contribution',
  [PeriodKind.CREDIT]: 'credit',
  [PeriodKind.CHILD]: 'child',
  [PeriodKind.UNEMPLOYMENT]: 'unemployment',
  [PeriodKind.SCHOOL]: 'school',
  [PeriodKind.ILLNESS]: 'illness',
  [PeriodKind.FOREIGN]: 'foreign',
  [PeriodKind.GAP]: 'gap',
  [PeriodKind.OTHER]: 'other',
}
export const periodKindName = (k: PeriodKind): PeriodKindName => PERIOD_NAME[k]

export type RegimeName = 'eu' | 'uk' | 'agreement' | 'posting' | 'none'
const REGIME_NAME: Record<Regime, RegimeName> = {
  [Regime.UNSPECIFIED]: 'none',
  [Regime.EU]: 'eu',
  [Regime.UK]: 'uk',
  [Regime.AGREEMENT]: 'agreement',
  [Regime.POSTING]: 'posting',
  [Regime.NONE]: 'none',
}
export const regimeName = (r: Regime): RegimeName => REGIME_NAME[r]

export type RetirementFromName = 'profile' | 'statement' | 'birth'
export function retirementFromName(r: RetirementFrom | undefined): RetirementFromName | undefined {
  return r === RetirementFrom.PROFILE
    ? 'profile'
    : r === RetirementFrom.STATEMENT
      ? 'statement'
      : r === RetirementFrom.BIRTH
        ? 'birth'
        : undefined
}

export type PointsFromName = 'statement' | 'payroll' | 'manual' | 'none'
export function pointsFromName(r: EpPerYearFrom): PointsFromName {
  return r === EpPerYearFrom.STATEMENT
    ? 'statement'
    : r === EpPerYearFrom.PAYROLL
      ? 'payroll'
      : r === EpPerYearFrom.MANUAL
        ? 'manual'
        : 'none'
}

export type FutureName = 'auto' | 'statement' | 'payroll' | 'manual' | 'none'
export const FUTURES: readonly FutureName[] = ['auto', 'statement', 'payroll', 'manual', 'none']
const FUTURE_OF: Record<FutureName, FutureMode> = {
  auto: FutureMode.AUTO,
  statement: FutureMode.STATEMENT,
  payroll: FutureMode.PAYROLL,
  manual: FutureMode.MANUAL,
  none: FutureMode.NONE,
}
export const futureOf = (n: FutureName): FutureMode => FUTURE_OF[n]
export function futureName(m: FutureMode): FutureName {
  return (Object.entries(FUTURE_OF).find(([, v]) => v === m)?.[0] ?? 'auto') as FutureName
}

// A German amount as the Versicherungsverlauf prints it ("45.293,00 EUR"), with the dash that
// separates it from the period's text. The amount is shown from `earnings`, formatted.
const PRINTED_AMOUNT = /\s*[-–]?\s*\d{1,3}(?:\.\d{3})*(?:,\d{2})?\s*(?:EUR|Euro|€)\s*[-–]?\s*/gi

// periodLabel is a Versicherungsverlauf row's text without the printed amount.
export function periodLabel(label: string): string {
  const text = label.replace(PRINTED_AMOUNT, ' ').replace(/\s+/g, ' ').trim()
  return text || label
}
