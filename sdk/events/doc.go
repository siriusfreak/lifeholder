// Package events is the transactional outbox (Publish inserts the event, enqueues dispatch and
// notifies on commit) and the SSE hub that fans change notices out to users allowed to see them.
//
// Stability: experimental
package events
