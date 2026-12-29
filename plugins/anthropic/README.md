# anthropic

The Anthropic provider of the LLM registry: Claude over the Messages API (anthropic-sdk-go v2), an
ADK `model.LLM` adapter (`model.go`) and its registry spec (`spec.go`).

| | |
|---|---|
| Unit | `anthropic`, plugin, activation `when_configured` |
| Provider id | `anthropic` (the label on metrics, the LLM log and stored provenance) |
| Configuration | `ANTHROPIC_API_KEY` (secret, required), `LLM_EFFORT` (`low` by default; checked at start even without a key), `ANTHROPIC_PRICE_{IN,OUT}_USD_PER_MTOK` |
| Egress | `api.anthropic.com` (the client refuses any other host) |
| Linked by | `cmd/lifeholder/units.gen.go` (`plugins/anthropic/register`) |

`register` calls `plugin.Register(Def())` and `llm.RegisterBackend(Spec())`. The platform builds the
provider before any unit, because every unit's host hands out an extractor over it; it runs only while
the unit is enabled (`LIFEHOLDER_DISABLE=anthropic` turns it off), and its spec reads the unit's
declared keys only. With `LLM_PRIMARY_PROVIDER` unset it is the primary whenever its key is set (rank
10, before the OpenAI-compatible provider). The shared settings `LLM_PRIMARY_PROVIDER`,
`LLM_MODEL_AGENT`, `LLM_PRICES` and `LLM_DAILY_BUDGET_USD` are the core's.

The unit has no routes, jobs, tools or tables; its module is what the startup report and Settings →
System list.
