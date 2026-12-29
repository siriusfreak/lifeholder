import type { DescService } from '@bufbuild/protobuf'
import type { ServiceImpl } from '@connectrpc/connect'
import { ActionsService } from '../gen/lifeholder/actions/v1/actions_pb.ts'
import { CommentService } from '../gen/lifeholder/comments/v1/comments_pb.ts'
import { Visibility } from '../gen/lifeholder/common/v1/scope_pb.ts'
import { ForecastService } from '../gen/lifeholder/forecast/v1/forecast_pb.ts'
import { HistoryService } from '../gen/lifeholder/history/v1/history_pb.ts'
import { HomeService } from '../gen/lifeholder/home/v1/home_pb.ts'
import { LlmLogService, RedactionClass } from '../gen/lifeholder/llmlog/v1/llmlog_pb.ts'
import { TokenService } from '../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { NotifyService } from '../gen/lifeholder/notify/v1/notify_pb.ts'
import { PipelineService } from '../gen/lifeholder/pipelines/v1/pipelines_pb.ts'
import { SearchService } from '../gen/lifeholder/search/v1/search_pb.ts'
import { SourceHealthService } from '../gen/lifeholder/syshealth/v1/syshealth_pb.ts'
import { TaskService } from '../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { todayLocalIso } from '../ui/period.ts'
import { IdentityService, identityDefaults } from './identity.ts'

// What the in-memory RPC server answers when a test does not say otherwise, like the MSW defaults
// (test/msw.ts) for REST: the shell asks for the deadlines and decisions counters on every render
// (the money counter goes to its REST twin's MSW handler, restBacked.ts), and Home shows the
// decision queue, deadlines, the brief and the agents' feed. A test's own implementation of a
// method wins.
export interface RpcDefault {
  service: DescService
  // Partial<ServiceImpl<typeof service>>, checked where each is written.
  impl: Record<string, unknown>
}

export const rpcDefaults: RpcDefault[] = [
  { service: IdentityService, impl: identityDefaults },
  // The money pages' «as of» stamps and the redaction switches.
  {
    service: SourceHealthService,
    impl: {
      getSourceFreshness: () => ({ items: [] }),
    } satisfies Partial<ServiceImpl<typeof SourceHealthService>>,
  },
  {
    service: LlmLogService,
    impl: {
      getRedactionSettings: () => ({
        settings: {
          classes: [
            RedactionClass.IBAN,
            RedactionClass.CARD,
            RedactionClass.SOCIAL_SECURITY,
            RedactionClass.TAX_ID,
            RedactionClass.ID_DOCUMENT,
            RedactionClass.PHONE,
          ].map((c) => ({ class: c, masked: true })),
          taskKeeps: [],
        },
      }),
    } satisfies Partial<ServiceImpl<typeof LlmLogService>>,
  },
  {
    service: TaskService,
    impl: {
      listTasks: () => ({ items: [] }),
      listDeadlines: () => ({ today: todayLocalIso(), items: [] }),
    } satisfies Partial<ServiceImpl<typeof TaskService>>,
  },
  {
    service: ActionsService,
    impl: {
      listDecisions: () => ({ items: [] }),
      countDecisions: () => ({ total: 0 }),
    } satisfies Partial<ServiceImpl<typeof ActionsService>>,
  },
  {
    // Home's queue (and so the shell's badge) lists the rules on trial.
    service: PipelineService,
    impl: {
      listRules: () => ({ items: [] }),
    } satisfies Partial<ServiceImpl<typeof PipelineService>>,
  },
  {
    // Comments (§9.63): the sidebar badge, Home's queue and the empty panel of a record's view.
    service: CommentService,
    impl: {
      getCommentsSummary: () => ({}),
      getCommentsInbox: () => ({ items: [], members: [] }),
      getSubjectComments: (req) => ({
        subject: { kind: req.subjectKind, id: req.subjectId, visibility: Visibility.PRIVATE },
        audience: Visibility.PRIVATE,
      }),
    } satisfies Partial<ServiceImpl<typeof CommentService>>,
  },
  {
    // «История» (§9.55): the runs card in Settings and a record's history tab.
    service: HistoryService,
    impl: {
      listHistoryRuns: () => ({ items: [] }),
      getRecordHistory: () => ({ items: [] }),
    } satisfies Partial<ServiceImpl<typeof HistoryService>>,
  },
  {
    // The ⌘K palette asks how much is indexed whenever it opens.
    service: SearchService,
    impl: {
      searchCoverage: () => ({ semantic: false }),
      search: () => ({ items: [] }),
    } satisfies Partial<ServiceImpl<typeof SearchService>>,
  },
  {
    service: HomeService,
    impl: {
      getBrief: () => ({}),
      listChangesSince: () => ({ items: [] }),
      listSessions: () => ({ items: [] }),
    } satisfies Partial<ServiceImpl<typeof HomeService>>,
  },
  {
    service: ForecastService,
    impl: {
      getForecast: () => ({
        today: '2026-11-20',
        until: '2026-12-20',
        yearly: {
          monthly: { amount: '0.00', currency: 'EUR' },
          needed: { amount: '0.00', currency: 'EUR' },
        },
        in: { amount: '0.00', currency: 'EUR' },
        out: { amount: '0.00', currency: 'EUR' },
      }),
      getNetWorth: () => ({}),
    } satisfies Partial<ServiceImpl<typeof ForecastService>>,
  },
  // Settings → Уведомления: nothing set up yet.
  {
    service: NotifyService,
    impl: {
      getNotifySettings: () => ({
        prefs: { events: true, due: true, leadDays: 3, digest: true },
        ntfyDefaultServer: 'https://ntfy.sh',
      }),
    } satisfies Partial<ServiceImpl<typeof NotifyService>>,
  },
  // Система → Агенты → Подключения: no tokens yet.
  {
    service: TokenService,
    impl: {
      listMcpTokens: () => ({ items: [], path: '/mcp', tools: ['list_tasks'] }),
    } satisfies Partial<ServiceImpl<typeof TokenService>>,
  },
]
