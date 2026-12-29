import './ErrorBoundary.css'
import { Component, type ErrorInfo, type ReactNode } from 'react'
import { isRouteErrorResponse, useRouteError } from 'react-router'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { NotFound } from './NotFound.tsx'

export function ErrorFallback({ onRetry }: { onRetry?: (() => void) | undefined }) {
  const t = useT(shellMessages)
  return (
    <section className="card" role="alert" data-testid="error-fallback">
      <h2>{t('error.title')}</h2>
      <p className="muted">{t('error.text')}</p>
      <div className="eb-actions">
        {onRetry && (
          <button type="button" className="btn pri" onClick={onRetry}>
            {t('error.retry')}
          </button>
        )}
        <button type="button" className="btn" onClick={() => window.location.reload()}>
          {t('error.reload')}
        </button>
      </div>
    </section>
  )
}

interface Props {
  children: ReactNode
  onError?: (error: unknown, info: ErrorInfo) => void
}

// Last-resort boundary around the router: anything thrown outside a route still gets a page.
export class ErrorBoundary extends Component<Props, { error: unknown }> {
  override state: { error: unknown } = { error: null }

  static getDerivedStateFromError(error: unknown) {
    return { error }
  }

  override componentDidCatch(error: unknown, info: ErrorInfo) {
    this.props.onError?.(error, info)
  }

  override render() {
    if (this.state.error !== null) {
      return (
        <main className="main">
          <ErrorFallback onRetry={() => this.setState({ error: null })} />
        </main>
      )
    }
    return this.props.children
  }
}

// errorElement for routes: keeps the shell (sidebar) and shows the fallback in the content area.
export function RouteError() {
  const error = useRouteError()
  if (isRouteErrorResponse(error) && error.status === 404) return <NotFound />
  return <ErrorFallback />
}
