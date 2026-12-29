// Package embed defines the Embedder port, its configuration (EMBED_URL, EMBED_MODEL, EMBED_DIM;
// bge-m3 and 1024 dimensions by default), the registry of embedding servers (ProviderSpec: a
// plugin brings each, plugins/tei the text-embeddings-inference one) and a deterministic fake for
// tests.
//
// There is deliberately no fallback to another embedding model: vectors of different models
// cannot be mixed in one index. When the server is down the embed job retries and full-text
// search keeps answering.
//
// Stability: experimental
package embed
