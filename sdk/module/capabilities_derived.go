package module

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The derived-record hooks (ADR 0002 list 14, §9.1): a module that holds rows derived from another
// module's records (search chunks, payslips read from a document, verdicts of a receipt) follows
// them, so a derived row is never more visible than its source and goes when the source goes. The
// source module calls its followers in the transaction of the change. The follower shapes are the
// sources' own interfaces (documents.Derived, finance.Derived, mail.Derived,
// mail.ExtractionDerived), repeated here so the platform can collect them; Go matches them by
// method set.

// DocumentFollower follows documents.
type DocumentFollower interface {
	SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error
	DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error
}

// TransactionFollower follows bank transactions, in batches (an account shared, unshared or
// deleted moves all of them).
type TransactionFollower interface {
	SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error
	DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error
}

// MailFollower follows emails: disconnecting a Google account purges what was derived from them.
type MailFollower interface {
	DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error
}

// ExtractionFollower follows mail extractions their owner shares or unshares.
type ExtractionFollower interface {
	SetExtractionVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error
}

// Derived lists what a module follows, by source.
type Derived struct {
	Documents    []DocumentFollower
	Transactions []TransactionFollower
	Mail         []MailFollower
	Extractions  []ExtractionFollower
}

// DerivedProvider is a module with rows derived from other modules' records.
type DerivedProvider interface {
	Derived() Derived
}

// Derived implements DerivedProvider, so a legacy entry can supply one as it is.
func (d Derived) Derived() Derived { return d }

// Derived collects every module's followers, per source in module order. A nil follower is an
// error: the source would fail every change of a record.
func (s *Set) Derived() (Derived, error) {
	ps, err := Capabilities[DerivedProvider](s)
	if err != nil {
		return Derived{}, err
	}
	var out Derived
	for _, p := range ps {
		d := p.Value.Derived()
		if err := noNil(p.Module, "document", d.Documents); err != nil {
			return Derived{}, err
		}
		if err := noNil(p.Module, "transaction", d.Transactions); err != nil {
			return Derived{}, err
		}
		if err := noNil(p.Module, "mail", d.Mail); err != nil {
			return Derived{}, err
		}
		if err := noNil(p.Module, "extraction", d.Extractions); err != nil {
			return Derived{}, err
		}
		out.Documents = append(out.Documents, d.Documents...)
		out.Transactions = append(out.Transactions, d.Transactions...)
		out.Mail = append(out.Mail, d.Mail...)
		out.Extractions = append(out.Extractions, d.Extractions...)
	}
	return out, nil
}

func noNil[T comparable](module, source string, fs []T) error {
	var zero T
	for _, f := range fs {
		if f == zero {
			return fmt.Errorf("module %s: nil %s follower", module, source)
		}
	}
	return nil
}
