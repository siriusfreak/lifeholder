# tei

The text-embeddings-inference plugin: the embedding server of the search index (`POST /embed`,
batched by inputs and estimated tokens, retried on 429, 5xx and transport errors, every vector checked
against `EMBED_DIM`).

| | |
|---|---|
| Unit | `tei`, plugin, activation `when_configured` |
| Configuration | `EMBED_URL` (required), `EMBED_MODEL` (`BAAI/bge-m3`), `EMBED_DIM` (1024, the only size the index stores) |
| Egress | none declared: the server is whatever `EMBED_URL` names (usually in the cluster) |
| Linked by | `cmd/lifeholder/units.gen.go` (`plugins/tei/register`) |

`register` calls `plugin.Register(Def())` and `embed.RegisterProvider(Provider())`. The platform
builds the clients before any unit (search and finance take the embedder at their build): a default
one, and search's two of its own (`embed.Options`: the backlog's retries and batch limits, the
queries' single attempt). `EMBED_MODEL` and `EMBED_DIM` are the index's vector space and stay checked
by the core (`embed.LoadConfig`). Unset or `LIFEHOLDER_DISABLE=tei`: search is full-text only.
