import { type ReactNode, useCallback, useId, useRef, useState } from 'react'
import {
  Dialog as AriaDialog,
  DialogTrigger,
  Heading,
  Modal,
  ModalOverlay,
} from 'react-aria-components'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Button } from './Button.tsx'
import './Dialog.css'
import { kitMessages } from './messages.ts'

export { DialogTrigger }

export interface DialogProps {
  title: string
  description?: ReactNode
  // A round icon left of the title (ds.css .dialog-ico); danger tints it.
  icon?: ReactNode
  tone?: 'default' | 'danger'
  size?: 'sm' | 'md'
  // alertdialog: a question that must be answered; a click on the scrim does not dismiss it.
  role?: 'dialog' | 'alertdialog'
  // Controlled; inside a <DialogTrigger> the trigger opens it.
  isOpen?: boolean
  onOpenChange?: (open: boolean) => void
  children?: ReactNode | ((close: () => void) => ReactNode)
  footer?: (close: () => void) => ReactNode
}

// A modal dialog: focus moves in and is trapped, Esc and the scrim close it (not an alertdialog),
// focus returns to what opened it. Title and description name and describe it.
// React Aria hides the rest of the page instead of setting aria-modal, but the app's page-wide
// shortcuts (viewer keys, list keys, ⌘K, Esc to go back) stand down only while an
// [aria-modal="true"] element exists, so the dialog sets it: no key reaches the page behind it.
const markModal = (el: HTMLElement | null) => el?.setAttribute('aria-modal', 'true')

export function Dialog({
  title,
  description,
  icon,
  tone = 'default',
  size = 'md',
  role = 'dialog',
  isOpen,
  onOpenChange,
  children,
  footer,
}: DialogProps) {
  const descriptionId = useId()
  const open = isOpen === undefined ? {} : { isOpen }
  const change = onOpenChange ? { onOpenChange } : {}
  return (
    <ModalOverlay
      {...open}
      {...change}
      isDismissable={role === 'dialog'}
      className="kit-dialog-overlay"
    >
      <Modal className="kit-dialog-modal" data-size={size}>
        <AriaDialog
          ref={markModal}
          role={role}
          className="kit-dialog"
          {...(description ? { 'aria-describedby': descriptionId } : {})}
        >
          {({ close }) => (
            <>
              <div className="kit-dialog-head">
                {icon && (
                  <span className="kit-dialog-icon" data-tone={tone} aria-hidden="true">
                    {icon}
                  </span>
                )}
                <div className="kit-dialog-titles">
                  <Heading slot="title" className="kit-dialog-title">
                    {title}
                  </Heading>
                  {description && (
                    <div id={descriptionId} className="kit-dialog-description">
                      {description}
                    </div>
                  )}
                </div>
              </div>
              {children !== undefined && (
                <div className="kit-dialog-body">
                  {typeof children === 'function' ? children(close) : children}
                </div>
              )}
              {footer && <div className="kit-dialog-foot">{footer(close)}</div>}
            </>
          )}
        </AriaDialog>
      </Modal>
    </ModalOverlay>
  )
}

export interface ConfirmOptions {
  title: string
  message?: ReactNode
  // The verb on the confirm button; «Удалить» for a danger dialog, «Подтвердить» otherwise.
  confirmLabel?: string
  cancelLabel?: string
  tone?: 'default' | 'danger'
  icon?: ReactNode
}

// question splits a one-line confirm text («Удалить канал «SMS»? Это нельзя отменить.») into the
// dialog's title (the question, up to the first «?» outside quotes, so a name with «?» in it stays
// whole) and message (the rest), so the texts written for window.confirm read as the v2 dialog
// without a second key per language.
export function question(text: string): { title: string; message?: string } {
  let depth = 0
  let straight = false
  for (let i = 0; i < text.length; i++) {
    const c = text[i]
    if (c === '«') depth++
    else if (c === '»') depth = Math.max(0, depth - 1)
    else if (c === '"') straight = !straight
    else if (c === '?' && depth === 0 && !straight) {
      const rest = text.slice(i + 1).trim()
      return rest ? { title: text.slice(0, i + 1), message: rest } : { title: text }
    }
  }
  return { title: text }
}

export interface ConfirmDialogProps extends ConfirmOptions {
  isOpen: boolean
  onOpenChange: (open: boolean) => void
  // May return a promise: the confirm button shows it is busy, the dialog closes when it resolves
  // and stays open with the reason when it rejects.
  onConfirm: () => unknown
}

// The question before a destructive or irreversible action (replaces window.confirm). Focus
// starts on «Отмена», so Enter right after opening never deletes.
export function ConfirmDialog({
  title,
  message,
  confirmLabel,
  cancelLabel,
  tone = 'danger',
  icon,
  isOpen,
  onOpenChange,
  onConfirm,
}: ConfirmDialogProps) {
  const t = useT(kitMessages)
  const errorText = useDescribeError()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const change = (open: boolean) => {
    if (pending) return
    if (!open) setError(null)
    onOpenChange(open)
  }
  return (
    <Dialog
      role="alertdialog"
      size="sm"
      title={title}
      description={message}
      icon={icon}
      tone={tone}
      isOpen={isOpen}
      onOpenChange={change}
      footer={(close) => (
        <>
          {error && (
            <p className="kit-dialog-error" role="alert">
              {error}
            </p>
          )}
          <Button variant="ghost" autoFocus isDisabled={pending} onPress={close}>
            {cancelLabel ?? t('kit.cancel')}
          </Button>
          <Button
            variant={tone === 'danger' ? 'danger' : 'pri'}
            isPending={pending}
            onPress={async () => {
              setError(null)
              setPending(true)
              try {
                await onConfirm()
                setPending(false)
                onOpenChange(false)
              } catch (err) {
                setPending(false)
                setError(errorText(err))
              }
            }}
          >
            {confirmLabel ?? t(tone === 'danger' ? 'kit.delete' : 'kit.confirm')}
          </Button>
        </>
      )}
    />
  )
}

// useConfirm is window.confirm as a dialog: `if (await confirm({…})) remove()`. Render `dialog`
// once in the component. With `onConfirm` (say `() => remove.mutateAsync()`) the dialog stays open
// while it runs, closes when it resolves (then the promise gives true) and shows the reason when it
// rejects, so a failed delete is said where it was asked for.
export interface UseConfirmOptions extends ConfirmOptions {
  onConfirm?: () => unknown
}

export function useConfirm(): {
  confirm: (opts: UseConfirmOptions) => Promise<boolean>
  dialog: ReactNode
} {
  const [opts, setOpts] = useState<UseConfirmOptions | null>(null)
  const resolveRef = useRef<((ok: boolean) => void) | null>(null)
  const confirm = useCallback(
    (o: UseConfirmOptions) =>
      new Promise<boolean>((resolve) => {
        resolveRef.current?.(false)
        resolveRef.current = resolve
        setOpts(o)
      }),
    [],
  )
  const settle = (ok: boolean) => {
    resolveRef.current?.(ok)
    resolveRef.current = null
    setOpts(null)
  }
  const dialog = opts && (
    <ConfirmDialog
      {...opts}
      isOpen
      onOpenChange={(open) => {
        if (!open) settle(false)
      }}
      // Without an action of its own the answer is given at once: no busy state flashes on the
      // button (React Aria would announce it, labelled by a button that is gone a moment later).
      onConfirm={
        opts.onConfirm
          ? async () => {
              await opts.onConfirm?.()
              settle(true)
            }
          : () => settle(true)
      }
    />
  )
  return { confirm, dialog }
}
