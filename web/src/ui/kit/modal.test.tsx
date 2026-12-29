import { screen, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { useListKeyboard } from '../useListKeyboard.ts'
import { useViewerKeys, type ViewerKeys } from '../viewer/hooks.ts'
import { Button } from './Button.tsx'
import { useConfirm } from './Dialog.tsx'
import { renderKit } from './testing.tsx'

// A page with the app's page-wide shortcuts and a delete question: while the question is open no
// key may reach the page behind it (the viewer went full screen on «f» and hid the dialog).
function Page({
  viewer,
  onMove,
  onOpen,
}: {
  viewer: ViewerKeys
  onMove: () => void
  onOpen: () => void
}) {
  const { confirm, dialog } = useConfirm()
  const [active, setActive] = useState<string | null>('a')
  useViewerKeys(viewer)
  useListKeyboard({
    ids: ['a', 'b'],
    activeId: active,
    onMove: (id) => {
      setActive(id)
      onMove()
    },
    onOpen,
  })
  return (
    <>
      <Button onPress={() => confirm({ title: 'Удалить копию?' })}>Удалить</Button>
      {dialog}
    </>
  )
}

describe('kit dialogs are modal for the page shortcuts', () => {
  it('marks the dialog aria-modal and keeps viewer and list keys off the page behind', async () => {
    const viewer = { fullscreen: vi.fn(), next: vi.fn(), rotate: vi.fn(), find: vi.fn() }
    const onMove = vi.fn()
    const onOpen = vi.fn()
    const { user } = renderKit(<Page viewer={viewer} onMove={onMove} onOpen={onOpen} />)

    // Without a dialog the shortcuts work.
    await user.keyboard('f')
    expect(viewer.fullscreen).toHaveBeenCalledTimes(1)
    await user.keyboard('j')
    expect(onMove).toHaveBeenCalledTimes(1)

    await user.click(screen.getByRole('button', { name: 'Удалить' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Удалить копию?' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Отмена' })).toHaveFocus())

    await user.keyboard('fr{ArrowRight}jko{Control>}f{/Control}')
    expect(viewer.fullscreen).toHaveBeenCalledTimes(1)
    expect(viewer.rotate).not.toHaveBeenCalled()
    expect(viewer.next).not.toHaveBeenCalled()
    expect(viewer.find).not.toHaveBeenCalled()
    expect(onMove).toHaveBeenCalledTimes(1)
    expect(onOpen).not.toHaveBeenCalled()
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
  })
})
