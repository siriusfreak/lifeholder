import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { GetNotifySettingsResponseSchema } from '../../../gen/lifeholder/notify/v1/notify_pb.ts'
import { translate } from '../../../i18n/messages.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { createTestTransport } from '../../../test/transport.ts'
import { renderSection } from './harness.tsx'
import { kindName } from './Mutes.tsx'
import { mutesMessages } from './mutesI18n.ts'
import { NotificationsSection } from './NotificationsCard.tsx'
import {
  NotifyDeliveryReason,
  NotifyDeliveryStatus,
  NotifyMuteState,
  NotifyService,
} from './notify.ts'

setupMswServer()

type Settings = MessageInitShape<typeof GetNotifySettingsResponseSchema>

function settings(extra: Settings = {}): Settings {
  const base: Settings = {
    prefs: { events: true, due: true, leadDays: 3, digest: true },
    deliveries: [
      {
        id: '33333333-3333-4333-8333-333333333333',
        channelId: '11111111-1111-4111-8111-111111111111',
        reason: NotifyDeliveryReason.EVENT,
        status: NotifyDeliveryStatus.SKIPPED,
        statusCode: 'merged',
        topic: 'task.forecast.low',
        sendAfter: timestampFromDate(new Date('2026-11-21T08:00:00Z')),
      },
    ],
    ntfyDefaultServer: 'https://ntfy.sh',
    mutes: [
      {
        topic: 'subscription.price_changed',
        state: NotifyMuteState.MUTED,
        example: 'Netflix',
        updatedAt: timestampFromDate(new Date('2026-11-20T10:00:00Z')),
      },
    ],
    muteSuggestions: [
      { topic: 'task.finance.category_check', dismissed: 4, example: 'Kategorie prüfen' },
    ],
  }
  return Object.assign(base, extra)
}

function render(
  impl: Partial<ServiceImpl<typeof NotifyService>>,
  data: Settings = settings(),
  path?: string,
) {
  const transport = createTestTransport((r) =>
    r.service(NotifyService, { getNotifySettings: () => data, ...impl }),
  )
  return renderSection(<NotificationsSection />, { transport, ...(path ? { path } : {}) })
}

const stateName = (s: NotifyMuteState) => (s === NotifyMuteState.MUTED ? 'muted' : 'declined')

describe('calm notifications', () => {
  it('offers to mute what is always dismissed, lists mutes and unmutes', async () => {
    const calls: string[] = []
    const { user } = render({
      setNotifyMute: (req) => {
        calls.push(`SET ${req.topic} ${stateName(req.state)}`)
        return { notifyMute: { topic: req.topic, state: req.state } }
      },
      clearNotifyMute: (req) => {
        calls.push(`CLEAR ${req.topic}`)
        return {}
      },
    })
    const box = await screen.findByTestId('notify-mutes')
    const suggestion = await within(box).findByTestId('notify-mute-suggestion')
    expect(suggestion).toHaveTextContent('Задачи: finance · category check')
    expect(suggestion).toHaveTextContent('4')
    expect(suggestion).toHaveTextContent('Kategorie prüfen')
    expect(within(box).getByTestId('notify-mute')).toHaveTextContent('Подписка подорожала')
    expect(within(box).getByTestId('notify-mute')).toHaveTextContent('не присылается')

    await user.click(within(suggestion).getByTestId('notify-mute-accept'))
    await user.click(within(box).getByTestId('notify-unmute'))
    await waitFor(() =>
      expect(calls).toEqual([
        'SET task.finance.category_check muted',
        'CLEAR subscription.price_changed',
      ]),
    )
    // The log names a push folded into another one.
    expect(screen.getByTestId('notify-log')).toHaveTextContent('объединено')
  })

  it('declines a suggestion', async () => {
    const calls: string[] = []
    const { user } = render({
      setNotifyMute: (req) => {
        calls.push(`${req.topic} ${stateName(req.state)}`)
        return { notifyMute: { topic: req.topic, state: req.state } }
      },
    })
    const suggestion = await screen.findByTestId('notify-mute-suggestion')
    await user.click(within(suggestion).getByTestId('notify-mute-decline'))
    await waitFor(() => expect(calls).toEqual(['task.finance.category_check declined']))
  })

  it('confirms the one-tap mute a push opened and drops the parameter', async () => {
    const calls: string[] = []
    const { user, router } = render(
      {
        setNotifyMute: (req) => {
          calls.push(`${req.topic} ${stateName(req.state)}`)
          return { notifyMute: { topic: req.topic, state: req.state } }
        },
      },
      settings({ mutes: [], muteSuggestions: [] }),
      '/system/settings?mute=task.dunning.letter',
    )
    const confirm = await screen.findByTestId('notify-mute-confirm')
    expect(confirm).toHaveTextContent('Задачи: dunning · letter')
    await user.click(within(confirm).getByTestId('notify-mute-confirm-yes'))
    await waitFor(() => expect(calls).toEqual(['task.dunning.letter muted']))
    await waitFor(() => expect(router.state.location.search).toBe(''))
    expect(await screen.findByTestId('notify-mute-done')).toBeInTheDocument()
  })

  it('does not ask again for a kind already muted', async () => {
    render({}, settings(), '/system/settings?mute=subscription.price_changed')
    await screen.findByTestId('notify-mutes')
    expect(screen.queryByTestId('notify-mute-confirm')).toBeNull()
  })

  it('ignores a malformed topic in the link', async () => {
    render({}, settings({ mutes: [], muteSuggestions: [] }), '/system/settings?mute=Bad%20Topic')
    await screen.findByTestId('notify-mutes')
    expect(screen.getByTestId('notify-mutes-none')).toHaveTextContent('Ничего не отключено.')
    expect(screen.queryByTestId('notify-mute-confirm')).toBeNull()
  })

  it('names kinds in both languages', () => {
    const t = (locale: 'ru' | 'en') => (key: string, vars?: Record<string, string | number>) =>
      translate(mutesMessages, locale, key as never, vars)
    expect(kindName(t('en'), 'task.user')).toBe('To-dos your spouse added')
    expect(kindName(t('en'), 'subscription.charged_twice')).toBe('Charged twice')
    expect(kindName(t('ru'), 'task.utilities.readings')).toBe('Задачи: utilities · readings')
    expect(kindName(t('en'), 'some.other_kind')).toBe('some.other kind')
  })
})
