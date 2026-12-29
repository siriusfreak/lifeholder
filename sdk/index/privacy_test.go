package index

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type privateKinds map[string]bool

func (p privateKinds) PrivateOnly(kind string) bool { return p[kind] }

func TestCheckPrivacy(t *testing.T) {
	p := privateKinds{"toeslag_letter": true}
	letter := func(v scope.Visibility) Chunk {
		return Chunk{SubjectKind: "toeslag_letter", SubjectID: uuid.New(), Visibility: v}
	}
	doc := Chunk{SubjectKind: "document", SubjectID: uuid.New(), Visibility: scope.Household}
	if err := CheckPrivacy(p, []Chunk{doc, letter(scope.Private)}); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivacy(p, []Chunk{doc, letter(scope.Household)}); !errors.Is(err, ErrPrivateOnly) {
		t.Fatalf("household letter: %v", err)
	}
	if err := CheckPrivacy(nil, []Chunk{letter(scope.Household)}); err != nil {
		t.Fatalf("no rules: %v", err)
	}
}
