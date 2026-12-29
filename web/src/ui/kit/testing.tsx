// Test helper for the kit's own tests: the app's I18nProvider (which also gives React Aria its
// locale), a memory router and KitRoot (router bridge and toast region).
import { render } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { I18nProvider } from '../../i18n/I18nProvider.tsx'
import type { Locale } from '../../i18n/messages.ts'
import { KitRoot } from './KitRoot.tsx'

function Where() {
  const loc = useLocation()
  return <output data-testid="location">{loc.pathname}</output>
}

export function renderKit(
  ui: ReactNode,
  { locale = 'ru', path = '/' }: { locale?: Locale; path?: string } = {},
) {
  const user = userEvent.setup()
  const view = render(
    <I18nProvider initialLocale={locale}>
      <MemoryRouter initialEntries={[path]}>
        <KitRoot>
          <Routes>
            <Route path="*" element={ui} />
          </Routes>
          <Where />
        </KitRoot>
      </MemoryRouter>
    </I18nProvider>,
  )
  return { ...view, user }
}
