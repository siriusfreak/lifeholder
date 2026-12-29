import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { svcKey } from '../../../api/rpcKeys.ts'
import { NotifyService } from '../../../gen/lifeholder/notify/v1/notify_pb.ts'

export {
  ChannelKind,
  Detail,
  FeedKind,
  type GetNotifySettingsResponse,
  type NotifyChannel,
  NotifyDeliveryReason,
  NotifyDeliveryStatus,
  type NotifyFeed,
  NotifyMuteState,
  type NotifyPrefs,
  NotifyService,
} from '../../../gen/lifeholder/notify/v1/notify_pb.ts'

// useInvalidateNotify refreshes the caller's notification settings after a change.
export function useInvalidateNotify(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(NotifyService) }),
    [queryClient],
  )
}

/** Minutes after midnight → "HH:MM". */
export function toHHMM(minutes: number | null | undefined): string {
  if (minutes == null) return ''
  const h = Math.floor(minutes / 60)
  const m = minutes % 60
  return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`
}

// The quiet hours a channel form asks for: none, or a start and an end that differ (minutes after
// local midnight). undefined when switched on but incomplete or empty (start = end).
export function quietOf(
  on: boolean,
  start: number | null,
  end: number | null,
): { start: number; end: number } | null | undefined {
  if (!on) return null
  if (start == null || end == null || start === end) return undefined
  return { start, end }
}

// The default quiet hours when the person switches them on: 22:00–07:00.
export const QUIET_START = 22 * 60
export const QUIET_END = 7 * 60

/** The webcal:// form of a feed URL, which phones open straight in their calendar app. */
export function webcalURL(url: string): string {
  return url.replace(/^https?:\/\//, 'webcal://')
}

/** A topic as the server accepts it (an event kind or task.<producer>). */
export function validTopic(topic: string | null | undefined): topic is string {
  return typeof topic === 'string' && /^[a-z0-9_.]{1,80}$/.test(topic)
}

/** An ntfy topic as the server accepts it. */
export function validNtfyTopic(topic: string): boolean {
  return /^[A-Za-z0-9_-]{1,64}$/.test(topic.trim())
}
