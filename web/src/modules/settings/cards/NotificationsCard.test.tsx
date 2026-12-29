import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AppError } from '../../../gen/lifeholder/common/v1/errors_pb.ts'
import type {
  GetNotifySettingsResponseSchema,
  NotifyChannelSchema,
} from '../../../gen/lifeholder/notify/v1/notify_pb.ts'
import { cancelIn, confirmIn } from '../../../test/confirm.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { createTestTransport, rpcError } from '../../../test/transport.ts'
import { renderSection } from './harness.tsx'
import { NotificationsSection } from './NotificationsCard.tsx'
import {
  ChannelKind,
  Detail,
  FeedKind,
  NotifyDeliveryReason,
  NotifyDeliveryStatus,
  NotifyService,
  quietOf,
  toHHMM,
  webcalURL,
} from './notify.ts'

setupMswServer()

type Settings = MessageInitShape<typeof GetNotifySettingsResponseSchema>
type Impl = Partial<ServiceImpl<typeof NotifyService>>

const CH = '11111111-1111-4111-8111-111111111111'
const FEED = '22222222-2222-4222-8222-222222222222'

const channel: MessageInitShape<typeof NotifyChannelSchema> = {
  id: CH,
  kind: ChannelKind.NTFY,
  label: 'Телефон Анны',
  targetHint: 'ntfy.sh · …x9z',
  enabled: true,
  detail: Detail.FULL,
  quietStart: 22 * 60,
  quietEnd: 7 * 60,
  createdAt: timestampFromDate(new Date('2026-11-20T10:00:00Z')),
}

function settings(extra: Settings = {}): Settings {
  const base: Settings = {
    prefs: { events: true, due: true, leadDays: 3, digest: true },
    channels: [channel],
    feeds: [
      {
        id: FEED,
        feed: FeedKind.HOUSEHOLD,
        tokenHint: 'Ab3x',
        createdAt: timestampFromDate(new Date('2026-11-20T10:00:00Z')),
      },
    ],
    deliveries: [
      {
        id: '33333333-3333-4333-8333-333333333333',
        channelId: CH,
        reason: NotifyDeliveryReason.DUE,
        status: NotifyDeliveryStatus.SENT,
        sendAfter: timestampFromDate(new Date('2026-11-21T08:00:00Z')),
        sentAt: timestampFromDate(new Date('2026-11-21T08:00:01Z')),
      },
    ],
    allowedHosts: ['hooks.example.test'],
    ntfyDefaultServer: 'https://ntfy.sh',
  }
  return Object.assign(base, extra)
}

function render(impl: Impl, data: Settings = settings(), path?: string) {
  const transport = createTestTransport((r) =>
    r.service(NotifyService, { getNotifySettings: () => data, ...impl }),
  )
  return renderSection(<NotificationsSection />, { transport, ...(path ? { path } : {}) })
}

async function typeTime(user: UserEvent, field: HTMLElement, hhmm: string) {
  const [h] = within(field).getAllByRole('spinbutton')
  await user.click(h as HTMLElement)
  await user.keyboard(hhmm)
}

afterEach(() => vi.restoreAllMocks())

