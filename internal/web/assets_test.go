package web

import (
	"io/fs"
	"testing"
)

func TestDistHasIndex(t *testing.T) {
	b, err := fs.ReadFile(Dist(), "index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	if len(b) == 0 {
		t.Fatal("index.html is empty")
	}
}
