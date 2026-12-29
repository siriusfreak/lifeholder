import { type FormEvent, type ReactNode, useId, useRef } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Drawer, drawerMode, useViewportWidth } from '../Drawer.tsx'
import { Icon, type IconName } from '../icons.tsx'
import { Button } from './Button.tsx'
import { Kbd } from './Kbd.tsx'
import { kitMessages } from './messages.ts'
import './FormDrawer.css'

export interface FormDrawerProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  // What is being added or changed («Подписка», «Долг»), above the title.
  kind?: string
  icon?: IconName
  // The form's submit; ⌘/Ctrl+↵ submits from anywhere in it. While submitting is set, or while
  // the promise it returns is pending, a second submit (⌘↵ held or pressed twice) is dropped.
  onSubmit: (e?: FormEvent) => unknown
  submitLabel?: string
  submitting?: boolean
  // A form-wide error (the server refused), above the buttons.
  error?: ReactNode
  // Left of the buttons («Удалить…»).
  footerStart?: ReactNode
  width?: number
  testId?: string
  children: ReactNode
}

// The drawer of a form (PLAN §2.4 RecordDrawer/FormDrawer, shell/dialogs.html): adding a record or
// changing several of its fields at once, in place of the inline forms and <details> of the old
// pages. Always over the page (overlay, a bottom sheet on a phone), so it also sits above a docked
// record drawer; the footer holds Отмена and the primary button with its ⌘↵ hint. J/K of the list
// behind it stop while it is open ([data-form-drawer]).
export function FormDrawer({
  open,
  onClose,
  title,
  kind,
  icon,
  onSubmit,
  submitLabel,
  submitting,
  error,
  footerStart,
  width = 480,
  testId,
  children,
}: FormDrawerProps) {
  const t = useT(kitMessages)
  const titleId = useId()
  const formId = useId()
  const phone = drawerMode(useViewportWidth(), 'overlay') === 'sheet'
  // Set from the submit until its promise settles: the parent's submitting prop arrives a render
  // later, too late for a key repeat.
  const pending = useRef(false)
  const submit = (e?: FormEvent) => {
    if (submitting || pending.current) return
    const r = onSubmit(e)
    if (r instanceof Promise) {
      pending.current = true
      const done = () => {
        pending.current = false
      }
      r.then(done, done)
    }
  }
  return (
    <Drawer
      open={open}
      onClose={onClose}
      labelledBy={titleId}
      side={phone ? 'bottom' : 'right'}
      mode="overlay"
      width={width}
      {...(testId ? { testId } : {})}
      header={
        <div className="kit-form-drawer-head" data-form-drawer="">
          {kind && (
            <span className="kit-form-drawer-kind">
              {icon && <Icon name={icon} size={16} />}
              {kind}
            </span>
          )}
          <h2 id={titleId} className="kit-form-drawer-title">
            {title}
          </h2>
        </div>
      }
      footer={
        // Wraps: the actions of footerStart go to a line of their own when the row is too narrow
        // (a phone, or four buttons), Отмена and the primary button always stay together.
        <div className="kit-form-drawer-foot">
          {footerStart && <span className="kit-form-drawer-start">{footerStart}</span>}
          <span className="kit-form-drawer-end">
            <Button onPress={onClose}>{t('kit.cancel')}</Button>
            <Button
              variant="pri"
              type="submit"
              form={formId}
              isDisabled={submitting === true}
              data-testid={testId ? `${testId}-save` : undefined}
              aria-keyshortcuts="Meta+Enter Control+Enter"
            >
              {submitLabel ?? t('kit.form.save')}
              {/* The shortcut is announced by aria-keyshortcuts, not read as part of the name. */}
              {!phone && (
                <span aria-hidden="true">
                  <Kbd keys={['⌘', '↵']} />
                </span>
              )}
            </Button>
          </span>
        </div>
      }
    >
      <form
        id={formId}
        className="kit-form-drawer-form"
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          submit(e)
        }}
        onKeyDown={(e) => {
          if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
            e.preventDefault()
            submit()
          }
        }}
      >
        {children}
        {error && (
          <div className="notice error" role="alert">
            {error}
          </div>
        )}
      </form>
    </Drawer>
  )
}

// FormRow puts two short fields side by side (amount and period); one column on a phone.
export function FormRow({ children }: { children: ReactNode }) {
  return <div className="kit-form-drawer-row">{children}</div>
}
