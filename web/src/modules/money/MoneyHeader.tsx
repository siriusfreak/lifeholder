import { useQuery } from '@connectrpc/connect-query'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { scopeSearch, useScope } from '../../app/scope.tsx'
import {
  type Account,
  AccountSource,
  ConnectionStatus,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Menu, type MenuItem } from '../../ui/Menu.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { invalidateFinance } from './financeApi.ts'
import { messages } from './i18n.ts'
import { AccountService, instant } from './queries.ts'
import { type T, useErrorText } from './shared.tsx'

export function syncable(a: Account): boolean {
  return (
    a.isMine &&
    a.source === AccountSource.ENABLEBANKING &&
    a.connectionStatus === ConnectionStatus.ACTIVE
  )
}

function latest(accounts: readonly Account[]): string | undefined {
  let max: string | undefined
  for (const a of accounts) {
    const at = instant(a.lastSyncedAt)?.toISOString()
    if (at && (!max || at > max)) max = at
  }
  return max
}

// Page header of Money.dc.html: the title with the sync state and «＋ Добавить данные ▾» (the
// sections are the hub's tabs in the shell header, app/HubTabs.tsx). Sync and import add data and are rare
// (sync runs daily on its own), so they share one secondary menu instead of a teal primary button.
export function MoneyHeader() {
  const t = useT(messages)
  const accountsApi = useRpcClient(AccountService)
  const queryClient = useQueryClient()
  const errorText = useErrorText(t)
  const { scope } = useScope()
  const search = scopeSearch(scope)
  const mine = useQuery(AccountService.method.listAccounts, { scope: listScope.mine })
  const accounts = mine.data?.accounts ?? []
  const linked = accounts.filter(syncable)

  // Manual sync: the person is present, so the server forwards their address to the bank and
  // the bank's daily limit for unattended access does not apply.
  const sync = useMutation({
    mutationFn: async () => {
      let imported = 0
      for (const a of linked) imported += (await accountsApi.syncAccount({ id: a.id })).imported
      return imported
    },
    onSettled: () => invalidateFinance(queryClient),
  })

  const problem = accounts.some((a) => a.isMine && a.lastSyncError)
  const items: MenuItem[] = [
    // A failed sync is something to act on, so inside the menu it is an item (it closes the menu
    // and takes you to the accounts), not a link in the header.
    ...(problem
      ? [
          {
            id: 'problem',
            label: t('sync.problem'),
            href: { pathname: '/money/accounts', search },
            testId: 'money-sync-problem-item',
            tone: 'amber',
          } satisfies MenuItem,
        ]
      : []),
    {
      id: 'sync',
      label: sync.isPending ? t('header.syncing') : t('add.sync'),
      hint: t('add.syncHint', { n: linked.length }),
      disabled: sync.isPending || linked.length === 0,
      disabledReason: linked.length === 0 ? t('header.noLinked') : undefined,
      testId: 'money-sync',
      onSelect: () => sync.mutate(),
    },
    {
      id: 'import',
      label: t('add.import'),
      href: { pathname: '/money/accounts', search, hash: 'import' },
      testId: 'money-import',
    },
    {
      id: 'connect',
      label: t('add.connect'),
      href: { pathname: '/system/settings', search, hash: 'connections' },
      testId: 'money-connect',
    },
  ]

  // Only rendered when there is something to say: an empty menu header drew a bare divider.
  const when = latest(accounts.filter(syncable))
  const updated = !problem && when ? <SyncUpdated t={t} when={when} /> : null
  return (
    <>
      <PageHeader title={t('nav.title')}>
        <div className="money-header-actions">
          <span className="money-sync-status">
            {problem ? (
              <Link className="xsmall sync-problem" to={{ pathname: '/money/accounts', search }}>
                {t('sync.problem')}
              </Link>
            ) : (
              updated
            )}
          </span>
          <Menu
            label={t('add.menu')}
            buttonText={t('add.menu')}
            icon="＋"
            items={items}
            header={updated ?? undefined}
            testId="add-data-menu"
          />
        </div>
      </PageHeader>
      {sync.isSuccess && (
        <div className="notice" role="status" data-testid="money-sync-result">
          {t('header.synced', { n: sync.data })}
        </div>
      )}
      {sync.isError && (
        <div className="notice error" role="alert" data-testid="money-sync-error">
          {t('header.syncFailed', { reason: errorText(sync.error) })}
        </div>
      )}
    </>
  )
}

// «обновлено 06:00»: today's syncs by time, older ones by date.
function SyncUpdated({ t, when }: { t: T; when: string }) {
  const { fmt } = useLocale()
  const today = new Date().toDateString() === new Date(when).toDateString()
  return (
    <span className="muted xsmall num" title={fmt.dateTime(when)}>
      {t('sync.updated', { when: today ? fmt.time(when) : fmt.date(when) })}
    </span>
  )
}
