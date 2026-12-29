import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { type ReactNode, useId } from 'react'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Icon } from '../../../ui/icons.tsx'
import { Card } from '../../../ui/kit/Card.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { QueryState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { Select } from '../../../ui/kit/Select.tsx'
import { Switch } from '../../../ui/kit/Toggle.tsx'
import { Channels } from './Channels.tsx'
import { Feeds } from './Feeds.tsx'
import { logCode, Mutes } from './Mutes.tsx'
import { mutesMessages } from './mutesI18n.ts'
import { notifyMessages } from './notificationsI18n.ts'
import s from './notify.module.css'
import {
  type GetNotifySettingsResponse,
  NotifyDeliveryReason,
  NotifyDeliveryStatus,
  type NotifyPrefs,
  NotifyService,
  useInvalidateNotify,
} from './notify.ts'

type T = TFunction<MessageKey<typeof notifyMessages>>

const LEAD_DAYS = [1, 2, 3, 5, 7, 14, 30]

// Settings → «Уведомления»: what to push, the caller's push channels (ntfy, webhook) with a test
// send, the calm mode (mutes), calendar feed links and the latest sends. Everything is the
// caller's own (the server answers only theirs): the partner never sees it.
//
// NotificationsSection is the section's content without a frame or heading: the Settings page
// puts it in its «Уведомления» card (anchor #notifications, which a push's «mute this kind» link
// opens with ?mute=<topic>).
export function NotificationsSection() {
  const settings = useQuery(NotifyService.method.getNotifySettings, {})
  return (
    <div className={s.section} data-testid="notify-settings">
      <QueryState query={settings} loading={<Skeleton rows={4} />} inline>
        {(data) => <Body data={data} />}
      </QueryState>
    </div>
  )
}

// NotificationsCard is the section in a card of its own, with its heading and anchor.
export function NotificationsCard() {
  const t = useT(notifyMessages)
  return (
    <div id="notifications">
      <Card title={t('title')}>
        <NotificationsSection />
      </Card>
    </div>
  )
}

function Body({ data }: { data: GetNotifySettingsResponse }) {
  const t = useT(notifyMessages)
  return (
    <>
      <p className={s.banner}>
        <Icon name="info" size={16} />
        <span>{t('banner')}</span>
      </p>
      {data.prefs && <Prefs t={t} prefs={data.prefs} />}
      <Channels
        channels={data.channels}
        allowedHosts={data.allowedHosts}
        defaultServer={data.ntfyDefaultServer}
      />
      <Mutes data={data} />
      <Feeds feeds={data.feeds} />
      <Log t={t} data={data} />
    </>
  )
}

// A settings row: the label and its hint on the left, the control on the right (above each other on
// a phone).
function SetRow({
  label,
  hint,
  children,
}: {
  label: ReactNode
  hint?: ReactNode
  children: (labelId: string) => ReactNode
}) {
  const id = useId()
  return (
    <div className={s.setRow}>
      <div className={s.setLabel}>
        <span id={id} className={s.setName}>
          {label}
        </span>
        {hint && <span className={s.setHint}>{hint}</span>}
      </div>
      <div className={s.setControl}>{children(id)}</div>
    </div>
  )
}

