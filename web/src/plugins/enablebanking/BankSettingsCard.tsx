import './BankSettingsCard.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { BankService } from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import {
  BankConnect,
  ConsentChip,
  connectionStatus,
  consentTone,
  daysUntil,
  invalidateFinance,
  messages,
  RenewButton,
  useBankStatus,
  useErrorText,
  visibleBankConnections,
} from '../../modules/money/pluginApi.ts'
import { ConnectionIssue, SourceHealthLink } from '../../modules/syshealth/pluginApi.ts'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'

// Settings.dc.html "Мои подключения" row for Enable Banking (the enablebanking plugin's card;
// money keeps the linking, its texts and the accounts page): the caller's bank connections with
// their consent state, "Продлить" when a consent is about to end, and the way to link a bank.
// Connections are personal: the spouse never sees them.
export function BankSettingsCard() {
  const { confirm, dialog } = useConfirm()
  const t = useT(messages)
  const queryClient = useQueryClient()
  const errorText = useErrorText(t)
  const status = useBankStatus()
  const revoke = useMutation(BankService.method.deleteBankConnection, {
    onSettled: () => invalidateFinance(queryClient),
  })
  const s = status.data
  // One row per bank login (a re-login's predecessor is hidden).
  const conns = visibleBankConnections(s?.connections ?? [])
  return (
    <section className="card" aria-labelledby="bank-settings-title" data-testid="bank-settings">
      <h2 id="bank-settings-title">{t('settings.title')}</h2>
      {status.isError && (
        <div className="notice error" role="alert">
          {t('list.error', { reason: errorText(status.error) })}
        </div>
      )}
      {s && !s.configured && (
        <div className="row">
          <span className="grow muted small">{t('bank.notConfigured')}</span>
          <span className="chip gray">{t('settings.files')}</span>
        </div>
      )}
      {s?.configured && conns.length === 0 && (
        <div className="row">
          <span className="grow muted small">{t('settings.none')}</span>
          <Link className="btn pri" to="/money/accounts" data-testid="bank-settings-connect">
            {t('settings.connect')}
          </Link>
        </div>
      )}
      {conns.map((c) => {
        const validUntil = c.validUntil ? timestampDate(c.validUntil).toISOString() : ''
        const state = connectionStatus(c.status)
        const tone = consentTone(daysUntil(validUntil), state)
        return (
          <div className="row bank-settings-row" key={c.id} data-testid="bank-settings-row">
            <span className="grow">
              <b>{c.bankName}</b>
              <span className="muted xsmall bank-settings-accounts">
                {c.accounts.length === 0 ? t('settings.noAccounts') : c.accounts.join(' · ')}
              </span>
              {c.accounts.length > 0 && (
                <ConnectionIssue synced={!!c.lastSyncedAt} testId="bank-settings-issue" />
              )}
            </span>
            <ConsentChip validUntil={validUntil} status={state} t={t} />
            {tone !== 'teal' && <RenewButton t={t} bankName={c.bankName} country={c.country} />}
            {state === 'active' && (
              <button
                type="button"
                className="btn ghost"
                disabled={revoke.isPending}
                onClick={() =>
                  confirm({
                    ...question(t('bank.confirmRevoke')),
                    confirmLabel: t('bank.revoke'),
                    onConfirm: () => revoke.mutateAsync({ id: c.id }),
                  })
                }
              >
                {t('bank.revoke')}
              </button>
            )}
          </div>
        )
      })}
      {conns.length > 0 && <SourceHealthLink source="bank" />}
      {dialog}
      {revoke.isError && (
        <div className="notice error" role="alert">
          {errorText(revoke.error)}
        </div>
      )}
      {s?.configured && <BankConnect t={t} embedded />}
      <p className="muted xsmall bank-flush-bottom">
        {t('bank.privateHint')} <Link to="/money/accounts">{t('settings.manage')}</Link>
      </p>
    </section>
  )
}
