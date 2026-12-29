import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { expect } from 'vitest'

// The kit's ConfirmDialog (ui/kit/Dialog.tsx) as a test sees it: an alertdialog named by its
// question (and described by the rest of the text, when `description` is given). confirmIn presses
// the confirm button and waits for the dialog to close; cancelIn presses «Отмена».
export async function confirmIn(
  user: UserEvent,
  name: string | RegExp,
  button: string | RegExp,
  description?: string | RegExp,
) {
  const dialog = await screen.findByRole('alertdialog', { name })
  if (description !== undefined) expect(dialog).toHaveAccessibleDescription(description)
  await user.click(within(dialog).getByRole('button', { name: button }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
}

export async function cancelIn(user: UserEvent, name: string | RegExp) {
  const dialog = await screen.findByRole('alertdialog', { name })
  await user.click(within(dialog).getByRole('button', { name: 'Отмена' }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
}