function Prefs({ t, prefs }: { t: T; prefs: NotifyPrefs }) {
  const invalidate = useInvalidateNotify()
  const errorText = useDescribeError(notifyMessages)
  const save = useMutation(NotifyService.method.saveNotifyPrefs, { onSettled: invalidate })
  const current = save.isPending && save.variables ? save.variables : prefs
  const set = (patch: Partial<Pick<NotifyPrefs, 'events' | 'due' | 'leadDays' | 'digest'>>) =>
    save.mutate({
      events: current.events ?? false,
      due: current.due ?? false,
      leadDays: current.leadDays ?? 3,
      digest: current.digest ?? false,
      ...patch,
    })
  const lead = current.leadDays ?? 3
  return (
    <div className={s.group} data-testid="notify-prefs">
      <div className={s.groupHead}>
        <h3 className={s.groupTitle}>{t('prefs.title')}</h3>
      </div>
      <div className={s.rows}>
        <div className={s.row}>
          <Switch
            isSelected={current.events ?? false}
            description={t('prefs.eventsHint')}
            onChange={(v) => set({ events: v })}
            data-testid="notify-pref-events"
          >
            {t('prefs.events')}
          </Switch>
        </div>
        <div className={s.row}>
          <Switch
            isSelected={current.due ?? false}
            description={t('prefs.dueHint', { n: lead })}
            onChange={(v) => set({ due: v })}
            data-testid="notify-pref-due"
          >
            {t('prefs.due')}
          </Switch>
        </div>
        <SetRow label={t('prefs.lead')} hint={t('prefs.leadHint')}>
          {(labelId) => (
            <Select<number>
              aria-labelledby={labelId}
              value={lead}
              isDisabled={!(current.due ?? false)}
              onChange={(v) => v !== null && set({ leadDays: v })}
              options={LEAD_DAYS.map((n) => ({ id: n, label: t('prefs.days', { n }) }))}
              data-testid="notify-pref-lead"
            />
          )}
        </SetRow>
        <div className={s.row}>
          <Switch
            isSelected={current.digest ?? false}
            description={t('prefs.digestHint')}
            onChange={(v) => set({ digest: v })}
            data-testid="notify-pref-digest"
          >
            {t('prefs.digest')}
          </Switch>
        </div>
      </div>
      {save.error && (
        <p className={s.error} role="alert">
          {errorText(save.error)}
        </p>
      )}
    </div>
  )
}

const REASON: Record<NotifyDeliveryReason, MessageKey<typeof notifyMessages> | null> = {
  [NotifyDeliveryReason.UNSPECIFIED]: null,
  [NotifyDeliveryReason.EVENT]: 'log.reason.event',
  [NotifyDeliveryReason.DUE]: 'log.reason.due',
  [NotifyDeliveryReason.DUE_TODAY]: 'log.reason.due_today',
  [NotifyDeliveryReason.DIGEST]: 'log.reason.digest',
  [NotifyDeliveryReason.TEST]: 'log.reason.test',
}

const STATUS: Record<NotifyDeliveryStatus, MessageKey<typeof notifyMessages> | null> = {
  [NotifyDeliveryStatus.UNSPECIFIED]: null,
  [NotifyDeliveryStatus.PENDING]: 'log.status.pending',
  [NotifyDeliveryStatus.SENT]: 'log.status.sent',
  [NotifyDeliveryStatus.SKIPPED]: 'log.status.skipped',
  [NotifyDeliveryStatus.FAILED]: 'log.status.failed',
}

function Log({ t, data }: { t: T; data: GetNotifySettingsResponse }) {
  const { fmt } = useLocale()
  const tm = useT(mutesMessages)
  if (data.deliveries.length === 0) return null
  const labels = new Map(data.channels.map((c) => [c.id, c.label]))
  return (
    <details className={s.log} data-testid="notify-log">
      <summary className={s.logSummary}>{t('log.title')}</summary>
      <ul className={s.items}>
        {data.deliveries.map((d) => {
          const reason = REASON[d.reason]
          const status = STATUS[d.status]
          const when = d.sentAt ?? d.sendAfter
          return (
            <li className={s.logRow} key={d.id}>
              <span className={s.grow}>
                {reason ? t(reason) : '—'} · {labels.get(d.channelId) ?? '—'}
              </span>
              <Chip
                tone={
                  d.status === NotifyDeliveryStatus.SENT
                    ? 'ok'
                    : d.status === NotifyDeliveryStatus.FAILED
                      ? 'danger'
                      : 'neutral'
                }
                {...(d.statusCode ? { title: d.statusCode } : {})}
              >
                {logCode(tm, d.statusCode) ?? (status ? t(status) : '—')}
              </Chip>
              {when && <span className={s.meta}>{fmt.dateTime(timestampDate(when))}</span>}
            </li>
          )
        })}
      </ul>
    </details>
  )
}
