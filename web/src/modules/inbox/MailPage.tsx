import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useCallback, useState } from 'react'
import { Navigate, useLocation } from 'react-router'
import type { OpenRef, RecordKindName } from '../../app/links.ts'
import { usePageScopeMode } from '../../app/nav.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { InboxHeader } from '../../components/inbox/InboxHeader.tsx'
import {
  AccountStatus,
  BackfillStatus,
  Capability,
  type GoogleAccount,
  MailService,
  type MailSummary,
} from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { useListKeyboard } from '../../ui/useListKeyboard.ts'
import { messages } from './i18n.ts'
import { EmailPane, ExtractionPane } from './MailDetail.tsx'
import { EmailList, ExtractionList } from './MailList.tsx'
import s from './mail.module.css'
import { parseMonth } from './mailDates.ts'
import { iso, type Key, type T } from './parts.tsx'
import { isExtractionView, legacyInboxTarget, type MailView, VIEWS } from './views.ts'

const schema = {
  view: param.oneOf(VIEWS, 'triage'),
  open: param.open(),
  // ?month=2026-10: the list starts at the end of that month (the month jumper).
  month: param.string({ max: 7 }),
}

// «Входящие → Почта» (papers/inbox-mail.html): the list on the left — the caller's own mail or
// what was found in it, under day headings — and the message or entity on the right, opened with
// ?open=email:<id> / ?open=mail_extraction:<id> (J/K walk the list). On a phone the two stack: the
// open record takes the screen with a way back. An old address (/inbox/receipts, ?email=, ?tab=)
// is rewritten first.
export function MailPage() {
  const { pathname, search, hash } = useLocation()
  const legacy = legacyInboxTarget(pathname, search)
  if (legacy !== null) return <Navigate to={`${legacy}${hash}`} replace />
  return <Mail />
}

const COUNT: Partial<Record<MailView, keyof Omit<MailSummary, '$typeName' | '$unknown'>>> = {
  triage: 'triage',
  receipts: 'receipts',
  orders: 'orders',
  offers: 'offers',
  invoices: 'invoices',
}

