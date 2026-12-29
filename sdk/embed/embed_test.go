package embed

import (
	"context"
	"strings"
	"testing"
)

func TestFakeDeterministicAndSimilar(t *testing.T) {
	f := NewFake(64)
	var e Embedder = f
	docs, err := e.EmbedDocuments(context.Background(), []string{
		"Steuerbescheid 2025 Finanzamt Berlin",
		"Rechnung Handwerker Heizung",
		"Steuerbescheid 2025 Finanzamt Berlin",
	})
	if err != nil {
		t.Fatal(err)
	}
	if Cosine(docs[0], docs[2]) < 0.999 {
		t.Fatal("same text, same vector")
	}
	q, _ := e.EmbedQuery(context.Background(), "steuerbescheid finanzamt")
	if Cosine(q, docs[0]) <= Cosine(q, docs[1]) {
		t.Fatal("a query sharing words must rank its document first")
	}
	if f.Calls() != 2 || e.Dim() != 64 || e.Model() == "" {
		t.Fatalf("calls %d", f.Calls())
	}
	empty, _ := e.EmbedQuery(context.Background(), "...")
	if Cosine(empty, q) != 0 {
		t.Fatal("no words, zero vector")
	}
}

func TestEstimateTokens(t *testing.T) {
	if EstimateTokens("") != 1 || EstimateTokens(strings.Repeat("a", 300)) != 101 {
		t.Fatal("estimate")
	}
}
