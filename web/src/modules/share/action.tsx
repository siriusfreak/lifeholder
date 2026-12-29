import { lazy, Suspense, useState } from 'react'
import type { SummaryKind } from '../../gen/lifeholder/share/v1/share_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { messages } from './i18n.ts'
import type { PickedDoc } from './view.ts'

const ShareDrawer = lazy(() => import('./ShareDrawer.tsx'))

export type { PickedDoc } from './view.ts'

// «Поделиться…» as an action of another page (a document, the documents' selection, the
// Notfallordner): the drawer of a new link, opened with what that page holds. The drawer and its
// form code load with the first opening.
export function ShareLauncher({
  open,
  onClose,
  documents,
  summaryKind,
}: {
  open: boolean
  onClose: () => void
  documents?: readonly PickedDoc[]
  summaryKind?: SummaryKind
}) {
  if (!open) return null
  return (
    <Suspense fallback={null}>
      <ShareDrawer
        open={open}
        onClose={onClose}
        {...(documents ? { documents } : {})}
        {...(summaryKind !== undefined ? { summaryKind } : {})}
      />
    </Suspense>
  )
}

// The «Поделиться…» button with its drawer.
export function ShareButton({
  documents,
  summaryKind,
  size = 'sm',
  testId = 'share-open',
}: {
  documents?: readonly PickedDoc[]
  summaryKind?: SummaryKind
  size?: 'sm' | 'md'
  testId?: string
}) {
  const t = useT(messages)
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button
        size={size}
        icon={<Icon name="link" size={14} />}
        onPress={() => setOpen(true)}
        data-testid={testId}
      >
        {t('drawer.title')}
      </Button>
      <ShareLauncher
        open={open}
        onClose={() => setOpen(false)}
        {...(documents ? { documents } : {})}
        {...(summaryKind !== undefined ? { summaryKind } : {})}
      />
    </>
  )
}
