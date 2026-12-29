import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import type { CreateNotifyFeedResponse } from '../../../gen/lifeholder/notify/v1/notify_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Button, ButtonLink } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../../ui/kit/Dialog.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { notifyMessages } from './notificationsI18n.ts'
import s from './notify.module.css'
import {
  FeedKind,
  type NotifyFeed,
  NotifyService,
  useInvalidateNotify,
  webcalURL,
} from './notify.ts'

// Calendar feed links (ICS): «Мои» or «Общие». A link is the person's secret: its URL is shown once,
// right after it is made (copy it, or open it in the calendar app), afterwards only its last
// characters; a link that leaked is revoked and a new one made.
export function Feeds({ feeds }: { feeds: readonly NotifyFeed[] }) {
  const t = useT(notifyMessages)
  const { fmt } = useLocale()
  const invalidate = useInvalidateNotify()
  const errorText = useDescribeError(notifyMessages)
  const [created, setCreated] = useState<CreateNotifyFeedResponse | null>(null)
  const create = useMutation(NotifyService.method.createNotifyFeed, {
    onSuccess: (f) => setCreated(f),
    onSettled: invalidate,
  })
  const revoke = useMutation(NotifyService.method.revokeNotifyFeed, { onSettled: invalidate })
  const { confirm, dialog } = useConfirm()
  return (
    <div className={s.group} data-testid="notify-feeds">
      <div className={s.groupHead}>
        <h3 className={s.groupTitle}>{t('feeds.title')}</h3>
      </div>
      <p className={s.lead}>{t('feeds.intro')}</p>
      <div className={s.buttons}>
        <Button
          size="sm"
          icon={<Icon name="plus" size={16} />}
          isDisabled={create.isPending}
          onPress={() => create.mutate({ feed: FeedKind.MINE })}
          data-testid="notify-feed-new-mine"
        >
          {t('feeds.newMine')}
        </Button>
        <Button
          size="sm"
          icon={<Icon name="plus" size={16} />}
          isDisabled={create.isPending}
          onPress={() => create.mutate({ feed: FeedKind.HOUSEHOLD })}
          data-testid="notify-feed-new-household"
        >
          {t('feeds.newHousehold')}
        </Button>
      </div>
      {created && <CreatedFeed created={created} onDone={() => setCreated(null)} />}
      {feeds.length > 0 && (
        <ul className={s.items}>
          {feeds.map((f) => (
            <li className={s.item} key={f.id} data-testid={`notify-feed-${f.id}`}>
              <div className={s.itemMain}>
                <div className={s.itemTitle}>
                  {f.feed === FeedKind.HOUSEHOLD ? (
                    <Chip tone="info">{t('feeds.household')}</Chip>
                  ) : (
                    <Chip tone="private">{t('feeds.mine')}</Chip>
                  )}
                  <span className={s.num}>{t('feeds.row', { hint: f.tokenHint })}</span>
                </div>
                <p className={s.meta}>
                  {f.lastUsedAt
                    ? t('feeds.used', { when: fmt.dateTime(timestampDate(f.lastUsedAt)) })
                    : t('feeds.never')}
                </p>
              </div>
              <div className={s.actions}>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={revoke.isPending}
                  data-testid="notify-feed-revoke"
                  onPress={() =>
                    confirm({
                      ...question(t('feeds.confirmRevoke')),
                      confirmLabel: t('feeds.revoke'),
                      onConfirm: () => revoke.mutateAsync({ id: f.id }),
                    })
                  }
                >
                  {t('feeds.revoke')}
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {dialog}
      <p className={s.lead}>{t('feeds.phone')}</p>
      {create.error && (
        <p className={s.error} role="alert">
          {errorText(create.error)}
        </p>
      )}
    </div>
  )
}

function CreatedFeed({
  created,
  onDone,
}: {
  created: CreateNotifyFeedResponse
  onDone: () => void
}) {
  const t = useT(notifyMessages)
  const [copied, setCopied] = useState(false)
  const canCopy = typeof navigator !== 'undefined' && Boolean(navigator.clipboard)
  return (
    <div className={s.secret} role="status" data-testid="notify-feed-created">
      <TextField
        label={t('feeds.created')}
        value={created.url}
        isReadOnly
        mono
        onFocus={(e) => (e.target as HTMLInputElement).select()}
        data-testid="notify-feed-url"
      />
      <div className={s.buttons}>
        {canCopy && (
          <Button
            size="sm"
            onPress={() => {
              void navigator.clipboard.writeText(created.url).then(() => setCopied(true))
            }}
          >
            {copied ? t('feeds.copied') : t('feeds.copy')}
          </Button>
        )}
        <ButtonLink size="sm" href={webcalURL(created.url)} data-testid="notify-feed-webcal">
          {t('feeds.open')}
        </ButtonLink>
        <Button size="sm" variant="ghost" onPress={onDone}>
          {t('feeds.done')}
        </Button>
      </div>
    </div>
  )
}
