# tavily

The Tavily plugin: the agent's web search (the `web_search` tool and the approved `agent.web_search`
action) over a rate-limited, retrying client of the Tavily search and extract APIs.

| | |
|---|---|
| Unit | `tavily`, plugin, activation `when_configured` |
| Configuration | `TAVILY_API_KEY` (secret, required) |
| Egress | `api.tavily.com` (the client refuses any other host) |
| Linked by | `cmd/lifeholder/units.gen.go` (`plugins/tavily/register`) |

`register` calls `plugin.Register(Def())` and `agent.RegisterWebSearch(WebSearch())` on the agent's
published port `github.com/siriusfreak/lifeholder/sdk/ports/agent` (`WebSearcher`, `WebSearchRequest`, `WebSearchHit`). The
tool, its confirmation rule (a conversation that read private records proposes the exact query
instead of sending it) and the action stay the agent's. Unset or `LIFEHOLDER_DISABLE=tavily`: the
agent has no web search.
