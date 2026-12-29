package mail

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
)

// The prompt snapshot of mail triage (ADR 0004 §9): a German household's instruction is R1's word
// for word and its schema is v1's but for the language enum, the household's content languages
// (mail_classification v2); a household without a pack names no country.
func TestClassificationPromptSnapshot(t *testing.T) {
	de, err := prompts.LoadBook("de", os.DirFS(filepath.Join("..", "..", "packs", "de", "data")))
	if err != nil {
		t.Fatal(err)
	}
	if err := prompts.CheckBook(de, classifyPrompt); err != nil {
		t.Fatal(err)
	}
	german := prompts.NewHousehold("DE", []string{"de", "en", "ru"}, de)
	if got := classifyPrompt.Render(german, "en", nil).Text; got != r1ClassifyInstructions {
		t.Errorf("the German instruction differs from R1:\n%s", got)
	}
	got := strings.Replace(string(ClassificationSchemaFor(german)), `["de","en","ru","other"]`, `["de", "ru", "en", "other"]`, 1)
	if got != r1ClassificationSchema {
		t.Errorf("the German schema differs from v1:\n%s", got)
	}
	nl := prompts.NewHousehold("NL", []string{"nl"}, nil)
	if in := classifyPrompt.Render(nl, "en", nil).Text; strings.Contains(in, "German") || !strings.HasPrefix(in, "You classify one e-mail of a household's private mailbox") {
		t.Errorf("the neutral instruction: %s", in)
	}
	var s struct {
		Properties struct {
			Language struct{ Enum []string } `json:"language"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(ClassificationSchemaFor(nl), &s); err != nil || !slices.Equal(s.Properties.Language.Enum, []string{"nl", "other"}) {
		t.Errorf("neutral language enum %v %v", s.Properties.Language.Enum, err)
	}
}

const r1ClassifyInstructions = "You classify one e-mail of a German household's private mailbox and extract facts from it. " +
	"kind: receipt = proof of a completed purchase or payment; order = order confirmation; shipping = parcel dispatch or " +
	"delivery notice; offer = advertising with a concrete offer; discount = a voucher or discount code for the recipient; " +
	"invoice = a bill to pay; newsletter = other bulk mail; personal = written by a person; bank = from a bank or broker; " +
	"payslip_notice = a payroll portal says a payslip is available; other = anything else. " +
	"Use null for anything the mail does not state; never guess amounts, dates, codes or tracking numbers. " +
	"total and currency are what was charged; item amounts are in that same currency: when the mail lists the items " +
	"in another currency than the charged total (a USD price paid in EUR via PayPal or a card), give the items with " +
	"amount null. " +
	"Copy tracking numbers and discount codes exactly as printed. Amounts are decimal strings with a dot."

const r1ClassificationSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["kind", "language", "merchant", "total", "currency", "date", "order_ref", "items", "discount", "tracking", "summary"],
  "properties": {
    "kind": {"type": "string", "enum": ["receipt", "order", "shipping", "offer", "discount", "invoice", "newsletter", "personal", "bank", "payslip_notice", "other"]},
    "language": {"type": "string", "enum": ["de", "ru", "en", "other"]},
    "merchant": {"type": ["string", "null"], "maxLength": 200, "description": "Shop, company or sender brand, e.g. REWE, Amazon."},
    "total": {"type": ["string", "null"], "pattern": "` + amountPattern + `", "description": "Total paid or due, decimal string with a dot."},
    "currency": {"type": ["string", "null"], "pattern": "^[A-Z]{3}$"},
    "date": {"type": ["string", "null"], "pattern": "` + datePattern + `", "description": "Purchase, order or invoice date, YYYY-MM-DD."},
    "order_ref": {"type": ["string", "null"], "maxLength": 64},
    "items": {"type": "array", "maxItems": 50, "items": {
      "type": "object", "additionalProperties": false, "required": ["desc", "qty", "amount"],
      "properties": {"desc": {"type": "string", "maxLength": 200}, "qty": {"type": ["number", "null"]}, "amount": {"type": ["string", "null"], "pattern": "` + amountPattern + `"}}
    }},
    "discount": {
      "type": "object", "additionalProperties": false, "required": ["code", "description", "valid_until"],
      "properties": {
        "code": {"type": ["string", "null"], "maxLength": 64},
        "description": {"type": ["string", "null"], "maxLength": 300, "description": "What the offer gives, e.g. 25 % on ICE trips."},
        "valid_until": {"type": ["string", "null"], "pattern": "` + datePattern + `"}
      }
    },
    "tracking": {"type": "array", "maxItems": 10, "items": {
      "type": "object", "additionalProperties": false, "required": ["number", "carrier", "status"],
      "properties": {
        "number": {"type": "string", "maxLength": 40},
        "carrier": {"type": "string", "enum": ["dhl", "deutsche_post", "hermes", "dpd", "gls", "ups", "amazon_logistics", "fedex", "other", "unknown"]},
        "status": {"type": "string", "enum": ["pending", "in_transit", "out_for_delivery", "ready_for_pickup", "delivered", "exception", "returned", "unknown"]}
      }
    }},
    "summary": {"type": "string", "maxLength": 200, "description": "One line: what this mail is about."}
  }
}`
