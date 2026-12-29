// Package notify brings reminders to the phone (backlog #2): pushes through the channel plugins
// (ntfy, a generic webhook: ChannelDriver, channel.go), a weekly digest and calendar feeds (ICS).
//
// Everything is per recipient. A push is planned in the recipient's scope and, when it is sent,
// its subject is read again in that scope (the event row and the subject under RLS, or the
// deadline in the recipient's own deadlines list), so a spouse's private to-do, a mail-derived
// deadline or a private account's alert never reaches the other member, and something that went
// private, was done or deleted meanwhile is skipped. A push carries a title, a due day and a deep
// link only, never a body, mail text or an amount; a channel set to «minimal» does not even carry
// the title.
//
// Producers, each idempotent per channel through notify_deliveries.dedupe_key:
//   - EventHandler: the allowlisted event kinds (Allowlist) fan out to the members who may see the
//     event; RouteWorker plans the push in each member's scope.
//   - DueWorker (hourly): deadlines due within the member's lead days push once («due in N days»)
//     and once more on the day.
//   - DigestWorker (Monday 07:00, household zone): the week ahead and what is overdue.
//   - Service.TestChannel: a test message, sent at once.
//
// SendWorker sends one delivery after the channel's quiet hours. Channel targets are sealed with
// platform/crypto; webhook hosts and other ntfy servers than ntfy.sh must be on the
// NOTIFY_ALLOWED_HOSTS list (§9.3).
//
// Calendar feeds: GET /ics/{token}.ics outside /api (calendar apps have no session). The token is
// 32 random bytes; only its SHA-256 is stored, revoking makes the feed 404. «mine» lists every
// deadline the token's owner sees, «household» only shared ones.
package notify
