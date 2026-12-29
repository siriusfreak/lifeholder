import { useCallback } from 'react'
import {
  UNSTABLE_Toast as AriaToast,
  UNSTABLE_ToastContent as AriaToastContent,
  UNSTABLE_ToastQueue as AriaToastQueue,
  UNSTABLE_ToastRegion as AriaToastRegion,
  Button,
  Text,
} from 'react-aria-components'
import { flushSync } from 'react-dom'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon, type IconName } from '../icons.tsx'
import { kitMessages } from './messages.ts'
import './Toast.css'

export interface ToastAction {
  label: string
  onAction: () => void
}

export interface ToastContent {
  message: string
  // A second line («Claude · утвердила Анна»).
  detail?: string
  tone?: 'ok' | 'danger' | 'agent' | 'info'
  actions?: readonly ToastAction[]
}

const ICON: Record<NonNullable<ToastContent['tone']>, IconName> = {
  ok: 'check',
  danger: 'alert',
  agent: 'spark',
  info: 'info',
}

// One queue for the app: toast() from anywhere, <ToastRegion/> renders it once (KitRoot).
export const toastQueue = new AriaToastQueue<ToastContent>({
  maxVisibleToasts: 3,
  // React Aria's advice: commit the DOM change at once so its focus handling sees it.
  wrapUpdate: (fn) => flushSync(fn),
})

export interface ToastOptions {
  // ms; a toast with an action stays at least 5 s (time to reach the button), errors stay until
  // closed.
  timeout?: number
  onClose?: () => void
}

export function toast(content: ToastContent, opts: ToastOptions = {}): string {
  const fallback = content.tone === 'danger' ? undefined : content.actions?.length ? 10_000 : 5_000
  const timeout = opts.timeout ?? fallback
  const timed = timeout === undefined ? undefined : Math.max(timeout, content.actions ? 5_000 : 0)
  return toastQueue.add(content, {
    ...(timed === undefined ? {} : { timeout: timed }),
    ...(opts.onClose ? { onClose: opts.onClose } : {}),
  })
}

// The live region at the bottom centre (a landmark: F6 reaches it), newest toast on top.
export function ToastRegion({ queue = toastQueue }: { queue?: AriaToastQueue<ToastContent> }) {
  const t = useT(kitMessages)
  return (
    <AriaToastRegion queue={queue} aria-label={t('kit.notifications')} className="kit-toast-region">
      {({ toast: item }) => (
        <AriaToast toast={item} className="kit-toast" data-tone={item.content.tone}>
          <span className="kit-toast-icon" aria-hidden="true">
            <Icon name={ICON[item.content.tone ?? 'ok']} size={18} />
          </span>
          <AriaToastContent className="kit-toast-content">
            <Text slot="title">{item.content.message}</Text>
            {item.content.detail && (
              <Text slot="description" className="kit-toast-detail">
                {item.content.detail}
              </Text>
            )}
          </AriaToastContent>
          {item.content.actions?.map((a) => (
            <Button
              key={a.label}
              className="kit-toast-action"
              onPress={() => {
                a.onAction()
                queue.close(item.key)
              }}
            >
              {a.label}
            </Button>
          ))}
          <Button slot="close" className="kit-toast-close" aria-label={t('kit.close')}>
            <Icon name="x" size={16} />
          </Button>
          {item.timeout !== undefined && (
            <span
              className="kit-toast-timer"
              aria-hidden="true"
              style={{ animationDuration: `${item.timeout}ms` }}
            />
          )}
        </AriaToast>
      )}
    </AriaToastRegion>
  )
}

export interface UndoOptions {
  message: string
  detail?: string
  // Puts things back; called when «Отменить» is pressed.
  undo: () => void
  // Called when the toast goes away without an undo (a delete that commits only then).
  onExpire?: () => void
  timeout?: number
}

// useUndo shows «Удалено · Отменить» after an action that already happened (or that commits in
// onExpire): the undo is offered for 10 s by default.
export function useUndo(): (opts: UndoOptions) => string {
  const t = useT(kitMessages)
  return useCallback(
    ({ message, detail, undo, onExpire, timeout = 10_000 }: UndoOptions) => {
      let undone = false
      return toast(
        {
          message,
          ...(detail ? { detail } : {}),
          tone: 'ok',
          actions: [
            {
              label: t('kit.undo'),
              onAction: () => {
                undone = true
                undo()
              },
            },
          ],
        },
        { timeout, onClose: () => (undone ? undefined : onExpire?.()) },
      )
    },
    [t],
  )
}
