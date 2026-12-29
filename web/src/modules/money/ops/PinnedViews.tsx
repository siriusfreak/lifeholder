import './ops.css'
import { useQuery } from '@connectrpc/connect-query'
import { Link } from 'react-router'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import { SavedViewService, ViewModule } from '../../../gen/lifeholder/finance/v1/views_pb.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { opsMessages } from './i18n.ts'

// The caller's pinned saved views on the overview (§9.57); nothing when there are none.
export function PinnedViews() {
  const t = useT(opsMessages)
  const { scope } = useScope()
  const q = useQuery(SavedViewService.method.listSavedViews, { pinned: true })
  const views = q.data?.views ?? []
  if (views.length === 0) return null
  const base = new URLSearchParams(scopeSearch(scope))
  return (
    <section className="card" data-testid="pinned-views" aria-label={t('views.pinned')}>
      <h2>{t('views.pinned')}</h2>
      <ul className="ops-views">
        {views.map((v) => {
          const p = new URLSearchParams(base)
          if (v.module === ViewModule.DOCUMENTS) p.set('kind', 'documents')
          p.set('view', v.id)
          return (
            <li key={v.id}>
              <Link className="btn" to={`/money/views?${p.toString()}`} data-testid="pinned-view">
                {v.name}
              </Link>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
