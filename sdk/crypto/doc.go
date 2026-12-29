// Package crypto seals secrets at rest (refresh tokens, bank session ids, broker tokens) with
// AES-GCM under a key ring, binding each value to its row via associated data.
//
// Stability: experimental
package crypto
