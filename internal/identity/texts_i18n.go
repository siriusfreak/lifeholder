package identity

import (
	"embed"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// texts is the unit's catalogue (ADR 0009 §2, sweep lhcodemod keys): the en and ru texts are
// edited here, other locales in locales/<locale>.yaml (key: text), which it loads when registered.
// A new text is a new key; go run ./cmd/lhcodemod keys moves new i18n.Text literals here.
//
//go:embed locales
var overlayFiles embed.FS

var texts = i18n.Register("identity", i18n.Messages{
	"invitation_to_lifeholder":         {i18n.EN: "Invitation to lifeholder", i18n.RU: "Приглашение в lifeholder"},
	"sign_in":                          {i18n.EN: "Sign in", i18n.RU: "Войти"},
	"the_invitation_is_open_until":     {i18n.EN: "The invitation is open until", i18n.RU: "Приглашение действует до"},
	"this_invitation_is_not_valid_any": {i18n.EN: "This invitation is not valid any more. Ask for a new one.", i18n.RU: "Это приглашение больше не действует. Попросите новое."},
	"you_are_invited_to_join_a":        {i18n.EN: "You are invited to join a household. Sign in with this address to accept:", i18n.RU: "Вас приглашают в семью. Чтобы принять приглашение, войдите с этим адресом:"},
}).WithOverlays(overlayFiles, "locales")
