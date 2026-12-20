// Package bundle is the format of a content delivery bundle: the immutable,
// content-addressed record sets a venue publishes for one stream of a project,
// the manifest that lists them, and the pointers that name a manifest.
//
// A bundle holds translations, not rendered files. A build reads the records
// it needs and writes its own target files through the format writers against
// its own source, so the pull gate runs and a block whose source changed falls
// back to the source.
//
// Layout under a project's root (ProjectPrefix):
//
//	objects/<h0:2>/<h2:4>/<sha256>   one record set; immutable
//	manifests/<sha256>.json          immutable
//	streams/<stream>/latest.json     the stream's pointer; moves
//	streams/<stream>/tags/<tag>.json a pointer written once
//
// Every digest is the SHA-256 of the bytes as stored, so a reader verifies
// what it fetched against the name it fetched it by. A manifest holds nothing
// that changes when the content does not (no time, no run), so publishing the
// same content twice produces the same manifest digest. The pointer carries
// the time and the run.
package bundle

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// Version is the version of the bundle format this package reads and writes.
const Version = 1

// Kinds a JSON document of the format declares in its "kind" field.
const (
	KindPointer  = "pointer"
	KindManifest = "manifest"
)

// Cache headers a publisher sets on what it writes.
const (
	// CacheImmutable is for objects, manifests and tag pointers.
	CacheImmutable = "public, max-age=31536000, immutable"
	// CacheMoving is for a pointer that moves (latest.json).
	CacheMoving = "public, max-age=60, stale-while-revalidate=300"
)

// Content types of what a publisher writes.
const (
	ContentTypeJSON   = "application/json"
	ContentTypeObject = "application/gzip"
)

// Origins a record's provenance names.
const (
	OriginAI      = "ai"
	OriginMemory  = "memory"
	OriginHuman   = "human"
	OriginUnknown = "unknown"
)

// WorkspacePrefix is where a workspace's projects publish in a delivery
// bucket, with a trailing slash. It takes the workspace's id, which never
// changes: a prefix keyed by a slug would strand a renamed workspace's
// bundles where nothing looks for them.
func WorkspacePrefix(workspaceID string) string {
	return "content/" + url.PathEscape(workspaceID) + "/"
}

// ProjectPrefix is where a project's bundles sit in a delivery bucket, with a
// trailing slash: under its workspace's id and its own.
func ProjectPrefix(workspaceID, projectID string) string {
	return WorkspacePrefix(workspaceID) + url.PathEscape(projectID) + "/"
}

// ObjectKey is where the record set with digest sits under the project root.
func ObjectKey(digest string) string {
	return "objects/" + digest[0:2] + "/" + digest[2:4] + "/" + digest
}

// ManifestKey is where the manifest with digest sits under the project root.
func ManifestKey(digest string) string { return "manifests/" + digest + ".json" }

// LatestKey is where the pointer to a stream's latest publication sits under
// the project root. The stream name is escaped, so a stream with a slash is
// one path segment.
func LatestKey(stream string) string { return "streams/" + url.PathEscape(stream) + "/latest.json" }

// Pointer names a manifest. It is the only part of a bundle that moves.
type Pointer struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	// Manifest is the manifest's digest, and ManifestURL where it sits,
	// relative to the pointer.
	Manifest    string `json:"manifest"`
	ManifestURL string `json:"manifest_url"`
	Workspace   string `json:"workspace"`
	Project     string `json:"project"`
	Stream      string `json:"stream"`
	// Cursor is the stream's change position the publication was made at.
	Cursor        int64     `json:"cursor,omitempty"`
	PublishedAt   time.Time `json:"published_at"`
	RunID         string    `json:"run_id,omitempty"`
	ServerVersion string    `json:"server_version,omitempty"`
	// Previous is the digest of the manifest this pointer named before, when
	// it named another one.
	Previous string `json:"previous,omitempty"`
}

// Manifest lists the record sets of one publication.
type Manifest struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	// Workspace and Project are the ids the publication sits under.
	Workspace string `json:"workspace"`
	Project   string `json:"project"`
	Stream    string `json:"stream"`
	// Locales says, per language, the bar that admitted its records and what
	// it admitted and held.
	Locales []LocaleSummary `json:"locales"`
	// Entries are the record sets, in order of locale and then of the
	// blocks as the venue walks them.
	Entries []Entry `json:"entries"`
}

