import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import nlModule from './index.ts'

setupMswServer()

describe('the Dutch pack page', () => {
  it('shows the disclaimer in the interface language and in Dutch', async () => {
    renderApp({ modules: [nlModule], path: '/system/nl', locale: 'en' })
    expect(await screen.findByTestId('nl-disclaimer')).toHaveTextContent(
      'not tax, legal or financial advice',
    )
    const nl = screen.getByTestId('nl-disclaimer-nl')
    expect(nl).toHaveTextContent('geen belasting-, juridisch of financieel advies')
    expect(nl).toHaveAttribute('lang', 'nl')
    expect(screen.getByText(/Wet van Dam/)).toBeInTheDocument()
  })

  it('reads Russian', async () => {
    renderApp({ modules: [nlModule], path: '/system/nl' })
    expect(await screen.findByTestId('nl-disclaimer')).toHaveTextContent('Это не налоговая')
  })

  it('is shown only where the server runs the Dutch pack', () => {
    expect(nlModule.requires).toEqual(['nl'])
  })
})
