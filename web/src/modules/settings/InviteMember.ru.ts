import type { LocaleMessages } from '../../i18n/messages.ts'
import type { inviteMessages } from './InviteMember.tsx'

// Russian of inviteMessages (InviteMember.tsx), loaded when Russian is first used.
export default {
  'invite.title': 'Пригласить в семью',
  'invite.hint':
    'Приглашённый входит с этим адресом (провайдер входа должен подтвердить его) и становится участником семьи. Если в семье есть другие взрослые, приглашение сначала подтверждают они.',
  'invite.ownerOnly': 'Приглашать может участник с ролью владельца.',
  'invite.email': 'Адрес эл. почты',
  'invite.name': 'Имя (необязательно)',
  'invite.send': 'Пригласить',
  'invite.link': 'Ссылка приглашения (показывается один раз): {link}',
  'invite.planned':
    'Приглашение ждёт подтверждения других участников ({n}). Оно начнёт действовать после их согласия.',
  'invite.done': 'Приглашение создано.',
  'invite.copy': 'Копировать ссылку',
  'invite.list': 'Приглашения',
  'invite.pending': '{email}: ждёт подтверждения',
  'invite.status.open': '{email}: открыто до {date}',
  'invite.status.accepted': '{email}: принято',
  'invite.status.revoked': '{email}: отозвано',
  'invite.status.expired': '{email}: истекло',
  'invite.revoke': 'Отозвать',
  'invite.failed': 'Не получилось: {reason}',
} satisfies LocaleMessages<typeof inviteMessages>