// LocaleSummary is one language of a publication.
type LocaleSummary struct {
	Locale string `json:"locale"`
	// Bar is the delivery bar the records were admitted under.
	Bar Bar `json:"bar"`
	// Admitted counts the records in the publication; Held counts the
	// translations the bar left out, by reason.
	Admitted int            `json:"admitted"`
	Held     int            `json:"held"`
	HeldBy   map[string]int `json:"held_by,omitempty"`
	// Provenance counts the admitted records by origin, review state and
	// check outcome.
	Provenance Counts `json:"provenance"`
	// Frozen marks a language the project no longer drafts: its records are
	// the translations held when it was frozen, and a block whose source
	// changed since has none.
	Frozen bool `json:"frozen,omitempty"`
}

// Bar is the delivery bar a language was published under: which origins it
// admits, the lowest review state it admits, and whether a failing check holds
// a translation back.
type Bar struct {
	// Origins lists the admitted origins; empty admits every origin.
	Origins []string `json:"origins,omitempty"`
	// MinReview is the lowest admitted review state: "draft", "translated"
	// or "established". Empty admits every state.
	MinReview string `json:"min_review,omitempty"`
	// NoFailingChecks holds back a translation with a failing check.
	NoFailingChecks bool `json:"no_failing_checks"`
	// Default is true for the bar a language has before a member sets one.
	// Who set a bar stays with the venue: a bundle is public and names no
	// person.
	Default bool `json:"default,omitempty"`
}

// Counts tallies records by their provenance.
type Counts struct {
	ByOrigin map[string]int `json:"by_origin,omitempty"`
	ByReview map[string]int `json:"by_review,omitempty"`
	Checks   CheckCounts    `json:"checks"`
}

// CheckCounts tallies records by check outcome.
type CheckCounts struct {
	Passing int `json:"passing"`
	Failing int `json:"failing"`
}

// Add counts one record's provenance.
func (c *Counts) Add(p Provenance) {
	if c.ByOrigin == nil {
		c.ByOrigin = map[string]int{}
	}
	if c.ByReview == nil {
		c.ByReview = map[string]int{}
	}
	c.ByOrigin[p.Origin]++
	c.ByReview[ReviewWord(p.Review)]++
	if p.Checks.Failing > 0 {
		c.Checks.Failing++
	} else {
		c.Checks.Passing++
	}
}

// Entry is one record set: records of one language, a bounded number of them
// to a set.
type Entry struct {
	// Collection is the collection the records belong to, when the venue
	// knows it; empty when the set spans the project.
	Collection string `json:"collection,omitempty"`
	Locale     string `json:"locale"`
	Object     string `json:"object"`
	Size       int64  `json:"size"`
	Records    int    `json:"records"`
}

// Record is one translation of one block, with the source it was made from
// and its provenance.
type Record struct {
	Item string `json:"item"`
	// Name is the block's structural address in its item, and Unit its
	// durable identity. A reader matches a record to its block by Name, or
	// by SourceText when the block has no name.
	Name       string `json:"name,omitempty"`
	Unit       string `json:"unit,omitempty"`
	SourceText string `json:"source_text"`
	// Source is the source the translation was made from, as runs. The
	// pull gate holds a record back when the build's source differs.
	Source []apiclient.SyncSegment `json:"source,omitempty"`
	// SourceHash is the venue's hash of the block's content.
	SourceHash string `json:"source_hash,omitempty"`
	// Target is the translation, as runs, with its status and origin.
	Target     []apiclient.SyncSegment `json:"target"`
	Provenance Provenance              `json:"provenance"`
}

// Provenance is what a venue records about how a translation came to be and
// what it has passed.
type Provenance struct {
	// Origin is ai, memory, human or unknown; Engine names the model, the
	// provider or the memory match kind.
	Origin string `json:"origin"`
	Engine string `json:"engine,omitempty"`
	// Review is the translation's review state (model.TargetStatus).
	Review string `json:"review,omitempty"`
	// Decision is the review decision on the translation, when one exists.
	Decision *Decision `json:"decision,omitempty"`
	// Checks is the outcome of the checks the venue ran on it.
	Checks Checks `json:"checks"`
}

