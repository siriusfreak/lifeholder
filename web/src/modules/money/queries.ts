import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery, useTransport } from '@connectrpc/connect-query'
import { useQuery as useTanQuery } from '@tanstack/react-query'
import { useCallback, useMemo } from 'react'
import { listScope } from '../../api/listScope.ts'
import { enumName, enumOf } from '../../api/restShape.ts'
import type { Scope } from '../../app/scope.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  AccountService,
  type GetSummaryRequestSchema,
} from '../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { BankService } from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import { CategoryService } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import {
  type Account,
  CategorySourceSchema,
  type TaxTag,
  TaxTagSchema,
  type Transaction,
  TransactionSourceSchema,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { ImportService } from '../../gen/lifeholder/finance/v1/imports_pb.ts'
import { LinkService } from '../../gen/lifeholder/finance/v1/links_pb.ts'
import { ReceiptService } from '../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { StoryService } from '../../gen/lifeholder/finance/v1/stories_pb.ts'
import {
  type ListTransactionsRequestSchema,
  TransactionService,
} from '../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { SavedViewService } from '../../gen/lifeholder/finance/v1/views_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { categoriesQuery } from './categoryList.ts'
import type { TaxTag as TaxTagName, TxFilters } from './financeApi.ts'
import type { Categories } from './shared.tsx'

// Money's data on lifeholder.finance.v1 (ARCH-V2 §5, roadmap Этап 3): pages call
// useQuery(TransactionService.method.x, input) with the inputs built here; this file holds the
// keys, the inputs and the short names the messages are keyed by (tag.werbungskosten,
// source.user_rule). The tabs not moved yet still read api/finance.yaml (financeApi.ts); both
// caches are refreshed together (invalidateFinance).

export { financeRpcKeys } from './keys.ts'
export {
  AccountService,
  BankService,
  CategoryService,
  ImportService,
  LinkService,
  ReceiptService,
  SavedViewService,
  StoryService,
  TransactionService,
}

// ---- short names ----

export function tagName(tag: TaxTag | undefined): TaxTagName | undefined {
  return (enumName(TaxTagSchema, tag) || undefined) as TaxTagName | undefined
}

export function tagOf(name: TaxTagName | '' | undefined): TaxTag | undefined {
  return enumOf(TaxTagSchema, name) as TaxTag | undefined
}

export function sourceName(tx: Pick<Transaction, 'categorySource'>): string {
  return enumName(CategorySourceSchema, tx.categorySource)
}

export function txSourceName(tx: Pick<Transaction, 'source'>): string {
  return enumName(TransactionSourceSchema, tx.source)
}

export function isShared(x: { visibility: Visibility }): boolean {
  return x.visibility === Visibility.HOUSEHOLD
}

// A booking's amount: its decimal string and currency («-12.30», EUR).
export function amountOf(x: { amount?: { amount: string; currency: string } | undefined }): {
  amount: string
  currency: string
} {
  return { amount: x.amount?.amount ?? '0', currency: x.amount?.currency ?? 'EUR' }
}

export function isDebit(tx: Pick<Transaction, 'amount'>): boolean {
  return amountOf(tx).amount.startsWith('-')
}

// What a booking is called in lists: the merchant, the bank's name, the derived name, the purpose.
export function txTitle(tx: Transaction): string {
  // A booking with no name at all (a cash wallet's opening balance) goes by its account.
  return tx.merchant || tx.displayName || tx.counterparty || tx.purpose || tx.accountName
}

export function instant(ts: Parameters<typeof timestampDate>[0] | undefined): Date | undefined {
  return ts ? timestampDate(ts) : undefined
}

// ---- inputs ----

type TxInput = MessageInitShape<typeof ListTransactionsRequestSchema>
type SummaryInput = MessageInitShape<typeof GetSummaryRequestSchema>

// The list's filters as ListTransactions' input (the first page; pageToken pages on).
export function txListInput(
  scope: Scope,
  f: TxFilters,
  pageSize = 100,
): TxInput & { pageToken: string } {
  return {
    scope: listScope[scope],
    from: f.period.from,
    to: f.period.to,
    ...(f.accountId ? { accountId: f.accountId } : {}),
    ...(f.category ? { category: f.category } : {}),
    ...(f.taxTag ? { taxTag: tagOf(f.taxTag) } : {}),
    ...(f.q ? { q: f.q } : {}),
    pageSize,
    pageToken: '',
  }
}

// The same filters as GetSummary's input: the KPIs follow the list.
export function summaryInput(scope: Scope, f: TxFilters): SummaryInput {
  return {
    scope: listScope[scope],
    from: f.period.from,
    to: f.period.to,
    ...(f.accountId ? { accountId: f.accountId } : {}),
    ...(f.category ? { category: f.category } : {}),
    ...(f.taxTag ? { taxTag: tagOf(f.taxTag) } : {}),
    ...(f.q ? { q: f.q } : {}),
  }
}

// ---- shared lookups ----

// The category tree in the UI language (CategoryService.ListCategories, cached for the session).
export function useCats(): Categories {
  const { locale } = useLocale()
  // The decision cards' cache of the tree (categoryList.categoriesQuery: one query key).
  const q = useTanQuery(categoriesQuery(useTransport()))
  const list = useMemo(
    () =>
      (q.data ?? []).map((c) => ({
        key: c.key,
        parent: c.parent,
        name_de: c.nameDe,
        name_ru: c.nameRu,
        name_en: c.nameEn,
        tax_tag: tagName(c.taxTag),
      })),
    [q.data],
  )
  const byKey = useMemo(() => new Map(list.map((c) => [c.key, c])), [list])
  const kinds = useMemo(
    () => new Map((q.data ?? []).map((c) => [c.key, c.kind as number])),
    [q.data],
  )
  const label = useCallback(
    (c: (typeof list)[number]) => (locale === 'ru' ? c.name_ru : c.name_en),
    [locale],
  )
  return useMemo<Categories>(
    () => ({
      list,
      name(key) {
        if (!key) return ''
        const c = byKey.get(key)
        if (!c) return key
        const parent = c.parent ? byKey.get(c.parent) : undefined
        return parent ? `${label(parent)} · ${label(c)}` : label(c)
      },
      german(key) {
        if (!key) return ''
        const c = byKey.get(key)
        if (!c) return key
        const parent = c.parent ? byKey.get(c.parent) : undefined
        return parent ? `${parent.name_de} · ${c.name_de}` : c.name_de
      },
      defaultTag(key) {
        return key ? byKey.get(key)?.tax_tag : undefined
      },
      kind(key) {
        return kinds.get(key)
      },
    }),
    [list, byKey, label, kinds],
  )
}

// The accounts the scope shows, by id.
export function useAccountMap(scope: Scope): {
  accounts: readonly Account[]
  byId: ReadonlyMap<string, Account>
} {
  const q = useQuery(AccountService.method.listAccounts, { scope: listScope[scope] })
  return useMemo(() => {
    const accounts = q.data?.accounts ?? []
    return { accounts, byId: new Map(accounts.map((a) => [a.id, a])) }
  }, [q.data])
}
