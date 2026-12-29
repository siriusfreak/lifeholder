import '../src/styles/tokens.css'
import '../src/styles/base.css'
import '../src/styles/components.css'
import type { Decorator, Preview } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router'
import { I18nProvider } from '../src/i18n/I18nProvider.tsx'
import { isLocale } from '../src/i18n/messages.ts'
import { KitRoot } from '../src/ui/kit/KitRoot.tsx'

// Every story renders the way the app mounts the kit: the app's I18nProvider (which gives React
// Aria its locale), a router and KitRoot (router bridge and toast region). Theme and density are
// set on <html>, as app/theme.tsx does, so popovers, menus and dialogs, which React Aria portals to
// <body>, follow them too. A story fixes them with `globals` (the Dark and Compact stories).
const withKit: Decorator = (Story, { globals }) => {
  const root = document.documentElement
  root.dataset.theme = globals.theme === 'dark' ? 'dark' : 'light'
  if (globals.density === 'compact') root.dataset.density = 'compact'
  else delete root.dataset.density
  const locale = isLocale(globals.locale) ? globals.locale : 'ru'
  return (
    <I18nProvider key={locale} initialLocale={locale} maskMoney={globals.privacy === 'on'}>
      <MemoryRouter>
        <KitRoot>
          <Story />
        </KitRoot>
      </MemoryRouter>
    </I18nProvider>
  )
}

const preview: Preview = {
  decorators: [withKit],
  tags: ['autodocs'],
  globalTypes: {
    theme: {
      description: 'Тема',
      toolbar: {
        title: 'Theme',
        icon: 'contrast',
        items: [
          { value: 'light', title: 'Light' },
          { value: 'dark', title: 'Dark' },
        ],
        dynamicTitle: true,
      },
    },
    density: {
      description: 'Плотность',
      toolbar: {
        title: 'Density',
        icon: 'component',
        items: [
          { value: 'comfortable', title: 'Comfortable' },
          { value: 'compact', title: 'Compact' },
        ],
        dynamicTitle: true,
      },
    },
    locale: {
      description: 'Язык',
      toolbar: {
        title: 'Locale',
        icon: 'globe',
        items: [
          { value: 'ru', title: 'Русский' },
          { value: 'en', title: 'English' },
        ],
        dynamicTitle: true,
      },
    },
    privacy: {
      description: 'Скрыть суммы',
      toolbar: {
        title: 'Privacy',
        icon: 'eye',
        items: [
          { value: 'off', title: 'Amounts shown' },
          { value: 'on', title: 'Amounts hidden' },
        ],
        dynamicTitle: true,
      },
    },
  },
  initialGlobals: { theme: 'light', density: 'comfortable', locale: 'ru', privacy: 'off' },
  parameters: {
    layout: 'padded',
    controls: { expanded: true },
    // The a11y addon runs axe on every story; in `npm run test:stories` a violation fails the
    // story's test.
    a11y: { test: 'error' },
  },
}

export default preview
