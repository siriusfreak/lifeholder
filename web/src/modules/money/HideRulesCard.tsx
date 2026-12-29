import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import {
  type HideRule,
  HideRuleField,
  HideRuleOp,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { toast } from '../../ui/kit/Toast.tsx'
import { invalidateFinance } from './financeApi.ts'
import { hideMessages, useSpouse } from './hideMessages.ts'
import { messages } from './i18n.ts'
import { TransactionService } from './queries.ts'
import { useErrorText } from './shared.tsx'

const FIELD_KEYS = {
  [HideRuleField.MERCHANT]: 'rules.field.merchant',
  [HideRuleField.COUNTERPARTY]: 'rules.field.counterparty',
  [HideRuleField.IBAN]: 'rules.field.iban',
} as const

// «Скрыто от …» in «Категории и правила» (§9.99): the caller's own hiding rules, each with the
// bookings it hides now, removed one at a time (the bookings are shown again). The list is private:
// the other member gets none of these, and in a household of one the card is not shown.
export function HideRulesCard() {
  const t = useT(hideMessages)
  const tm = useT(messages)
  const errorText = useErrorText(tm)
  const spouse = useSpouse()
  const queryClient = useQueryClient()
  const { confirm, dialog } = useConfirm()
  const rules = useQuery(TransactionService.method.listHideRules, {}, { enabled: !!spouse })
  const remove = useMutation(TransactionService.method.deleteHideRule, {
    onSuccess: (res) => toast({ message: t('rules.removed', { n: res.shown }) }),
    onSettled: () => void invalidateFinance(queryClient),
  })
  if (!spouse) return null
  const list = rules.data?.rules ?? []
  const ruleText = (r: HideRule) => {
    const field = r.field in FIELD_KEYS ? t(FIELD_KEYS[r.field as keyof typeof FIELD_KEYS]) : ''
    const op = r.op === HideRuleOp.CONTAINS ? ` ${t('rules.op.contains')}` : ''
    return `${field}${op}: ${r.value}`
  }
  return (
    <section className="card" aria-labelledby="hide-rules-title" data-testid="hide-rules">
      <h2 id="hide-rules-title">{t('rules.title', { gen: spouse.gen })}</h2>
      <p className="muted xsmall">{t('rules.lead', { name: spouse.name })}</p>
      {rules.isError ? (
        <div className="notice error" role="alert">
          {t('hide.failed', { reason: errorText(rules.error) })}
        </div>
      ) : list.length === 0 ? (
        <p className="muted small" data-testid="hide-rules-empty">
          {rules.isPending ? tm('list.loading') : t('rules.empty')}
        </p>
      ) : (
        <ul className="money-rows">
          {list.map((r) => (
            <li key={r.id} data-testid="hide-rule-row">
              <div className="grow">
                <div>
                  <strong>{r.label || r.value}</strong>
                </div>
                <div className="muted xsmall">
                  {ruleText(r)} · {t('rules.count', { n: r.hidden })}
                </div>
              </div>
              <div className="money-actions">
                <button
                  type="button"
                  className="btn ghost"
                  disabled={remove.isPending}
                  aria-label={t('rules.removeLabel', { label: r.label || r.value })}
                  data-testid="hide-rule-delete"
                  onClick={() =>
                    confirm({
                      title: t('rules.removeTitle'),
                      message: t('rules.removeMessage', { n: r.hidden, name: spouse.name }),
                      icon: <Icon name="trash" />,
                      onConfirm: () => remove.mutateAsync({ id: r.id }),
                    })
                  }
                >
                  {t('rules.remove')}
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {dialog}
    </section>
  )
}
