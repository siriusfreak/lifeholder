import { useCallback } from 'react'
import { memberName, useMe } from '../../app/me.ts'
import { ActorKind } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { historyMessages } from './i18n.ts'
import { actorMessage } from './queries.ts'

// useActorName names who made a change: «Вы» / the spouse's name for a person, otherwise the kind
// (agent, rule, import…) and, when it ran for the spouse, for whom.
export function useActorName(): (kind: ActorKind, actorId: string | undefined) => string {
  const t = useT(historyMessages)
  const me = useMe()
  return useCallback(
    (kind, actorId) => {
      const members = me.data?.household?.members ?? []
      const member = members.find((m) => m.id === actorId)
      const isMe = actorId !== undefined && actorId === me.data?.id
      const name = isMe ? t('you') : member ? memberName(member) : ''
      if (kind === ActorKind.USER) return name || t('actor.user')
      const label = t(actorMessage(kind))
      return name && !isMe ? `${label} (${t('forMember', { name })})` : label
    },
    [me.data, t],
  )
}
