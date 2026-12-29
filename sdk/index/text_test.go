package index

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
)

func TestStripQuotes(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{
			name: "en attribution",
			body: "Thanks, the invoice is attached.\n\nOn Mon, 17 Nov 2025 at 10:00, John Doe <john@example.com> wrote:\n> Could you send the invoice?\n> Best, Erika",
			want: "Thanks, the invoice is attached.",
		},
		{
			name: "en attribution wrapped by the client",
			body: "Sure.\n\nOn Mon, 17 Nov 2025 at 10:00, John Doe <john@example.com>\nwrote:\n> question",
			want: "Sure.",
		},
		{
			name: "de attribution",
			body: "Hallo Herr Müller,\n\nanbei die Rechnung.\n\nMit freundlichen Grüßen\nErika\n\nAm 17.11.2025 um 10:00 schrieb Max Mustermann <max@example.de>:\n> Sehr geehrte Frau K.,\n> bitte senden Sie uns die Rechnung.",
			want: "Hallo Herr Müller,\n\nanbei die Rechnung.\n\nMit freundlichen Grüßen\nErika",
		},
		{
			name: "de attribution wrapped",
			body: "Danke!\n\nAm Mo., 17. Nov. 2025 um 10:00 Uhr\nschrieb Max Mustermann <max@example.de>:\n\n> Text",
			want: "Danke!",
		},
		{
			name: "ru attribution",
			body: "Привет! Да, оплатила.\n\n17.11.2025, 10:00, Иван Петров <ivan@example.ru> пишет:\n> Оплатила счёт за свет?",
			want: "Привет! Да, оплатила.",
		},
		{
			name: "ru gmail attribution",
			body: "Спасибо.\n\nпн, 17 нояб. 2025 г. в 10:00, Иван <ivan@example.ru> написал(а):\n> вопрос",
			want: "Спасибо.",
		},
		{
			name: "ru phrase in a body is not an attribution",
			body: "Он мне пишет:\nвсё готово.",
			want: "Он мне пишет:\nвсё готово.",
		},
		{
			name: "original message separator",
			body: "See below.\n\n-----Original Message-----\nFrom: bank@example.com\nSubject: statement",
			want: "See below.",
		},
		{
			name: "ursprüngliche Nachricht",
			body: "Siehe unten.\r\n\r\n----- Ursprüngliche Nachricht -----\r\nVon: x",
			want: "Siehe unten.",
		},
		{
			name: "outlook header block",
			body: "Approved.\n\nFrom: Finance <finance@example.com>\nSent: Monday, November 17, 2025 10:00\nTo: Erika\nSubject: Budget",
			want: "Approved.",
		},
		{
			name: "outlook german header block",
			body: "Erledigt.\n\nVon: Buchhaltung <bh@example.de>\nGesendet: Montag, 17. November 2025 10:00\nAn: Erika",
			want: "Erledigt.",
		},
		{
			name: "inline > lines dropped, rest kept",
			body: "> earlier point\nMy answer.\n  > indented quote\nMore.",
			want: "My answer.\nMore.",
		},
		{
			name: "no quotes",
			body: "Ihre Bestellung 123-456 wurde versandt.\n\n\n\nSendungsnummer: 00340434161234567890",
			want: "Ihre Bestellung 123-456 wurde versandt.\n\nSendungsnummer: 00340434161234567890",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripQuotes(tc.body); got != tc.want {
				t.Fatalf("got\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

// paragraphs builds n paragraphs of about tokens estimated tokens each, numbered so order and
// overlap can be checked.
func paragraphs(n, tokens int) []string {
	out := make([]string, n)
	for i := range out {
		p := fmt.Sprintf("P%02d ", i)
		out[i] = p + strings.Repeat("x", tokens*3-len(p))
	}
	return out
}

func TestSplit(t *testing.T) {
	opt := SplitOptions{MaxTokens: 800, OverlapTokens: 100, SingleMaxTokens: 1200}

	t.Run("short text is one chunk", func(t *testing.T) {
		text := strings.Join(paragraphs(5, 200), "\n\n") // ~1000 tokens, under SingleMaxTokens
		if got := Split(text, opt); len(got) != 1 || got[0] != text {
			t.Fatalf("%d chunks", len(got))
		}
	})

	t.Run("empty", func(t *testing.T) {
		if got := Split("  \n ", opt); got != nil {
			t.Fatalf("%v", got)
		}
	})

	t.Run("paragraphs packed with overlap", func(t *testing.T) {
		ps := paragraphs(10, 300) // 3000 tokens
		ps[3] = ps[3][:150]       // a 50-token paragraph that fits the overlap
		chunks := Split(strings.Join(ps, "\n\n"), opt)
		if len(chunks) < 4 {
			t.Fatalf("%d chunks", len(chunks))
		}
		for i, c := range chunks {
			if EstimateTokens(c) > opt.MaxTokens+5 { // +separators
				t.Errorf("chunk %d has %d tokens", i, EstimateTokens(c))
			}
		}
		// Chunk 0 = P00 P01 (600 tokens); P02 would exceed 800. P01 is larger than the overlap, so
		// chunk 1 starts at P02.
		if !strings.HasPrefix(chunks[0], "P00") || !strings.HasPrefix(chunks[1], "P02") {
			t.Fatalf("chunk starts %q %q", chunks[0][:3], chunks[1][:3])
		}
		// Every paragraph appears, in order.
		joined := strings.Join(chunks, "\n\n")
		last := -1
		for i := range ps {
			idx := strings.Index(joined, fmt.Sprintf("P%02d ", i))
			if idx < 0 || idx < last {
				t.Fatalf("paragraph %d missing or out of order", i)
			}
			last = idx
		}
	})

	t.Run("small trailing paragraph is repeated as overlap", func(t *testing.T) {
		ps := []string{paragraphs(1, 700)[0], "Kurzer Absatz mit der Sendungsnummer 00340434161234567890.", paragraphs(1, 700)[0], paragraphs(1, 700)[0]}
		chunks := Split(strings.Join(ps, "\n\n"), opt)
		if len(chunks) < 2 || !strings.Contains(chunks[0], "Sendungsnummer") || !strings.HasPrefix(chunks[1], "Kurzer Absatz") {
			t.Fatalf("chunks %q", chunks)
		}
	})

	t.Run("oversized paragraph split on sentences then words", func(t *testing.T) {
		var b strings.Builder
		for i := range 200 {
			fmt.Fprintf(&b, "Satz Nummer %d enthält einige Wörter über die Steuererklärung. ", i)
		}
		b.WriteString(strings.Repeat("ЖЖЖЖ", 2000)) // one 8000-byte "word" with 2-byte runes
		chunks := Split(b.String(), opt)
		for i, c := range chunks {
			if EstimateTokens(c) > opt.MaxTokens {
				t.Errorf("chunk %d has %d tokens", i, EstimateTokens(c))
			}
			if !utf8.ValidString(c) {
				t.Errorf("chunk %d cut inside a rune", i)
			}
		}
		if !strings.Contains(chunks[0], "Satz Nummer 0 ") || !strings.HasSuffix(strings.TrimSpace(chunks[0]), ".") {
			t.Fatalf("sentence chunk %q", chunks[0][:80])
		}
	})

	t.Run("zero options mean defaults", func(t *testing.T) {
		text := strings.Join(paragraphs(10, 300), "\n\n")
		if a, b := Split(text, SplitOptions{}), Split(text, DefaultSplit); len(a) != len(b) {
			t.Fatalf("%d vs %d", len(a), len(b))
		}
	})
}

func TestChunkEmbeddingText(t *testing.T) {
	c := Chunk{SubjectKind: "email", SubjectID: uuid.New(), Header: "From: DHL | Subject: Ihre Sendung", Content: "Zustellung heute"}
	if got := c.EmbeddingText(); got != "From: DHL | Subject: Ihre Sendung\n\nZustellung heute" {
		t.Fatalf("%q", got)
	}
	c.Header = ""
	if c.EmbeddingText() != "Zustellung heute" {
		t.Fatal("no header, content only")
	}
}
