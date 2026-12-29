import { useQuery } from '@connectrpc/connect-query'
import { useParams } from 'react-router'
import { DecisionCard } from '../../components/decisions/DecisionCard.tsx'
import { ActionsService, isOpen } from '../../components/decisions/queries.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { ButtonLink } from '../../ui/kit/Button.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import s from './DecidePage.module.css'
import { messages } from './i18n.ts'

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

// /decide/:id (AGENT-FIRST §3.5 URL elicitation, mockup 15): the one decision an agent asked the
// person about, as Home's card — the server's diff of the stored preview, the agent's explanation
// signed apart, the class and what the caller may do (only the plan's author approves; the spouse
// sees what the shared view allows). The id is all the URL carries: everything shown is read from
// the server in the caller's scope.
export function DecidePage() {
  const t = useT(messages)
  const { id = '' } = useParams()
  const valid = UUID.test(id)
  const q = useQuery(ActionsService.method.getDecision, { id }, { enabled: valid, retry: false })
  const d = q.data?.decision
  return (
    <div className={s.page} data-testid="decide-page">
      <PageHeader title={t('decide.title')} />
      <p className={s.lead}>{t('decide.lead')}</p>
      {valid && q.isPending ? (
        <Skeleton rows={3} />
      ) : d ? (
        <>
          {!isOpen(d) && (
            <p className={s.note} role="status">
              {t('decide.decided')}
            </p>
          )}
          <DecisionCard decision={d} />
        </>
      ) : (
        <p className={s.note} data-testid="decide-gone">
          {t('decide.gone')}
        </p>
      )}
      <div>
        <ButtonLink href="/" variant="ghost">
          <Icon name="back" size={16} />
          {t('decide.back')}
        </ButtonLink>
      </div>
    </div>
  )
}
