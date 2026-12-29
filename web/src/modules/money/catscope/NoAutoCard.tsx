import './catscope.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { CategoryService } from '../../../gen/lifeholder/finance/v1/categories_pb.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { messages as moneyMessages } from '../i18n.ts'
import { useErrorText } from '../shared.tsx'
import { noAutoField } from './api.ts'
import { catMessages } from './i18n.ts'

// «Не угадывать автоматически» (§9.66): the caller's merchants the categoriser never guesses for.
export function NoAutoCard() {
  const t = useT(catMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const queryClient = useQueryClient()
  const q = useQuery(CategoryService.method.listMerchantNoAuto, {})
  const list = { ...q, data: q.data?.merchants }
  const remove = useMutation(CategoryService.method.deleteMerchantNoAuto, {
    onSettled: () => invalidateFinance(queryClient),
  })
  return (
    <section className="card" data-testid="noauto-card" aria-labelledby="noauto-title">
      <h2 id="noauto-title">{t('noauto.title')}</h2>
      <p className="muted small">{t('noauto.hint')}</p>
      {list.isError && (
        <div className="notice error" role="alert">
          {errorText(list.error)}
        </div>
      )}
      {list.data && list.data.length === 0 && (
        <p className="muted small" data-testid="noauto-empty">
          {t('noauto.empty')}
        </p>
      )}
      {list.data && list.data.length > 0 && (
        <ul className="noauto-list">
          {list.data.map((e) => (
            <li key={e.id} data-testid="noauto-row">
              <span className="noauto-name">
                {e.label || e.value}{' '}
                <span className="muted xsmall">
                  · {t(`noauto.field.${noAutoField(e.field)}` as Parameters<typeof t>[0])}
                </span>
              </span>
              <button
                type="button"
                className="btn ghost"
                disabled={remove.isPending}
                data-testid="noauto-remove"
                onClick={() => remove.mutate({ id: e.id })}
              >
                {t('noauto.remove')}
              </button>
            </li>
          ))}
        </ul>
      )}
      {remove.isError && (
        <div className="notice error" role="alert">
          {errorText(remove.error)}
        </div>
      )}
    </section>
  )
}
