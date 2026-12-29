package comments

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestMentions(t *testing.T) {
	anna, boris, me := uuid.New(), uuid.New(), uuid.New()
	members := []Member{{ID: anna, Name: "Anna Muster"}, {ID: boris, Name: "Борис"}, {ID: me, Name: "Ich"}}
	for _, tc := range []struct {
		body     string
		explicit []uuid.UUID
		want     []uuid.UUID
	}{
		{"@Anna что это?", nil, []uuid.UUID{anna}},
		{"спроси @anna muster", nil, []uuid.UUID{anna}},
		{"@Annabelle нет", nil, nil},
		{"@борис, глянь", nil, []uuid.UUID{boris}},
		{"mail@anna.de", nil, []uuid.UUID{anna}},
		{"@Ich сам", nil, nil},
		{"без упоминаний", []uuid.UUID{boris, uuid.New(), me}, []uuid.UUID{boris}},
		{"@Борис и @Anna", []uuid.UUID{anna}, []uuid.UUID{anna, boris}},
	} {
		got := Mentions(tc.body, members, me, tc.explicit)
		slices.SortFunc(got, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		want := slices.Clone(tc.want)
		slices.SortFunc(want, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %v, want %v", tc.body, got, want)
		}
	}
}

func TestNormalizeBody(t *testing.T) {
	if b, err := normalizeBody("  hi\r\nthere  ", true); err != nil || b != "hi\nthere" {
		t.Errorf("%q %v", b, err)
	}
	if b, err := normalizeBody(" ", false); err != nil || b != "" {
		t.Errorf("optional empty %q %v", b, err)
	}
	if _, err := normalizeBody("a\x00b", true); err == nil {
		t.Error("NUL accepted")
	}
}

func TestRequestTaskText(t *testing.T) {
	for _, tc := range []struct{ locale, kind, subject, asker, want string }{
		{"ru", RequestQuestion, KindTransaction, "Анна", "Анна спрашивает про платёж"},
		{"ru", RequestReview, KindDocument, "Анна", "Проверить документ (просит Анна)"},
		{"en", RequestQuestion, KindSubscription, "Boris", "Boris asks about a contract"},
		{"ru", RequestQuestion, KindTransaction, "", "Супруг(а) спрашивает про платёж"},
		// A locale that is neither falls back to English.
		{"de", RequestQuestion, KindTransaction, "", "Your partner asks about a payment"},
	} {
		title, notes := requestTaskText(tc.locale, tc.kind, tc.subject, tc.asker, "/x")
		if title != tc.want || notes == "" {
			t.Errorf("%+v: %q %q", tc, title, notes)
		}
	}
}
