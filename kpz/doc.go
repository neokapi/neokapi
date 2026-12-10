// Package kpz reads and writes .kpz archives for project snapshots, bilingual
// interchange, shared context, projection checkpoints and workspace transfers.
//
// A [Manifest] identifies the profile and lists the archive members with their
// SHA-256 digests. The content root hash covers the member paths, types and
// digests. The optional history log is excluded from that hash.
//
// Use [OpenFile] to read an archive on disk. It verifies the manifest and
// member digests before returning a [Package]. Keep its closer open while
// reading file-backed members through [Content.Open]. Use [Package.WriteTo]
// to stream an archive to a writer. [Unmarshal] and [Package.Marshal] work
// with complete archives in memory.
package kpz
