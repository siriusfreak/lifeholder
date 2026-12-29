import type { ReactNode } from 'react'
import { Dialog as AriaDialog, Heading, Modal, ModalOverlay } from 'react-aria-components'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { IconButton } from './Button.tsx'
import { kitMessages } from './messages.ts'
import './Sheet.css'

export interface SheetProps {
  title: string
  isOpen: boolean
  onOpenChange: (open: boolean) => void
  children: ReactNode | ((close: () => void) => ReactNode)
}

// A modal panel that rises from the bottom of a phone screen (ds.css .drawer--sheet with its
// handle), a centred panel on a wider screen: the «Ещё» sheet of the bottom bar, quick add. Focus
// moves in and is trapped, Esc, the scrim and the close button close it, focus returns to what
// opened it. Like Dialog it sets aria-modal, so the page's own shortcuts stand down while it is
// open.
const markModal = (el: HTMLElement | null) => el?.setAttribute('aria-modal', 'true')

export function Sheet({ title, isOpen, onOpenChange, children }: SheetProps) {
  const t = useT(kitMessages)
  return (
    <ModalOverlay
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      isDismissable
      className="kit-sheet-overlay"
    >
      <Modal className="kit-sheet-modal">
        <AriaDialog ref={markModal} className="kit-sheet">
          {({ close }) => (
            <>
              <div className="kit-sheet-handle" aria-hidden="true" />
              <div className="kit-sheet-head">
                <Heading slot="title" className="kit-sheet-title">
                  {title}
                </Heading>
                <IconButton
                  label={t('kit.close')}
                  icon={<Icon name="x" size={18} />}
                  onPress={close}
                />
              </div>
              <div className="kit-sheet-body">
                {typeof children === 'function' ? children(close) : children}
              </div>
            </>
          )}
        </AriaDialog>
      </Modal>
    </ModalOverlay>
  )
}
