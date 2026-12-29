package index

import (
	"errors"
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Privacy says which record kinds never become household-visible, wherever they are indexed
// (refs.KindSpec.PrivateOnly, ADR 0002 §5a). vocab.Registry and refs.KindSet implement it.
type Privacy interface {
	PrivateOnly(kind string) bool
}

// ErrPrivateOnly is a household-visible chunk of a private-only kind.
var ErrPrivateOnly = errors.New("index: chunks of this kind stay private")

// CheckPrivacy refuses a household-visible chunk of a private-only kind: the chunk writer's part of
// the rule for every unit's kinds. The database's chunks_mail_private stays the backstop for mail
// kinds (subject kinds starting with "email" or "mail"). A nil p knows no such kind.
func CheckPrivacy(p Privacy, chunks []Chunk) error {
	if p == nil {
		return nil
	}
	for _, c := range chunks {
		if c.Visibility == scope.Household && p.PrivateOnly(c.SubjectKind) {
			return fmt.Errorf("%w: %s %s", ErrPrivateOnly, c.SubjectKind, c.SubjectID)
		}
	}
	return nil
}
