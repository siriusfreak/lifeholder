// Package dunning is the German dunning law of the dunning register (ADR 0004 §5, dunninglaw.Law):
// the reading of a Zahlungserinnerung, a Mahnung, an Inkasso or lawyer's letter, a Mahnbescheid or
// Vollstreckungsbescheid (parse.go), the checks of the claim — Verjährung (§§ 195, 199, 204, 212,
// 214 BGB), Verzug and Verzugszinsen (§§ 286, 288 BGB, the Basiszinssatz), Mahngebühren, the
// Inkasso costs (§§ 13a, 13e, 13f RDG, the RVG tables) and the court's Notfrist (§§ 692, 694, 700,
// 339 ZPO; checks.go, legal.go) — and the reply letters in German (reply.go). The code moved here
// unchanged from internal/dunning (legal.go, parse.go, checks.go, reply.go; K9b).
package dunning

import (
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
)

// Law is the German dunning law.
type Law struct{}

var _ dunninglaw.Law = Law{}

// Lang is the language of the reply letters: always German (the creditor, the collector and the
// court read German), the explanation in the reader's locale (§9.8).
const Lang = "de"

// Language implements dunninglaw.Law.
func (Law) Language() string { return Lang }

// Classify implements dunninglaw.Law.
func (Law) Classify(subject, text string) (string, int, bool) { return Classify(subject, text) }

// Parse implements dunninglaw.Law.
func (Law) Parse(in ReadInput) Facts { return Parse(in) }

// Evaluate implements dunninglaw.Law.
func (Law) Evaluate(in CheckInput) Evaluation { return Evaluate(in) }

// Reply implements dunninglaw.Law.
func (Law) Reply(l Letter, ev Evaluation, p *Payment, in ReplyInput, today time.Time) (Reply, error) {
	return buildReply(l, ev, p, in, today)
}
