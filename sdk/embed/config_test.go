package embed

import (
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := LoadConfig(get(nil))
	if err != nil || c != (Config{Model: "BAAI/bge-m3", Dim: 1024}) {
		t.Fatalf("defaults = %+v, %v", c, err)
	}
	c, err = LoadConfig(get(map[string]string{"EMBED_URL": " http://embeddings:8080 ", "EMBED_MODEL": "intfloat/multilingual-e5-large", "EMBED_DIM": "1024"}))
	if err != nil || c != (Config{URL: "http://embeddings:8080", Model: "intfloat/multilingual-e5-large", Dim: 1024}) {
		t.Fatalf("set = %+v, %v", c, err)
	}
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"EMBED_DIM": "768"}, "EMBED_DIM: 768 is not supported"},
		{map[string]string{"EMBED_DIM": "big"}, "EMBED_DIM: not a positive integer"},
		{map[string]string{"EMBED_DIM": "-1"}, "EMBED_DIM: not a positive integer"},
		{map[string]string{"EMBED_URL": "embeddings:8080"}, "EMBED_URL: must be an http(s) URL"},
	} {
		if _, err := LoadConfig(get(tc.env)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.env, err, tc.want)
		}
	}
}
