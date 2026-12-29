import { enumName, enumOf } from '../../api/restShape.ts'
import {
  type Rule,
  RuleDirection as RuleDirectionEnum,
  RuleDirectionSchema,
  RuleField as RuleFieldEnum,
  RuleFieldSchema,
  RuleOp as RuleOpEnum,
  RuleOpSchema,
  RuleStatusSchema,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'

// The category queue («Проверка категорий»), rule editing and «why this category» (roadmap #13)
// on lifeholder.finance.v1.CategoryService with connect-query. This file keeps the names the
// forms and messages use for the rule enums.
export type {
  CategoryReviewResponse as CategoryQueue,
  PreviewRuleResponse as RulePreview,
  ReviewGroup,
  ReviewItem,
} from '../../gen/lifeholder/finance/v1/categories_pb.ts'

export type RuleField = 'merchant' | 'counterparty' | 'purpose' | 'iban' | 'creditor_id' | 'any'
export type RuleOp = 'equals' | 'contains' | 'regex'
export type RuleDirection = 'any' | 'debit' | 'credit'
export type RuleStatus = 'active' | 'suggested' | 'dismissed' | 'disabled'

export const RULE_FIELDS: readonly RuleField[] = [
  'merchant',
  'counterparty',
  'purpose',
  'iban',
  'creditor_id',
  'any',
]
export const RULE_OPS: readonly RuleOp[] = ['equals', 'contains', 'regex']
export const RULE_DIRECTIONS: readonly RuleDirection[] = ['any', 'debit', 'credit']

export const fieldName = (f: RuleFieldEnum | undefined): RuleField =>
  (enumName(RuleFieldSchema, f) || 'any') as RuleField
export const opName = (o: RuleOpEnum): RuleOp => (enumName(RuleOpSchema, o) || 'equals') as RuleOp
export const directionName = (d: RuleDirectionEnum): RuleDirection =>
  (enumName(RuleDirectionSchema, d) || 'any') as RuleDirection
export const statusName = (s: number): RuleStatus =>
  (enumName(RuleStatusSchema, s) || 'active') as RuleStatus

export const fieldOf = (f: RuleField): RuleFieldEnum =>
  enumOf(RuleFieldSchema, f) ?? RuleFieldEnum.ANY
export const opOf = (o: RuleOp): RuleOpEnum => enumOf(RuleOpSchema, o) ?? RuleOpEnum.EQUALS
export const directionOf = (d: RuleDirection): RuleDirectionEnum =>
  enumOf(RuleDirectionSchema, d) ?? RuleDirectionEnum.ANY
export const statusOf = (s: RuleStatus): number => enumOf(RuleStatusSchema, s) ?? 0

// RuleText is what a rule's one-line summary needs (categoriesI18n.ruleSummary).
export interface RuleText {
  field: RuleField
  op: RuleOp
  value: string
  amount_min?: string | undefined
  amount_max?: string | undefined
  direction?: RuleDirection | undefined
  account_name?: string | undefined
}

export function ruleText(r: Rule): RuleText {
  return {
    field: fieldName(r.field),
    op: opName(r.op),
    value: r.value,
    amount_min: r.amountMin,
    amount_max: r.amountMax,
    direction: directionName(r.direction),
    account_name: r.accountName,
  }
}
