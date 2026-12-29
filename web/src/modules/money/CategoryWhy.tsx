import './categories.css'
import { useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { useScope } from '../../app/scope.tsx'
import { ExplainCategoryResponseSchema } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { type CT, catMessages, ruleSummary } from './categoriesI18n.ts'
import { moneyHref } from './links.ts'
import { CategoryService } from './queries.ts'
import { type CategoryExplanation, restOf } from './restBridge.ts'
import type { Categories } from './shared.tsx'

// «Почему эта категория» in the transaction drawer: asked only when opened.
export function CategoryWhy({ txId, cats }: { txId: string; cats: Categories }) {
  const t = useT(catMessages)
  const [open, setOpen] = useState(false)
  return (
    <details
      className="cat-why"
      data-testid="tx-why"
      onToggle={(e) => setOpen((e.currentTarget as HTMLDetailsElement).open)}
    >
      <summary className="muted xsmall">{t('cat.why.title')}</summary>
      {open && <WhyBody txId={txId} cats={cats} t={t} />}
    </details>
  )
}

function WhyBody({ txId, cats, t }: { txId: string; cats: Categories; t: CT }) {
  const { scope } = useScope()
  const rulesHref = moneyHref({ tab: 'rules' }, scope)
  // CategoryService.ExplainCategory, read in the REST shape WhyLines is written against.
  const q = useQuery(
    CategoryService.method.explainCategory,
    { id: txId },
    {
      select: (res) => restOf<CategoryExplanation>(ExplainCategoryResponseSchema, res),
    },
  )
  if (q.isPending) return <p className="muted xsmall">{t('cat.queue.loading')}</p>
  if (q.isError)
    return (
      <p className="muted xsmall" role="alert">
        {t('cat.why.error')}
      </p>
    )
  return <WhyLines e={q.data} cats={cats} t={t} rulesHref={rulesHref} />
}

export function WhyLines({
  e,
  cats,
  t,
  rulesHref,
}: {
  e: CategoryExplanation
  cats: Categories
  t: CT
  rulesHref?: string
}) {
  const { fmt } = useLocale()
  const lines: string[] = []
  const pct = e.confidence != null ? Math.round(e.confidence * 100) : null
  switch (e.category_source) {
    case 'user_rule':
      if (e.rule) {
        const text = `${e.rule.name ? `«${e.rule.name}» ` : ''}${ruleSummary(e.rule, t)}`
        lines.push(t(e.rule.is_mine ? 'cat.why.rule' : 'cat.why.ruleSpouse', { rule: text }))
      } else lines.push(t('cat.why.ruleGone'))
      break
    case 'rule':
      lines.push(
        e.hard ? t(`cat.why.hard.${e.hard}`, { word: e.keyword ?? '' }) : t('cat.why.hard.generic'),
      )
      break
    case 'merchant': {
      const m = e.merchant || e.merchant_key || ''
      lines.push(t(`cat.why.merchant.${e.merchant_knowledge ?? 'generic'}`, { m }))
      break
    }
    case 'knn':
      lines.push(t('cat.why.knn'))
      break
    case 'llm':
      lines.push(t('cat.why.llm', { model: e.model ?? 'LLM' }))
      break
    case 'user':
      lines.push(t(e.by_me ? 'cat.why.user' : 'cat.why.userOther'))
      break
    case 'pair':
      lines.push(t('cat.why.pair', { account: e.pair?.account_name ?? '…' }))
      break
    case 'story':
      lines.push(t('cat.why.story'))
      break
    case 'split':
      lines.push(t('cat.why.split'))
      break
    default:
      if (e.needs_review) lines.push(t('cat.why.review'))
      else lines.push(t('cat.why.none'))
  }
  if (
    pct != null &&
    e.category_source &&
    !['user', 'pair', 'user_rule', 'story', 'split'].includes(e.category_source)
  )
    lines.push(t('cat.why.confidence', { pct }))
  if (e.pair_override) lines.push(t(`cat.why.override.${e.pair_override}`))
  if (!e.category && e.suggested_category)
    lines.push(t('cat.why.suggested', { category: cats.name(e.suggested_category) }))
  if (e.last_change)
    lines.push(
      t('cat.why.last', {
        from: e.last_change.from ? cats.name(e.last_change.from) : t('cat.why.lastNone'),
        to: cats.name(e.last_change.to),
        date: fmt.date(e.last_change.at.slice(0, 10)),
      }),
    )
  if (e.now_rule)
    lines.push(
      t('cat.why.nowRule', {
        rule: ruleSummary(e.now_rule, t),
        category: cats.name(e.now_rule.category),
      }),
    )
  return (
    <div className="cat-why-body" data-testid="tx-why-body">
      {lines.map((l) => (
        <p key={l} className="xsmall cat-why-line">
          {l}
        </p>
      ))}
      {rulesHref && (e.rule || e.now_rule) && (
        <Link className="xsmall" to={rulesHref}>
          {t('cat.why.rules')}
        </Link>
      )}
    </div>
  )
}
