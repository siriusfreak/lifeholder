package server

import (
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/search"
)

func TestLoadSearchConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := loadSearchConfig(env(nil))
	if err != nil || !c.expand || c.expandModel != search.DefaultExpansionModel || c.embed != (search.EmbedConfig{}).WithDefaults() ||
		c.queryEmbedTimeout != search.DefaultQueryEmbedTimeout {
		t.Fatalf("defaults %+v %v", c, err)
	}
	c, err = loadSearchConfig(env(map[string]string{"SEARCH_EMBED_BATCH_SIZE": "8", "SEARCH_EMBED_CONCURRENCY": "2",
		"SEARCH_EMBED_RUN_BUDGET": "2m", "SEARCH_QUERY_EMBED_TIMEOUT": "1500ms", "SEARCH_EXPAND": "false",
		"MAIL_LLM_MODEL": "claude-haiku-x"}))
	if err != nil || c.embed.BatchSize != 8 || c.embed.Concurrency != 2 || c.embed.RunBudget != 2*time.Minute ||
		c.queryEmbedTimeout != 1500*time.Millisecond || c.expand || c.expandModel != "claude-haiku-x" {
		t.Fatalf("set %+v %v", c, err)
	}
	if _, err := loadSearchConfig(env(map[string]string{"SEARCH_EMBED_BATCH_SIZE": "0", "SEARCH_EMBED_RUN_BUDGET": "soon",
		"SEARCH_EXPAND": "maybe"})); err == nil {
		t.Fatal("invalid values accepted")
	}
}
