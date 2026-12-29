import { screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { type AuthConfig, setAuthConfig } from '../api/authConfig.ts'
import { defineMessages } from '../i18n/messages.ts'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import { defineModule } from './module.ts'

setupMswServer()

const onlyModule = defineModule({
  id: 'alpha',
  messages: defineMessages({ ru: { 'nav.title': 'Альфа' }, en: { 'nav.title': 'Alpha' } }),
  navLabelKey: 'nav.title',
  icon: 'doc',
  order: 1,
  hub: 'money',
  scope: 'scoped',
  path: '/alpha',
  routes: [{ path: 'alpha', element: <p>alpha</p> }],
  eventKinds: {},
})

async function openProfile() {
  const { user } = renderApp({ modules: [onlyModule], path: '/alpha', locale: 'en' })
  await user.click(await screen.findByRole('button', { name: /^Profile: / }))
  return screen.findByRole('dialog', { name: /^Profile: / })
}

const base: AuthConfig = {
  mode: 'proxy',
  login_url: '',
  logout_url: '',
  provider_name: 'Example ID',
}

describe('ProfileMenu sign-out', () => {
  afterEach(() => setAuthConfig(undefined))

  it('goes to the proxy logout path before the server has answered', async () => {
    const menu = await openProfile()
    expect(within(menu).getByRole('link', { name: /Sign out/ })).toHaveAttribute(
      'href',
      '/oauth2/logout',
    )
  })

  it('goes to the logout path the proxy has (AUTH_PROXY_LOGOUT_URL)', async () => {
    setAuthConfig({ ...base, logout_url: '/oauth2/sign_out' })
    const menu = await openProfile()
    expect(within(menu).getByRole('link', { name: /Sign out/ })).toHaveAttribute(
      'href',
      '/oauth2/sign_out',
    )
  })

  it('goes to /auth/logout when the app signs people in itself', async () => {
    setAuthConfig({ ...base, mode: 'login', login_url: '/auth/login', logout_url: '/auth/logout' })
    const menu = await openProfile()
    expect(within(menu).getByRole('link', { name: /Sign out/ })).toHaveAttribute(
      'href',
      '/auth/logout',
    )
  })

  it('has no sign-out in dev mode', async () => {
    setAuthConfig({ ...base, mode: 'dev', provider_name: '' })
    const menu = await openProfile()
    expect(within(menu).queryByRole('link', { name: /Sign out/ })).toBeNull()
    expect(within(menu).getByTestId('profile-connections')).toBeInTheDocument()
  })
})
