// The plans «Входящие → Решения» lists (papers/inbox-decisions.html): what the agent proposes
// for the mail (Gmail labels and archive, this module's decisionKinds) and for the scans (a duplex
// pair merged into one document, documents' decisionKinds).
export const INBOX_PLAN_KINDS = ['gmail.label', 'gmail.archive', 'documents.duplex_merge'] as const
