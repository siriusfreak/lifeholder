package tax

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL of the core's items and findings a Nebenkosten statement leads to (tax_items R080,
// tax_findings R080–R084); the statements themselves are taxextras's.

// confirmedNKItemOn returns a confirmed R080 item of the year visible to the caller that stands on
// one of the purchase's documents (uuid.Nil if none).
func confirmedNKItemOn(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, p Purchase) (uuid.UUID, error) {
	var prefixes []string
	for _, m := range p.Members {
		if m.SubjectKind == memberDocument {
			prefixes = append(prefixes, nkItemKeyPrefix(m.SubjectID))
		}
	}
	if len(prefixes) == 0 {
		return uuid.Nil, nil
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM tax_items WHERE tax_year_id = $1 AND origin = 'rule:de:R080'
		AND status = 'confirmed' AND EXISTS (SELECT 1 FROM unnest($2::text[]) pr WHERE starts_with(coalesce(origin_key, ''), pr))
		ORDER BY (visibility = 'household') DESC, created_at, id LIMIT 1`, yearID, prefixes).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// dropNKSuggestions deletes the caller's still-suggested R080 items of the statements of docs, of
// visibility vis ("" = any): a document gone private or deleted takes what the owner has not
// confirmed out of the joint return; a document shared drops its private suggestions so the next
// evaluation suggests them to the household.
func dropNKSuggestions(ctx context.Context, tx pgx.Tx, docs []uuid.UUID, vis scope.Visibility) error {
	for _, d := range docs {
		rows, err := tx.Query(ctx, `SELECT id FROM tax_items WHERE owner_id = lh_user_id() AND status = 'suggested'
			AND origin = 'rule:de:R080' AND starts_with(coalesce(origin_key, ''), $1)
			AND ($2 = '' OR visibility = $2)`, nkItemKeyPrefix(d), string(vis))
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := deleteOwnItem(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// nkRuleIDs are the rules whose findings cite a statement or a craftsman's invoice document.
var nkRuleIDs = []string{"R080", "R081", "R082", "R083", "R084"}

// dropNKFindings takes the caller's R080–R084 findings citing document doc out of the spouse's
// view at once (findings are never deleted by the app, tax_core migration). vis household: a
// household finding goes private (the next evaluation refreshes it there); where the owner already
// has a private finding of the key (unique index), it is resolved with its params and citations
// emptied. vis "" (the document is deleted): every such finding is resolved and emptied.
func dropNKFindings(ctx context.Context, tx pgx.Tx, doc uuid.UUID, vis scope.Visibility) error {
	ref := memberDocument + ":" + doc.String()
	if vis == scope.Household {
		if _, err := tx.Exec(ctx, `UPDATE tax_findings f SET visibility = 'private'
			WHERE f.owner_id = lh_user_id() AND f.visibility = 'household' AND f.rule_id = ANY($1)
			  AND f.citations @> jsonb_build_array(jsonb_build_object('ref', $2::text))
			  AND NOT EXISTS (SELECT 1 FROM tax_findings p WHERE p.visibility = 'private' AND p.owner_id = f.owner_id
			      AND p.tax_year_id = f.tax_year_id AND p.rule_id = f.rule_id AND p.key = f.key)`,
			storedRules(nkRuleIDs...), ref); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE tax_findings SET status = 'resolved', params = '{}', citations = '[]'
		WHERE owner_id = lh_user_id() AND rule_id = ANY($1) AND ($3 = '' OR visibility = $3)
		  AND citations @> jsonb_build_array(jsonb_build_object('ref', $2::text))`, storedRules(nkRuleIDs...), ref, string(vis))
	return err
}

// hasConfirmedNKItem reports whether an R080 item of a statement's document is confirmed.
func hasConfirmedNKItem(ctx context.Context, tx pgx.Tx, doc uuid.UUID) (bool, error) {
	var confirmed bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_items WHERE origin = 'rule:de:R080'
				AND starts_with(coalesce(origin_key, ''), $1) AND status = 'confirmed')`,
		nkItemKeyPrefix(doc)).Scan(&confirmed)
	return confirmed, err
}
