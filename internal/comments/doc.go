// Package comments is «Что это за списание?» (ARCHITECTURE.md §9.63, research3 backlog «For later»
// #3): comment threads on bookings, documents and contracts, «спросить супруга» on a shared record,
// review assignment of shared records to a member, @mentions and an unread badge.
//
// Audience follows the record: a comment on a shared record goes to the household thread (both
// members), a comment on the caller's private record to their private thread (nobody else can see
// the record). A thread never changes its audience; a record shared later gets a new household
// thread and the private notes stay private.
//
// Privacy by construction (migration 20270112030000_comments.sql): every thread, comment and request
// passes a RESTRICTIVE policy that lets it through only while the caller can see the record —
// lh_comment_subject_vis() reads the record under the caller's own RLS. Once the owner makes a
// booking (its account), document or contract private again, the household thread with the spouse's
// own comments vanishes for the spouse at once; the owner keeps reading it (read-only).
//
// A question or review for the other member opens a private to-do in their scope through tasks/port
// (job comments.request_task), which pushes through notify as task.created. Its title names the asker
// and the kind of record only. Their answer in the thread, «готово», a withdrawal, «разобрались» on
// the thread or the daily sweep (requests on records made private again) closes it. Comments are not
// indexed for search and never reach the agent or an LLM.
package comments
