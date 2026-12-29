// Package blob defines the BlobStore port with app-side envelope encryption and three adapters: S3
// (any S3-compatible service, e.g. MinIO or AWS), a directory on the local filesystem (FS), and an
// in-memory fake for tests and dev builds.
//
// Stability: experimental
package blob
