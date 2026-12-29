# openaicompat

The OpenAI-compatible provider of the LLM registry: any server with the Chat Completions API (a hosted
gateway, vLLM, llama.cpp, Ollama), an ADK `model.LLM` adapter (`model.go`) and its registry spec
(`spec.go`).

| | |
|---|---|
| Unit | `openaicompat`, plugin, activation `when_configured` |
| Provider id | `openai_compat` (a unit id has no underscore; the legacy id `tokenfactory` still reads) |
| Configuration | `OPENAI_COMPAT_BASE_URL` and `OPENAI_COMPAT_MODEL` (required), `OPENAI_COMPAT_API_KEY` (secret, optional), `OPENAI_COMPAT_PRICE_{IN,OUT}_USD_PER_MTOK` |
| Egress | none declared: the server is whatever `OPENAI_COMPAT_BASE_URL` names; the platform's traced client dials it |
| Linked by | `cmd/lifeholder/units.gen.go` (`plugins/openaicompat/register`) |

`register` calls `plugin.Register(Def())` and `llm.RegisterBackend(Spec())`. With `LLM_PRIMARY_PROVIDER`
unset it is the primary only when Anthropic is not configured (rank 20), else the stand-in the calls'
policies allow. `LIFEHOLDER_DISABLE=openaicompat` turns it off.
