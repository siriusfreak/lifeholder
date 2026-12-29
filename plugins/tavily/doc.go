// Package tavily is the Tavily plugin (X3): the agent's web search (the web_search tool and the
// approved agent.web_search action) over a rate-limited, retrying client of the Tavily search and
// extract APIs. Every call first passes a Guard, the hook through which a caller can demand the
// user's confirmation of the exact outgoing query or URL (§9.3). TAVILY_API_KEY sets it up; the
// client dials api.tavily.com only (its manifest's egress).
package tavily
