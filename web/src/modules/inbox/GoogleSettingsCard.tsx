import './GoogleSettingsCard.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useSearchParams } from 'react-router'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  AccountStatus,
  BackfillStatusSchema,
  type GoogleAccount,
  MailService,
} from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { ConnectionIssue } from '../syshealth/ConnectionIssue.tsx'
import { SourceHealthLink } from '../syshealth/SourceHealthLink.tsx'
import { CAPABILITIES, type CapabilityName, capabilityName, connectGoogleHref } from './google.ts'
import { messages } from './i18n.ts'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

const CALLBACK_ERRORS = [
  'bad_state',
  'state_expired',
  'wrong_user',
  'denied',
  'linked_to_other',
  'different_account',
  'not_configured',
  'bad_id_token',
  'unauthenticated',
] as const

// Outcome of the OAuth callback, which redirects to /settings?google=… or ?google_error=….
function callbackNotice(t: T, params: URLSearchParams): { text: string; error: boolean } | null {
  const err = params.get('google_error')
  if (err !== null) {
    const code = (CALLBACK_ERRORS as readonly string[]).includes(err) ? err : 'failed'
    return {
      text: t(`google.error.${code as (typeof CALLBACK_ERRORS)[number] | 'failed'}`),
      error: true,
    }
  }
  switch (params.get('google')) {
    case 'linked':
      return { text: t('google.linked'), error: false }
    case 'partial': {
      const missing = (params.get('missing') ?? '')
        .split(',')
        .filter((c): c is CapabilityName => (CAPABILITIES as readonly string[]).includes(c))
        .map((c) => t(`google.cap.${c}`))
      return { text: t('google.partial', { missing: missing.join(', ') }), error: true }
    }
  }
  return null
}

function statusChip(t: T, a: GoogleAccount) {
  if (!a.linked) return <span className="chip gray">{t('google.status.none')}</span>
  return a.status === AccountStatus.NEEDS_REAUTH ? (
    <span className="chip amber">{t('google.status.needs_reauth')}</span>
  ) : (
    <span className="chip teal">{t('google.status.active')}</span>
  )
}

// Settings.dc.html "Мои подключения → Google": status, per-capability (incremental) consent,
// re-auth banner, sync state, disconnect. Personal: the partner never sees it.
export function GoogleSettingsCard() {
  const t = useT(messages)
  const errorText = useDescribeError(messages)
  const queryClient = useQueryClient()
  const [params] = useSearchParams()
  const q = useQuery(MailService.method.getGoogleAccount, {}, { select: (r) => r.account })
  // Syncing or disconnecting changes the mail too: every mail query refreshes.
  const refresh = {
    onSettled: () => queryClient.invalidateQueries({ queryKey: svcKey(MailService) }),
  }
  const sync = useMutation(MailService.method.syncGoogle, refresh)
  const disconnect = useMutation(MailService.method.disconnectGoogle, refresh)
  const act = {
    isPending: sync.isPending || disconnect.isPending,
    isError: sync.isError || disconnect.isError,
    error: sync.error ?? disconnect.error,
  }
  const notice = callbackNotice(t, params)

  return (
    <section className="card" aria-labelledby="google-card-title" data-testid="google-card">
      <h2 id="google-card-title">{t('google.title')}</h2>
      <p className="muted small gsc-intro">{t('google.private')}</p>
      {notice && (
        <div
          className={notice.error ? 'notice error' : 'notice'}
          role={notice.error ? 'alert' : 'status'}
          data-testid="google-callback"
        >
          {notice.text}
        </div>
      )}
      {q.isPending ? (
        <p className="muted small">{t('google.loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {t('google.loadError', { reason: errorText(q.error) })}
        </div>
      ) : q.data ? (
        <GoogleBody
          t={t}
          a={q.data}
          busy={act.isPending}
          onSync={() => sync.mutate({})}
          onDisconnect={() => disconnect.mutate({})}
        />
      ) : null}
      {act.isError && (
        <div className="notice error" role="alert" data-testid="google-action-error">
          {t('act.failed', { reason: errorText(act.error) })}
        </div>
      )}
    </section>
  )
}

function GoogleBody({
  t,
  a,
  busy,
  onSync,
  onDisconnect,
}: {
  t: T
  a: GoogleAccount
  busy: boolean
  onSync: () => void
  onDisconnect: () => void
}) {
  const { confirm, dialog } = useConfirm()
  if (!a.configured && !a.linked) {
    return (
      <p className="muted small" data-testid="google-not-configured">
        {t('google.notConfigured')}
      </p>
    )
  }
  const reauth = a.linked && a.status === AccountStatus.NEEDS_REAUTH
  const caps = a.capabilities.map(capabilityName)
  const granted = new Set(caps)
  const backfill = enumName(BackfillStatusSchema, a.backfillStatus) as
    | 'pending'
    | 'running'
    | 'done'
    | ''
  return (
    <>
      {reauth && (
        <div className="notice error" role="alert" data-testid="google-reauth">
          <span className="gsc-banner-text">{t('google.reauthBanner')}</span>
          <a className="btn pri" href={connectGoogleHref(caps.length ? caps : ['gmail'])}>
            {t('google.reconnect')}
          </a>
        </div>
      )}
      <div className="row">
        <span className="grow">
          <b>{a.linked ? a.email : t('google.title')}</b>
          <span className="muted small gsc-hint">{t('google.desc')}</span>
        </span>
        <span data-testid="google-status">{statusChip(t, a)}</span>
      </div>
      {CAPABILITIES.map((c) => {
        const has = granted.has(c)
        return (
          <div className="row" key={c} data-testid={`google-cap-${c}`}>
            <span className="grow">
              {t(`google.cap.${c}`)}
              <span className="muted xsmall gsc-hint">{t(`google.capHint.${c}`)}</span>
            </span>
            <span className={`chip ${has ? 'teal' : 'gray'}`}>
              {t(has ? 'google.granted' : 'google.notGranted')}
            </span>
            {a.configured && (
              <a className="btn" href={connectGoogleHref([c])} data-testid={`google-connect-${c}`}>
                {t(has || reauth ? 'google.reconnect' : 'google.connect')}
              </a>
            )}
          </div>
        )
      })}
      {a.linked && (
        <>
          <p className="muted small" data-testid="google-sync">
            {backfill && t(`google.backfill.${backfill}`, { n: a.backfillCount ?? 0 })}
          </p>
          <ConnectionIssue error={a.lastError} synced={!!a.lastSyncAt} testId="google-issue" />
          <SourceHealthLink source="gmail" />
          <div className="row gsc-actions">
            <button
              type="button"
              className="btn"
              disabled={busy || reauth || !granted.has('gmail')}
              data-testid="google-sync-now"
              onClick={onSync}
            >
              {t('google.syncNow')}
            </button>
            <button
              type="button"
              className="btn"
              disabled={busy}
              data-testid="google-disconnect"
              onClick={async () => {
                const ok = await confirm({
                  ...question(t('google.confirmDisconnect')),
                  confirmLabel: t('google.disconnect'),
                })
                if (ok) onDisconnect()
              }}
            >
              {t('google.disconnect')}
            </button>
            {dialog}
          </div>
        </>
      )}
    </>
  )
}
