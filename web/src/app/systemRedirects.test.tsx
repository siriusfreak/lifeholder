import { waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'

setupMswServer()

// Stage 8 «Система»: every older address of its pages — the module paths of before the hubs, the
// module ids, Settings' sections as paths and anchors, and the sections that left Settings for a
// page of their own (tokens → «Агенты», redaction → «Что видели модели», health → «Источники») —
// still lands on the page that has it now (PLAN §4: keep old URLs working).
const CASES: readonly (readonly [from: string, pathname: string, search?: string])[] = [
  ['/settings', '/system/settings'],
  ['/settings?section=notifications', '/system/settings', '?section=notifications'],
  ['/settings/notifications', '/system/settings', '?section=notifications'],
  ['/settings/household?x=1', '/system/settings', '?x=1&section=household'],
  ['/settings?google=linked', '/system/settings', '?google=linked'],
  ['/settings#mcp', '/system/agents'],
  ['/settings?section=mcp', '/system/agents'],
  ['/settings/mcp', '/system/agents'],
  ['/system/settings/mcp', '/system/agents'],
  ['/system/mcp', '/system/agents'],
  ['/mcp-tokens', '/system/agents'],
  ['/settings#redaction', '/system/llm-log'],
  ['/system/settings/redaction', '/system/llm-log'],
  ['/settings?section=sources', '/system/sources'],
  ['/health-sources', '/system/sources'],
  ['/syshealth', '/system/sources'],
  ['/system/syshealth', '/system/sources'],
  ['/system/health', '/system/sources'],
  ['/system/sources?source=gmail', '/system/sources', '?source=gmail'],
  ['/pipelines', '/system/automation'],
  ['/pipelines/proposals', '/system/automation/proposals'],
  ['/pipelines/runs', '/system/automation/runs'],
  ['/system/pipelines', '/system/automation'],
  ['/automation', '/system/automation'],
  ['/llm-log', '/system/llm-log'],
  ['/llmlog', '/system/llm-log'],
  ['/system/llmlog', '/system/llm-log'],
  ['/export', '/system/export'],
  ['/system/data', '/system/export'],
  ['/retention', '/system/retention'],
  ['/settings?section=export', '/system/export'],
  ['/system', '/system/settings'],
]

describe('old addresses of «Система»', () => {
  for (const [from, pathname, search = ''] of CASES) {
    it(`${from} → ${pathname}${search}`, async () => {
      const { router } = renderApp({ path: from })
      await waitFor(() => expect(router.state.location.pathname).toBe(pathname))
      expect(router.state.location.search).toBe(search)
    })
  }
})