function Mail() {
  const t = useT(messages)
  const [st, set] = useUrlState(schema)
  const view = st.view
  const extractions = isExtractionView(view)
  // Mail is strictly private (§9.11): the header's scope applies to what was found in it, which
  // its owner may share; the mail lists get the fixed «Только мои».
  usePageScopeMode(extractions ? 'scoped' : 'private')
  const google = useQuery(MailService.method.getGoogleAccount, {})
  const summary = useQuery(MailService.method.getMailSummary, {})
  const account = google.data?.account
  const kind: RecordKindName = extractions ? 'mail_extraction' : 'email'
  const open: OpenRef | null = st.open
  const selected = open && open.kind === kind ? open.id : null
  const [ids, setIds] = useState<readonly string[]>([])
  const select = useCallback(
    (id: string) => set({ open: { kind, id } }, { replace: open !== null }),
    [kind, open, set],
  )
  useListKeyboard({ ids, activeId: selected, onMove: select, onOpen: select })
  const month = parseMonth(st.month || null)
  const listProps = {
    t,
    view,
    month,
    onMonth: (m: string | null) => set({ month: m ?? '', open: null }),
    selected,
    onSelect: select,
    onIds: setIds,
  }
  const back = () => set({ open: null })
  const linked = account?.linked === true
  return (
    <div className={s.page}>
      <InboxHeader>
        <SyncButton t={t} account={account} />
      </InboxHeader>
      <GoogleNotice t={t} account={account} />
      {/* Six lists do not fit a phone's width: the row scrolls sideways on its own. */}
      <div className={s.views}>
        <SegmentedControl
          label={t('view.label')}
          size="sm"
          options={VIEWS.map((v) => {
            const field = COUNT[v]
            const n = field ? summary.data?.summary?.[field] : undefined
            return { value: v, label: t(`tab.${v}` as Key), ...(n ? { count: n } : {}) }
          })}
          value={view}
          onChange={(v) => set({ view: v, open: null, month: '' })}
        />
      </div>
      <div className={s.frame}>
        <div className={s.split} data-open={open ? '' : undefined}>
          <div className={s.listCol}>
            {extractions ? (
              <ExtractionList {...listProps} />
            ) : google.isPending ? null : linked || !account ? (
              <EmailList {...listProps} />
            ) : null}
          </div>
          <div className={s.detailCol}>
            {open?.kind === 'email' ? (
              <EmailPane key={open.id} t={t} id={open.id} onBack={back} />
            ) : open?.kind === 'mail_extraction' ? (
              <ExtractionPane key={open.id} t={t} id={open.id} onBack={back} />
            ) : (
              <section
                className={s.pane}
                aria-label={t('pane.message')}
                data-testid="mail-detail-empty"
              >
                <p className={s.empty}>{t(extractions ? 'mail.xDetailNone' : 'mail.detailNone')}</p>
                <p className={s.hint}>{t('md.keys')}</p>
              </section>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}

// «почта проверена в 09:40 · Проверить сейчас» while Gmail is linked.
function SyncButton({ t, account }: { t: T; account: GoogleAccount | undefined }) {
  const { fmt } = useLocale()
  const sync = useMutation(MailService.method.syncGoogle)
  if (!account?.linked) return null
  return (
    <>
      {account.lastSyncAt && (
        <span className={s.stamp}>
          {t('page.checked', { when: fmt.dateTime(iso(account.lastSyncAt)) })}
        </span>
      )}
      <Button
        size="sm"
        icon={<Icon name="refresh" size={14} />}
        isDisabled={sync.isPending}
        onPress={() => sync.mutate({})}
        data-testid="mail-sync"
      >
        {t('page.sync')}
      </Button>
      {sync.isSuccess && (
        <span className={s.stamp} role="status">
          {t('page.synced')}
        </span>
      )}
    </>
  )
}

const CAP_NAME: Readonly<Record<Capability, string>> = {
  [Capability.UNSPECIFIED]: '',
  [Capability.GMAIL]: 'gmail',
  [Capability.DRIVE]: 'drive',
  [Capability.CALENDAR]: 'calendar',
}

// The consent flow is a top-level navigation (Google's screen, then /api/google/callback).
function connectHref(caps: readonly Capability[]): string {
  return `/api/google/connect?scopes=${caps.map((c) => CAP_NAME[c]).join(',')}`
}

// Connect / reconnect prompts and the first year's download above the lists.
function GoogleNotice({ t, account }: { t: T; account: GoogleAccount | undefined }) {
  if (!account) return null
  if (!account.linked) {
    return (
      <section className={s.notice} data-testid="mail-connect">
        <h2 className={s.noticeTitle}>{t('mail.connectTitle')}</h2>
        <p className={s.sub}>{t('mail.connectText')}</p>
        <div className={s.actions}>
          {account.configured && (
            <a className={s.connect} href={connectHref([Capability.GMAIL])}>
              {t('mail.connect')}
            </a>
          )}
          <ButtonLink size="sm" variant="ghost" href="/system/settings?section=connections">
            {t('mail.settings')}
          </ButtonLink>
        </div>
      </section>
    )
  }
  if (account.status === AccountStatus.NEEDS_REAUTH) {
    const caps = account.capabilities.length > 0 ? account.capabilities : [Capability.GMAIL]
    return (
      <div className={s.alert} role="alert" data-testid="mail-reauth">
        <span>{t('mail.reauth')}</span>
        <a className={s.connect} href={connectHref(caps)}>
          {t('mail.reconnect')}
        </a>
      </div>
    )
  }
  if (account.backfillStatus === BackfillStatus.RUNNING) {
    return (
      <div className={s.info} role="status" data-testid="mail-backfill">
        {t('mail.backfill', { n: account.backfillCount ?? 0 })}
      </div>
    )
  }
  return null
}