describe('NotificationsSection', () => {
  it('lists channels and sends a test message', async () => {
    const tested: string[] = []
    const { user } = render({
      testNotifyChannel: (req) => {
        tested.push(req.id)
        return { sent: true }
      },
    })
    const row = await screen.findByTestId(`notify-channel-${CH}`)
    expect(row).toHaveTextContent('Телефон Анны')
    expect(row).toHaveTextContent('тихие часы 22:00–07:00')
    // The target itself is never shown, only its hint.
    expect(row).toHaveTextContent('ntfy.sh · …x9z')
    await user.click(within(row).getByTestId('notify-test'))
    expect(await within(row).findByTestId('notify-test-result')).toHaveTextContent('отправлено')
    expect(tested).toEqual([CH])
    expect(screen.getByTestId('notify-log')).toHaveTextContent('срок')
    expect(screen.getByTestId('notify-log')).toHaveTextContent('Телефон Анны')
  })

  it('says a failed test send with its code', async () => {
    const { user } = render({ testNotifyChannel: () => ({ sent: false, code: 'http_401' }) })
    const row = await screen.findByTestId(`notify-channel-${CH}`)
    await user.click(within(row).getByTestId('notify-test'))
    expect(await within(row).findByTestId('notify-test-result')).toHaveTextContent(
      'не дошло: http_401',
    )
  })

  it('adds an ntfy channel with its topic and quiet hours', async () => {
    const created: unknown[] = []
    const { user } = render(
      {
        createNotifyChannel: (req) => {
          created.push({
            kind: req.kind,
            label: req.label,
            detail: req.detail,
            quietStart: req.quietStart,
            quietEnd: req.quietEnd,
            ntfyTopic: req.ntfyTopic,
            ntfyServer: req.ntfyServer,
            ntfyToken: req.ntfyToken,
          })
          return { notifyChannel: { ...channel, label: req.label } }
        },
      },
      settings({ channels: [] }),
    )
    expect(await screen.findByTestId('notify-no-channels')).toBeInTheDocument()
    await user.click(screen.getByTestId('notify-add'))
    const form = await screen.findByTestId('notify-add-form')
    await user.type(within(form).getByRole('textbox', { name: 'Название' }), 'Телефон')
    await user.type(within(form).getByRole('textbox', { name: /Топик/ }), 'bad topic!')
    await user.click(within(form).getByRole('switch', { name: /Тихие часы/ }))
    await user.click(screen.getByTestId('notify-add-form-save'))
    // The topic is checked before anything is sent.
    expect(await within(form).findByText(/Только латиница/)).toBeInTheDocument()
    expect(created).toEqual([])

    const topic = within(form).getByRole('textbox', { name: /Топик/ })
    await user.clear(topic)
    await user.type(topic, 'lh-reminders-8f2k')
    await typeTime(user, screen.getByTestId('notify-add-quiet-from'), '2230')
    await user.click(screen.getByTestId('notify-add-form-save'))
    await waitFor(() =>
      expect(created).toEqual([
        {
          kind: ChannelKind.NTFY,
          label: 'Телефон',
          detail: Detail.FULL,
          quietStart: 22 * 60 + 30,
          quietEnd: 7 * 60,
          ntfyTopic: 'lh-reminders-8f2k',
          ntfyServer: undefined,
          ntfyToken: undefined,
        },
      ]),
    )
    await waitFor(() => expect(screen.queryByTestId('notify-add-form')).toBeNull())
  })

  it('says when a webhook host is not allowed', async () => {
    const urls: string[] = []
    const { user } = render(
      {
        createNotifyChannel: (req) => {
          urls.push(req.webhookUrl ?? '')
          throw rpcError(AppError.HOST_NOT_ALLOWED, 'host_not_allowed')
        },
      },
      settings({ channels: [] }),
    )
    await screen.findByTestId('notify-no-channels')
    await user.click(screen.getByTestId('notify-add'))
    const form = await screen.findByTestId('notify-add-form')
    await user.click(within(form).getByRole('radio', { name: 'вебхук' }))
    expect(form).toHaveTextContent('Разрешённые хосты: hooks.example.test')
    await user.type(within(form).getByRole('textbox', { name: 'Название' }), 'Home Assistant')
    await user.type(
      within(form).getByRole('textbox', { name: 'URL вебхука' }),
      'https://evil.test/hook',
    )
    await user.click(screen.getByTestId('notify-add-form-save'))
    expect(await within(form).findByRole('alert')).toHaveTextContent('этот хост не разрешён')
    expect(urls).toEqual(['https://evil.test/hook'])
  })

  it('changes a channel in its drawer and switches it off', async () => {
    const updates: unknown[] = []
    const { user } = render({
      updateNotifyChannel: (req) => {
        updates.push({
          label: req.label,
          enabled: req.enabled,
          detail: req.detail,
          quietStart: req.quietStart,
          quietEnd: req.quietEnd,
        })
        return { notifyChannel: channel }
      },
    })
    const row = await screen.findByTestId(`notify-channel-${CH}`)
    await user.click(within(row).getByRole('switch', { name: 'Присылать на этот канал' }))
    await waitFor(() =>
      expect(updates).toEqual([
        {
          label: 'Телефон Анны',
          enabled: false,
          detail: Detail.FULL,
          quietStart: 1320,
          quietEnd: 420,
        },
      ]),
    )

    await user.click(within(row).getByTestId('notify-edit'))
    const form = await screen.findByTestId('notify-edit-form')
    expect(form).toHaveTextContent('ntfy.sh · …x9z')
    const label = within(form).getByRole('textbox', { name: 'Название' })
    await user.clear(label)
    await user.type(label, 'Телефон')
    await user.click(within(form).getByRole('switch', { name: /Тихие часы/ }))
    await user.click(screen.getByTestId('notify-edit-form-save'))
    await waitFor(() => expect(updates).toHaveLength(2))
    expect(updates[1]).toEqual({
      label: 'Телефон',
      enabled: true,
      detail: Detail.FULL,
      quietStart: undefined,
      quietEnd: undefined,
    })
  })

  it('creates a feed link once and revokes a feed', async () => {
    const revoked: string[] = []
    const created: FeedKind[] = []
    const { user } = render({
      createNotifyFeed: (req) => {
        created.push(req.feed)
        return {
          feed: {
            id: '44444444-4444-4444-8444-444444444444',
            feed: FeedKind.MINE,
            tokenHint: 'Zz9q',
          },
          url: 'https://lifeholder.test/ics/abcdefghijZz9q.ics',
        }
      },
      revokeNotifyFeed: (req) => {
        revoked.push(req.id)
        return {}
      },
    })
    const feeds = await screen.findByTestId('notify-feeds')
    expect(feeds).toHaveTextContent('ссылка …Ab3x')
    expect(feeds).toHaveTextContent('общие')
    await user.click(within(feeds).getByTestId('notify-feed-new-mine'))
    const shown = await within(feeds).findByTestId('notify-feed-created')
    expect(within(shown).getByRole('textbox')).toHaveValue(
      'https://lifeholder.test/ics/abcdefghijZz9q.ics',
    )
    expect(within(shown).getByTestId('notify-feed-webcal')).toHaveAttribute(
      'href',
      'webcal://lifeholder.test/ics/abcdefghijZz9q.ics',
    )
    expect(created).toEqual([FeedKind.MINE])
    // Once acknowledged, the URL is gone for good.
    await user.click(within(shown).getByRole('button', { name: 'Готово, сохранено' }))
    expect(screen.queryByText(/abcdefghij/)).toBeNull()

    await user.click(
      within(screen.getByTestId(`notify-feed-${FEED}`)).getByRole('button', { name: 'Отозвать' }),
    )
    await confirmIn(
      user,
      'Отозвать ссылку?',
      'Отозвать',
      'Календари, подписанные на неё, перестанут обновляться.',
    )
    expect(revoked).toEqual([FEED])
  })

  it('deletes a channel only after the dialog is confirmed', async () => {
    const deleted: string[] = []
    const { user } = render({
      deleteNotifyChannel: (req) => {
        deleted.push(req.id)
        return {}
      },
    })
    const row = await screen.findByTestId(`notify-channel-${CH}`)
    const del = within(row).getByRole('button', { name: 'Удалить' })
    await user.click(del)
    await cancelIn(user, 'Удалить канал «Телефон Анны»?')
    expect(deleted).toEqual([])
    await user.click(del)
    await confirmIn(user, 'Удалить канал «Телефон Анны»?', 'Удалить')
    expect(deleted).toEqual([CH])
  })

  it('saves what to push', async () => {
    const saved: unknown[] = []
    const { user } = render({
      saveNotifyPrefs: (req) => {
        const p = { events: req.events, due: req.due, leadDays: req.leadDays, digest: req.digest }
        saved.push(p)
        return { notifyPrefs: p }
      },
    })
    const prefs = await screen.findByTestId('notify-prefs')
    await user.click(within(prefs).getByRole('switch', { name: /Сводка на неделю/ }))
    await waitFor(() =>
      expect(saved).toEqual([{ events: true, due: true, leadDays: 3, digest: false }]),
    )
    await user.click(within(prefs).getByRole('button', { name: /За сколько дней/ }))
    await user.click(await screen.findByRole('option', { name: '7 дн.' }))
    await waitFor(() => expect(saved).toHaveLength(2))
    expect(saved[1]).toMatchObject({ leadDays: 7 })
  })

  it('says when the settings cannot be loaded', async () => {
    render({
      getNotifySettings: () => {
        throw rpcError(AppError.INTERNAL, 'internal')
      },
    })
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(screen.queryByTestId('notify-prefs')).toBeNull()
  })
})

describe('notify helpers', () => {
  it('converts quiet hours', () => {
    expect(toHHMM(7 * 60 + 5)).toBe('07:05')
    expect(toHHMM(null)).toBe('')
    expect(quietOf(false, 1320, 420)).toBeNull()
    expect(quietOf(true, 1320, null)).toBeUndefined()
    expect(quietOf(true, 420, 420)).toBeUndefined()
    expect(quietOf(true, 1320, 420)).toEqual({ start: 1320, end: 420 })
    expect(webcalURL('https://a.test/ics/x.ics')).toBe('webcal://a.test/ics/x.ics')
  })
})