// Decision is a review decision on a translation. Who decided stays with the
// venue: a bundle is public and names no person.
type Decision struct {
	State string `json:"state,omitempty"`
	// Current is false when the decision's basis is not the current source.
	Current bool `json:"current"`
}

// Checks is the outcome of the checks a venue ran on a translation.
type Checks struct {
	Failing int      `json:"failing"`
	Rules   []string `json:"rules,omitempty"`
}

// ReviewWord names a review state, "new" for the empty one.
func ReviewWord(state string) string {
	if state == "" {
		return "new"
	}
	return state
}

// reviewRank orders the review states.
var reviewRank = map[string]int{
	"new":                                 0,
	string(model.TargetStatusDraft):       1,
	string(model.TargetStatusTranslated):  2,
	string(model.TargetStatusEstablished): 3,
}

// ValidReview reports whether state names a review state.
func ValidReview(state string) bool {
	_, ok := reviewRank[ReviewWord(state)]
	return ok
}

// Admits reports whether the bar admits a translation with provenance p, and
// the reason it holds it back when it does not.
func (b Bar) Admits(p Provenance) (bool, string) {
	if len(b.Origins) > 0 && !slices.Contains(b.Origins, p.Origin) {
		return false, "origin"
	}
	if b.MinReview != "" && reviewRank[ReviewWord(p.Review)] < reviewRank[b.MinReview] {
		return false, "review"
	}
	if b.NoFailingChecks && p.Checks.Failing > 0 {
		return false, "checks"
	}
	return true, ""
}

// SyncBlock is the record as the block a pull writes from: the source and the
// translation into locale.
func (r Record) SyncBlock(locale string) apiclient.SyncBlock {
	return apiclient.SyncBlock{
		ID:           r.Unit,
		ItemName:     r.Item,
		Name:         r.Name,
		Unit:         r.Unit,
		Translatable: true,
		Source:       r.Source,
		SourceText:   r.SourceText,
		ContentHash:  r.SourceHash,
		Targets:      map[string][]apiclient.SyncSegment{locale: r.Target},
	}
}

// Digest is the hex SHA-256 of b.
func Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ValidDigest reports whether d is a hex SHA-256.
func ValidDigest(d string) bool {
	if len(d) != 64 {
		return false
	}
	_, err := hex.DecodeString(d)
	return err == nil && strings.ToLower(d) == d
}

// EncodeObject writes records as one record set: JSON lines, gzipped with no
// name and no time in the header, so the same records give the same bytes.
func EncodeObject(records []Record) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	for i := range records {
		if err := enc.Encode(&records[i]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// maxRecordLine bounds one record's line when a record set is read.
const maxRecordLine = 16 << 20

// DecodeObject reads a record set, calling fn for each record.
func DecodeObject(r io.Reader, fn func(Record) error) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("read record set: %w", err)
	}
	defer zr.Close()
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 0, 64<<10), maxRecordLine)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return fmt.Errorf("read record set: %w", err)
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read record set: %w", err)
	}
	return nil
}

// EncodeManifest writes m as the bytes a publisher stores, and their digest.
// Maps marshal in key order, so the same manifest gives the same bytes.
func EncodeManifest(m Manifest) ([]byte, string, error) {
	m.Kind, m.Version = KindManifest, Version
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return nil, "", err
	}
	b = append(b, '\n')
	return b, Digest(b), nil
}

// EncodePointer writes p as the bytes a publisher stores. A pointer at
// streams/<stream>/latest.json names its manifest two levels up.
func EncodePointer(p Pointer) ([]byte, error) {
	if !ValidDigest(p.Manifest) {
		return nil, errors.New("bundle: a pointer needs a manifest digest")
	}
	p.Kind, p.Version = KindPointer, Version
	if p.ManifestURL == "" {
		p.ManifestURL = "../../" + ManifestKey(p.Manifest)
	}
	b, err := json.MarshalIndent(p, "", " ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
