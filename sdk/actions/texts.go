package actions

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Texts of this package that an agent passes on to a person, by text key (ADR 0009 §2: the server
// catalogue takes them over; until then each key's English and Russian text is picked here, in the
// shape the i18n codemod converts). No message of the package carries a Russian literal.

// HintPolicyForbidden is the text key of ErrPolicyForbidden's agent hint: where the person changes
// their autonomy policy, named as their UI names it.
const HintPolicyForbidden = "actions.hint.policy_forbidden"

// HintText is the text of a hint key in locale (English for any locale but Russian, and for an
// unknown key the key itself).
func HintText(key, locale string) string {
	switch key {
	case HintPolicyForbidden:
		return texts.Message("do_not_plan_it_the_person").Pick(i18n.Locale(locale))
	}
	return key
}

// policyForbidden is ErrPolicyForbidden with its hint in the language of the scope's member.
func policyForbidden(ctx context.Context, tx pgx.Tx) error {
	var locale string
	if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale); err != nil {
		locale = ""
	}
	return ErrPolicyForbidden.WithHint(HintText(HintPolicyForbidden, locale))
}
