import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { useCallback, useMemo } from 'react'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { translate } from '../../i18n/messages.ts'
import { categoriesQuery } from './categoryList.ts'
import type { TaxTag } from './financeApi.ts'
import { messages } from './i18n.ts'

const OPS = ['set_category', 'set_tax_tag', 'remove_tax_tag'] as const
// What two records are to each other on a finance.links card (the server's link states).
const LINKS = ['none', 'pair', 'duplicate', 'broker', 'story', 'rejected'] as const
const TAGS = [
  'werbungskosten',
  'vorsorge',
  'spende',
  'kirchensteuer',
  'kinderbetreuung',
  'haushaltsnah_35a',
  'handwerker_35a',
  'krankheitskosten',
  'kapital',
] as const satisfies readonly TaxTag[]

// The money plans' values in the reader's words on a decision card: a category key by its name
// («groceries.supermarket» → «Продукты · Супермаркет»), a tax tag by its label. Shares the
// categories query of the money pages, so the list loads once. The card runs in the main bundle,
// so the finance descriptors load with the first card (as navCount.ts does).
export function useMoneyDecisionValue(): (field: string, value: string) => string | undefined {
  const transport = useTransport()
  const { locale } = useLocale()
  const q = useQuery(categoriesQuery(transport))
  const byKey = useMemo(() => new Map((q.data ?? []).map((c) => [c.key, c])), [q.data])
  return useCallback(
    (field: string, value: string) => {
      if (field === 'category') {
        const c = byKey.get(value)
        if (!c) return undefined
        const name = (x: typeof c) => (locale === 'ru' ? x.nameRu : x.nameEn)
        const parent = c.parent ? byKey.get(c.parent) : undefined
        return parent ? `${name(parent)} · ${name(c)}` : name(c)
      }
      if (field === 'tax_tag' && (TAGS as readonly string[]).includes(value)) {
        return translate(messages, locale, `tag.${value as TaxTag}`)
      }
      if (field === 'kind' && (OPS as readonly string[]).includes(value)) {
        return translate(messages, locale, `decision.op.${value as (typeof OPS)[number]}`)
      }
      if (field === 'link' && (LINKS as readonly string[]).includes(value)) {
        return translate(messages, locale, `decision.link.${value as (typeof LINKS)[number]}`)
      }
      if (field === 'receipt' && (value === 'none' || value === 'linked')) {
        return translate(messages, locale, `decision.receipt.${value}`)
      }
      if (field === 'no_auto' && (value === 'on' || value === 'off')) {
        return translate(messages, locale, `decision.onoff.${value}`)
      }
      return undefined
    },
    [byKey, locale],
  )
}
