import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useMe } from '../../app/me.ts'
import { IdentityService, Role } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import s from './settings.module.css'

// Invites (ADR 0008 §8, owner decision 22): a member with the owner role invites an address; its first
// sign-in, verified by the sign-in provider, joins the household. In a household with other members the
// invite is a plan they decide in their decision queue (it is written once they approved); in a household
// of one it is written at once. The link (shown once) tells the invitee which address to sign in with. Any
// member revokes an open invite. The card goes into Settings → Household through the settings slot.

export const inviteMessages = defineMessages({
  en: {
    'invite.title': 'Invite into the household',
    'invite.hint':
      'The invitee signs in with this address (the sign-in provider must confirm it) and becomes a member. If the household has other adults, they approve the invite first.',
    'invite.ownerOnly': 'A member with the owner role invites.',
    'invite.email': 'E-mail address',
    'invite.name': 'Name (optional)',
    'invite.send': 'Invite',
    'invite.link': 'Invite link (shown once): {link}',
    'invite.planned':
      'The invite waits for the other members’ approval ({n}). It works once they agreed.',
    'invite.done': 'The invite is ready.',
    'invite.copy': 'Copy link',
    'invite.list': 'Invites',
    'invite.pending': '{email}: waiting for approval',
    'invite.status.open': '{email}: open until {date}',
    'invite.status.accepted': '{email}: accepted',
    'invite.status.revoked': '{email}: revoked',
    'invite.status.expired': '{email}: expired',
    'invite.revoke': 'Revoke',
    'invite.failed': 'That did not work: {reason}',
  },
  lazy: import.meta.glob('./InviteMember.[a-z][a-z].ts', { import: 'default' }),
})

type Status = 'open' | 'accepted' | 'revoked' | 'expired'

export function InviteMember() {
  const t = useT(inviteMessages)
  const { fmt } = useLocale()
  const me = useMe().data
  const errorText = useDescribeError(inviteMessages)
  const qc = useQueryClient()
  const list = useQuery(IdentityService.method.listInvites, {})
  const refresh = () => void qc.invalidateQueries()
  const invite = useMutation(IdentityService.method.inviteMember, { onSuccess: refresh })
  const revoke = useMutation(IdentityService.method.revokeInvite, { onSuccess: refresh })
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const owner = me?.role === Role.OWNER
  const result = invite.data
  const link = result?.token ? `${window.location.origin}/invite/${result.token}` : ''
  const err = invite.error ?? revoke.error
  return (
    <Card title={t('invite.title')} level={2}>
      <div className={s.stack} data-testid="invite-member">
        <p className={s.note}>{t('invite.hint')}</p>
        {owner ? (
          <form
            className={s.stack}
            onSubmit={(e) => {
              e.preventDefault()
              invite.mutate({
                email: email.trim(),
                ...(name.trim() ? { displayName: name.trim() } : {}),
              })
            }}
          >
            <TextField
              label={t('invite.email')}
              type="email"
              value={email}
              onChange={setEmail}
              isRequired
            />
            <TextField label={t('invite.name')} value={name} onChange={setName} />
            <div>
              <Button
                type="submit"
                isDisabled={invite.isPending || !email.trim()}
                data-testid="invite-send"
              >
                {t('invite.send')}
              </Button>
            </div>
          </form>
        ) : (
          <p className={s.note}>{t('invite.ownerOnly')}</p>
        )}
        {result && (
          <div className={s.stack} data-testid="invite-result">
            <p>
              {result.planId
                ? t('invite.planned', { n: result.approvalsNeeded })
                : t('invite.done')}
            </p>
            {link && (
              <p data-testid="invite-link">
                {t('invite.link', { link })}{' '}
                <Button size="sm" onPress={() => void navigator.clipboard?.writeText(link)}>
                  {t('invite.copy')}
                </Button>
              </p>
            )}
          </div>
        )}
        {err && (
          <p className={s.note} role="alert">
            {t('invite.failed', { reason: errorText(err) })}
          </p>
        )}
        {(list.data?.invites.length ?? 0) + (list.data?.pending.length ?? 0) > 0 && (
          <ul className={s.stack} aria-label={t('invite.list')} data-testid="invite-list">
            {list.data?.pending.map((p) => (
              <li key={p.planId}>{t('invite.pending', { email: p.email })}</li>
            ))}
            {list.data?.invites.map((i) => (
              <li key={i.id}>
                {t(`invite.status.${i.status as Status}`, {
                  email: i.email,
                  date: i.expiresAt ? fmt.date(timestampDate(i.expiresAt)) : '',
                })}{' '}
                {i.status === 'open' && (
                  <Button
                    size="sm"
                    isDisabled={revoke.isPending}
                    onPress={() => revoke.mutate({ id: i.id })}
                    data-testid={`invite-revoke-${i.id}`}
                  >
                    {t('invite.revoke')}
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  )
}
