import { useMutation } from '@connectrpc/connect-query'
import { useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { mutesMessages } from './mutesI18n.ts'
import s from './notify.module.css'
import {
  type GetNotifySettingsResponse,
  NotifyMuteState,
  NotifyService,
  useInvalidateNotify,
  validTopic,
} from './notify.ts'

type T = TFunction<MessageKey<typeof mutesMessages>>

const NAMED = new Set([
  'task',
  'task.user',
  'task.action',
  'tax.deadline_upcoming',
  'finance.consent_expiring',
  'subscription.cancellation_due',
  'subscription.price_changed',
  'subscription.charge_missing',
  'subscription.charged_twice',
])

// kindName names a topic: the known ones by name, a module's to-do by its producer
// ("task.finance.debit_alert" → «Задачи: finance · debit alert»).
export function kindName(t: T, topic: string): string {
  if (NAMED.has(topic)) return t(`kind.${topic}` as MessageKey<typeof mutesMessages>)
  if (topic.startsWith('task.')) {
    const name = topic.slice(5).split('.').join(' · ').replaceAll('_', ' ')
    return t('kind.taskOf', { name })
  }
  return topic.replaceAll('_', ' ')
}

// The calm part of the notifications: suggestions to mute what the person always dismisses, the
// muted kinds, and the confirmation a push's «mute this kind» button opens
// (/settings?mute=<topic>#notifications).
export function Mutes({ data }: { data: GetNotifySettingsResponse }) {
  const t = useT(mutesMessages)
  const invalidate = useInvalidateNotify()
  const errorText = useDescribeError()
  const [params, setParams] = useSearchParams()
  const asked = params.get('mute')
  const [doneKind, setDoneKind] = useState<string | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  const mutes = data.mutes
  const suggestions = data.muteSuggestions
  const set = useMutation(NotifyService.method.setNotifyMute, { onSettled: invalidate })
  const clear = useMutation(NotifyService.method.clearNotifyMute, { onSettled: invalidate })
  const confirm =
    validTopic(asked) && !mutes.some((m) => m.topic === asked && m.state === NotifyMuteState.MUTED)
  const dropParam = () => {
    const next = new URLSearchParams(params)
    next.delete('mute')
    setParams(next, { replace: true })
  }

  useEffect(() => {
    if (confirm) ref.current?.scrollIntoView?.({ block: 'center' })
  }, [confirm])

  return (
    <div ref={ref} className={s.group} data-testid="notify-mutes">
      <div className={s.groupHead}>
        <h3 className={s.groupTitle}>{t('mutes.title')}</h3>
      </div>
      <p className={s.lead}>{t('mutes.intro')}</p>
      {confirm && asked && (
        <div
          className={s.ask}
          role="alertdialog"
          aria-label={t('mutes.confirm', { kind: kindName(t, asked) })}
          data-testid="notify-mute-confirm"
        >
          <span className={s.grow}>{t('mutes.confirm', { kind: kindName(t, asked) })}</span>
          <div className={s.buttons}>
            <Button
              size="sm"
              variant="pri"
              isDisabled={set.isPending}
              onPress={() =>
                set.mutate(
                  { topic: asked, state: NotifyMuteState.MUTED },
                  {
                    onSuccess: () => {
                      setDoneKind(kindName(t, asked))
                      dropParam()
                    },
                  },
                )
              }
              data-testid="notify-mute-confirm-yes"
            >
              {t('mutes.mute')}
            </Button>
            <Button size="sm" variant="ghost" onPress={dropParam}>
              {t('mutes.cancel')}
            </Button>
          </div>
        </div>
      )}
      {doneKind && (
        <p className={s.done} role="status" data-testid="notify-mute-done">
          {t('mutes.done', { kind: doneKind })}
        </p>
      )}
      {mutes.length === 0 && suggestions.length === 0 ? (
        <p className={s.lead} data-testid="notify-mutes-none">
          {t('mutes.none')}
        </p>
      ) : (
        <ul className={s.items}>
          {suggestions.map((m) => (
            <li className={s.item} key={`s-${m.topic}`} data-testid="notify-mute-suggestion">
              <div className={s.itemMain}>
                <b className={s.name}>{kindName(t, m.topic)}</b>
                <p className={s.meta}>
                  {t('mutes.suggest', { n: m.dismissed })}
                  {m.example ? ` · ${t('mutes.example', { label: m.example })}` : ''}
                </p>
              </div>
              <div className={s.actions}>
                <Button
                  size="sm"
                  isDisabled={set.isPending}
                  onPress={() => set.mutate({ topic: m.topic, state: NotifyMuteState.MUTED })}
                  data-testid="notify-mute-accept"
                >
                  {t('mutes.mute')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={set.isPending}
                  onPress={() => set.mutate({ topic: m.topic, state: NotifyMuteState.DECLINED })}
                  data-testid="notify-mute-decline"
                >
                  {t('mutes.decline')}
                </Button>
              </div>
            </li>
          ))}
          {mutes.map((m) => {
            const muted = m.state === NotifyMuteState.MUTED
            return (
              <li className={s.item} key={m.topic} data-testid="notify-mute">
                <div className={s.itemMain}>
                  <div className={s.itemTitle}>
                    <span className={s.name}>{kindName(t, m.topic)}</span>
                    <Chip tone={muted ? 'warn' : 'neutral'}>
                      {t(muted ? 'mutes.muted' : 'mutes.declined')}
                    </Chip>
                  </div>
                  {m.example && (
                    <p className={s.meta}>{t('mutes.example', { label: m.example })}</p>
                  )}
                </div>
                <div className={s.actions}>
                  <Button
                    size="sm"
                    variant="ghost"
                    isDisabled={clear.isPending}
                    onPress={() => clear.mutate({ topic: m.topic })}
                    data-testid="notify-unmute"
                  >
                    {t(muted ? 'mutes.unmute' : 'mutes.forget')}
                  </Button>
                </div>
              </li>
            )
          })}
        </ul>
      )}
      {(set.error || clear.error) && (
        <p className={s.error} role="alert">
          {errorText(set.error ?? clear.error)}
        </p>
      )}
    </div>
  )
}

// logCode is the short word for a skipped push folded into another or muted.
export function logCode(t: T, code: string | null | undefined): string | null {
  if (code === 'merged') return t('log.merged')
  if (code === 'muted') return t('log.muted')
  return null
}
