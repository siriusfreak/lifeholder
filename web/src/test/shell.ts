import { screen, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'

// Shell controls for page tests, by role and name (owner decision fe-test_selectors).

// Whose data, from the header's Мои / Общие / Все switcher.
// The header's controls load in their own chunk, so the helper waits for them.
export async function chooseScope(user: UserEvent, name: RegExp | string) {
  const group = await screen.findByRole('radiogroup', { name: /Чьи данные|Whose data/ })
  await user.click(within(group).getByRole('radio', { name }))
}

// The language, from the profile menu (the only place it lives, PLAN §2.2).
export async function switchLanguage(user: UserEvent, name: 'English' | 'Русский') {
  await user.click(await screen.findByRole('button', { name: /^(Профиль|Profile): / }))
  const dialog = await screen.findByRole('dialog', { name: /^(Профиль|Profile): / })
  await user.click(within(dialog).getByRole('radio', { name }))
  await user.keyboard('{Escape}')
}

// A tab of the current hub by its label.
export function hubTab(name: RegExp | string): HTMLElement {
  const bar = screen.getByRole('navigation', { name: /^(Разделы|Sections): / })
  return within(bar).getByRole('link', { name })
}
