package identity

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Further households of an installation (ADR 0008 §8: "an admin command creates further households";
// `lifeholder household create`). It is the operator's, as HOUSEHOLD_MEMBERS seeding is: the household and
// its owner's login are written as the system role, and the owner's invite in the owner's own scope, so the
// owner's first sign-in binds through the same path as every invite (AcceptInvite binds the unbound login).

// NewHousehold is what CreateHousehold writes. Country, Region, Timezone, Currency and Locale are the
// household's settings (checked as UpdateHousehold checks them); empty ones read the installation's defaults
// until the owner sets them.
type NewHousehold struct {
	Name       string
	Country    string
	Region     string
	Timezone   string
	Currency   string
	Locale     string
	OwnerEmail string
	OwnerName  string
	// Days the owner's invite stays open (0: DefaultInviteDays).
	Days int
}

// CreatedHousehold is what CreateHousehold wrote; Token is the owner's invite link's secret, shown once.
type CreatedHousehold struct {
	Household uuid.UUID
	Owner     scope.Scope
	Invite    Invite
	Token     string
}

// MaxHouseholdName bounds a household's name.
const MaxHouseholdName = 100

// CreateHousehold creates a household with an owner-role login for in.OwnerEmail and the owner's invite: the
// first sign-in of that address, verified by the provider, binds it. The address must not sign in to the
// installation already (one person belongs to one household).
func (s *Service) CreateHousehold(ctx context.Context, in NewHousehold) (CreatedHousehold, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Country = strings.ToUpper(strings.TrimSpace(in.Country))
	in.Region = strings.ToUpper(strings.TrimSpace(in.Region))
	in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	in.Timezone, in.Locale = strings.TrimSpace(in.Timezone), strings.TrimSpace(in.Locale)
	plan, fields := cleanInvite(InviteInput{Email: in.OwnerEmail, DisplayName: in.OwnerName, Days: in.Days})
	if in.Name == "" || utf8.RuneCountInString(in.Name) > MaxHouseholdName {
		fields = append(fields, FieldError{Field: "name", Message: fmt.Sprintf("must be 1 to %d characters", MaxHouseholdName)})
	}
	if !countryRe.MatchString(in.Country) {
		fields = append(fields, FieldError{Field: "country", Message: "must be an ISO 3166-1 alpha-2 code (DE)"})
	} else if in.Region != "" {
		if msg := checkRegion(in.Country, in.Region); msg != "" {
			fields = append(fields, FieldError{Field: "region", Message: msg})
		}
	}
	// The same checks as UpdateHousehold's, so the owner never meets a stored value the settings form refuses.
	if in.Timezone == "" {
		// households.timezone is NOT NULL from the contract release on (T10): the installation's
		// zone, which the household read while its zone was empty.
		in.Timezone = s.cfg.Defaults.orFallback().Timezone
	} else {
		if msg := checkTimezone(in.Timezone); msg != "" {
			fields = append(fields, FieldError{Field: "timezone", Message: msg + " (Europe/Berlin)"})
		}
	}
	if in.Currency != "" {
		if msg := checkCurrency(in.Currency); msg != "" {
			fields = append(fields, FieldError{Field: "currency", Message: msg + " (EUR)"})
		}
	}
	if in.Locale != "" {
		if l, ok := s.offeredLocale(in.Locale); ok {
			in.Locale = l
		} else {
			fields = append(fields, FieldError{Field: "locale", Message: s.localeMessage()})
		}
	}
	if len(fields) > 0 {
		return CreatedHousehold{}, &ValidationError{Fields: fields}
	}
	if err := s.addressFree(ctx, plan.Email); err != nil {
		return CreatedHousehold{}, err
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return CreatedHousehold{}, err
	}
	plan.InviteID, plan.TokenHash, plan.Role = uuid.New(), hex.EncodeToString(hash), RoleOwner
	var out CreatedHousehold
	err = s.db.AsSystem(ctx, "identity: create a household and its owner's login", func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO households (name, country, region, timezone, currency, locale_default)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), COALESCE(NULLIF($5, ''), 'EUR'), NULLIF($6, '')) RETURNING id`,
			in.Name, in.Country, in.Region, in.Timezone, in.Currency, in.Locale).Scan(&out.Household); err != nil {
			return err
		}
		locale := in.Locale
		if locale == "" {
			locale = string(s.cfg.Locales.Resolve(i18n.Locale(s.cfg.Defaults.Locale)))
		}
		out.Owner.HouseholdID = out.Household
		return tx.QueryRow(ctx, `INSERT INTO users (household_id, email, role, locale, display_name) VALUES ($1, $2, 'owner', $3, $4)
			RETURNING id`, out.Household, plan.Email, locale, plan.DisplayName).Scan(&out.Owner.UserID)
	})
	if err != nil {
		return CreatedHousehold{}, fmt.Errorf("identity: create the household: %w", err)
	}
	err = s.db.InScope(ctx, out.Owner, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO household_persons (owner_id, household_id, user_id, kind, display_name)
			VALUES ($1, $2, $1, 'adult', $3)`, out.Owner.UserID, out.Household, personName(plan.DisplayName, plan.Email, 1)); err != nil {
			return err
		}
		inv, err := s.writeInvite(ctx, tx, out.Owner, plan, uuid.Nil)
		out.Invite = inv
		return err
	})
	if err != nil {
		return CreatedHousehold{}, fmt.Errorf("identity: the owner's invite of household %s: %w", out.Household, err)
	}
	out.Token = token
	s.logger.InfoContext(ctx, "identity: household created", "household_id", out.Household, "owner_id", out.Owner.UserID,
		"country", in.Country, "invite_id", out.Invite.ID)
	return out, nil
}

// ReinviteOwner writes a fresh invite for the owner-role login of email that never signed in (its household's
// first owner, made by CreateHousehold, whose invite expired), in that login's own scope. Any other address
// answers ErrNotFound.
func (s *Service) ReinviteOwner(ctx context.Context, email string, days int) (CreatedHousehold, error) {
	plan, fields := cleanInvite(InviteInput{Email: email, Days: days})
	if len(fields) > 0 {
		return CreatedHousehold{}, &ValidationError{Fields: fields}
	}
	var out CreatedHousehold
	err := s.db.AsSystem(ctx, "identity: the unbound owner login of an address", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, household_id, display_name FROM users WHERE email = $1 AND role = 'owner' AND oidc_sub IS NULL`,
			plan.Email).Scan(&out.Owner.UserID, &out.Owner.HouseholdID, &plan.DisplayName)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CreatedHousehold{}, ErrNotFound
	}
	if err != nil {
		return CreatedHousehold{}, err
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return CreatedHousehold{}, err
	}
	plan.InviteID, plan.TokenHash, plan.Role, out.Household = uuid.New(), hex.EncodeToString(hash), RoleOwner, out.Owner.HouseholdID
	err = s.db.InScope(ctx, out.Owner, func(tx pgx.Tx) error {
		if err := lockInvites(ctx, tx, out.Household); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE household_invites SET revoked_at = $2, revoked_by = $3 WHERE household_id = $1
			AND email = $4 AND accepted_at IS NULL AND revoked_at IS NULL`, out.Household, s.clock.Now(), out.Owner.UserID, plan.Email); err != nil {
			return err
		}
		inv, err := s.writeInvite(ctx, tx, out.Owner, plan, uuid.Nil)
		out.Invite = inv
		return err
	})
	if err != nil {
		return CreatedHousehold{}, err
	}
	out.Token = token
	s.logger.InfoContext(ctx, "identity: owner invited again", "household_id", out.Household, "invite_id", out.Invite.ID)
	return out, nil
}
