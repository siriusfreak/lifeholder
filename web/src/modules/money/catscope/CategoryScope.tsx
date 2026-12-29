import './catscope.css'
import { useQuery } from '@tanstack/react-query'
import { useId } from 'react'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { RestTransaction as Transaction } from '../restBridge.ts'
import type { Categories } from '../shared.tsx'
import { type CorrectionScope, catKeys, type ScopeResult, useCatScopeApi } from './api.ts'
import { catMessages } from './i18n.ts'

// What the person chose: how far the correction reaches, and «never guess» when they touched it.
export interface ScopeChoice {
  scope: CorrectionScope
  neverAuto?: boolean | undefined
}

// The drawer's «Применить к…» (§9.66): closed, a correction saves as before; open, the person picks
// this booking only, this merchant from now on, or retroactively, with the counts of what each does,
// and may switch off automatic guesses for the merchant.
export function CategoryScope({
  tx,
  category,
  cats,
  value,
  onChange,
}: {
  tx: Transaction
  category: string
  cats: Categories
  value: ScopeChoice | null
  onChange: (v: ScopeChoice | null) => void
}) {
  const t = useT(catMessages)
  const { fmt } = useLocale()
  const api = useCatScopeApi()
  const id = useId()
  const preview = useQuery({
    queryKey: catKeys.scope(tx.id, category),
    queryFn: () => api.previewScope(tx.id, category),
    enabled: value !== null && category !== '',
  })
  if (value === null) {
    return (
      <button
        type="button"
        className="btn ghost cs-open"
        data-testid="tx-scope-open"
        disabled={!category}
        onClick={() => onChange({ scope: 'one' })}
      >
        {t('scope.open')}
      </button>
    )
  }
  const p = preview.data
  const key = p?.key
  const who = key?.label ?? tx.merchant ?? tx.counterparty ?? ''
  const merchantOK = !!key && !key.intermediary
  const never = value.neverAuto ?? p?.no_auto ?? false
  const option = (scope: CorrectionScope, label: string, hint: string, disabled = false) => (
    <label className={`cs-option${disabled ? ' muted' : ''}`}>
      <input
        type="radio"
        name={`${id}-scope`}
        value={scope}
        checked={value.scope === scope}
        disabled={disabled}
        data-testid={`tx-scope-${scope}`}
        onChange={() => onChange({ ...value, scope })}
      />
      <span>
        {label}
        <span className="muted xsmall cs-hint">{hint}</span>
      </span>
    </label>
  )
  const extras = p
    ? [
        p.locked > 0 ? t('scope.locked', { n: p.locked }) : '',
        p.protected > 0 ? t('scope.protected', { n: p.protected }) : '',
        p.shadowed > 0 ? t('scope.shadowed', { n: p.shadowed }) : '',
      ].filter(Boolean)
    : []
  const sample = (p?.sample ?? []).filter((m) => m.outcome === 'change').slice(0, 5)
  return (
    <fieldset className="cs" data-testid="tx-scope">
      <legend className="small">{t('scope.legend')}</legend>
      {preview.isPending && (
        <p className="muted xsmall" role="status">
          {t('scope.loading')}
        </p>
      )}
      {option('one', t('scope.one'), t('scope.oneHint'))}
      {merchantOK &&
        option(
          'merchant',
          t('scope.merchant', { who }),
          t('scope.merchantHint', { n: p?.future ?? 0 }),
        )}
      {merchantOK &&
        option(
          'retroactive',
          t('scope.retro', { who }),
          [t('scope.retroHint', { n: p?.retro ?? 0 }), ...extras].join(' · '),
        )}
      {p && !key && <p className="muted xsmall">{t('scope.noKey')}</p>}
      {key?.intermediary && (
        <p className="muted xsmall" data-testid="tx-scope-intermediary">
          {t('scope.intermediary', { who })}
        </p>
      )}
      {merchantOK && p?.existing_rule && value.scope !== 'one' && (
        <p className="muted xsmall" data-testid="tx-scope-existing">
          {t('scope.existing', { who, category: cats.name(p.existing_rule.category) })}
        </p>
      )}
      {value.scope === 'retroactive' && sample.length > 0 && (
        <details className="cs-sample">
          <summary className="xsmall">{t('scope.sample')}</summary>
          <ul className="xsmall" data-testid="tx-scope-sample">
            {sample.map((m) => (
              <li key={m.id}>
                {fmt.date(m.booking_date)} · {m.name} ·{' '}
                {fmt.money(m.amount.amount, m.amount.currency)} · {cats.name(m.category)} →{' '}
                {cats.name(category)}
              </li>
            ))}
          </ul>
        </details>
      )}
      {key && (
        <label className="cs-option cs-never">
          <input
            type="checkbox"
            checked={never}
            data-testid="tx-scope-never"
            onChange={(e) => onChange({ ...value, neverAuto: e.target.checked })}
          />
          <span>
            {t('scope.never', { who })}
            <span className="muted xsmall cs-hint">
              {t('scope.neverHint', { n: p?.auto ?? 0 })}
            </span>
          </span>
        </label>
      )}
      <button
        type="button"
        className="btn ghost sm"
        data-testid="tx-scope-close"
        onClick={() => onChange(null)}
      >
        {t('scope.close')}
      </button>
    </fieldset>
  )
}

// The line the drawer shows after a scoped save.
export function ScopeDone({ result, who }: { result: ScopeResult; who: string }) {
  const t = useT(catMessages)
  return (
    <p className="muted xsmall" role="status" data-testid="tx-scope-done">
      {result.rule ? t('scope.done.merchant', { who, n: result.applied }) : t('scope.done.one')}
      {result.locked > 0 ? ` ${t('scope.done.locked', { n: result.locked })}` : ''}
    </p>
  )
}
