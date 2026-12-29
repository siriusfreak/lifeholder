import { screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { setAuthConfig } from '../api/authConfig.ts'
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
  routes: [{ path: 'alpha', element: <p>alpha page</p> }],
  eventKinds: {},
})

const demo = {
  mode: 'demo',
  login_url: '/auth/demo',
  logout_url: '/auth/logout',
  provider_name: '',
} as const

describe('DemoBanner', () => {
  afterEach(() => setAuthConfig(undefined))

  it('says demo mode on every page of a demo installation, with a way to switch member', async () => {
    setAuthConfig(demo)
    renderApp({ modules: [onlyModule], path: '/alpha', locale: 'en' })
    expect(await screen.findByText('alpha page')).toBeInTheDocument()
    const banner = screen.getByTestId('demo-banner')
    expect(banner).toHaveTextContent('Demo mode — synthetic data')
    expect(within(banner).getByRole('link', { name: 'Switch member' })).toHaveAttribute(
      'href',
      '/auth/logout',
    )
  })

  it('speaks Russian for a Russian member', async () => {
    setAuthConfig(demo)
    renderApp({ modules: [onlyModule], path: '/alpha', locale: 'ru' })
    expect(await screen.findByTestId('demo-banner')).toHaveTextContent(
      'Демо-режим — синтетические данные',
    )
  })

  it.each([
    ['proxy', '/oauth2/logout'],
    ['login', '/auth/logout'],
    ['dev', ''],
  ] as const)('is not there in %s mode', async (mode, logout) => {
    setAuthConfig({ mode, login_url: '', logout_url: logout, provider_name: '' })
    renderApp({ modules: [onlyModule], path: '/alpha', locale: 'en' })
    expect(await screen.findByText('alpha page')).toBeInTheDocument()
    expect(screen.queryByTestId('demo-banner')).toBeNull()
  })

  it('is not there before the server has said how people sign in', async () => {
    renderApp({ modules: [onlyModule], path: '/alpha', locale: 'en' })
    expect(await screen.findByText('alpha page')).toBeInTheDocument()
    expect(screen.queryByTestId('demo-banner')).toBeNull()
  })
})
