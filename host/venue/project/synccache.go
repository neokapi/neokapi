package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/neokapi/neokapi/core/atomicfile"
	"github.com/neokapi/neokapi/core/change/filehome"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/host/venue/config"
)

// SyncCacheFilename is the file written under <state-dir>/sync/ that tracks
// the last known server state for incremental bowrain sync.
const SyncCacheFilename = "sync-cache.json"

// SyncCache tracks the last known server state for incremental sync. It
// lives at <state-dir>/sync/sync-cache.json, outside the derived work/ tree,
// because the claim token of an anonymous project exists nowhere else. The
// directory is kept out of version control (project.EnsureLocalDir).
//
// FRESHNESS IS NOT HERE. Where a stream stands (the position consumed and the
// governance identities last confirmed) is one composite ref per stream, kept
// by core/ref/refcache. This file holds what a push must know to build its
// payload: the block hashes the server confirmed, the claim token, the cached
// project metadata. The distinction is what the ref replaced: four freshness
// fragments at three granularities lived here, nothing coordinated them, and a
// push that answered "has anything moved?" from any one of them answered about
// a different question than the next reader assumed.
type SyncCache struct {
	ServerURL string `json:"server_url"`
	// Workspace is the workspace of the project, when the recipe names one.
	// A relink compares it, with the server and the project, to bring the
	// sync state only to the server project it is bound to.
	Workspace string                `json:"workspace,omitempty"`
	ProjectID string                `json:"project_id"`
	LastSync  time.Time             `json:"last_sync"`
	Files     map[string]*FileCache `json:"files,omitempty"`

	// ActiveStream is the last stream name used for sync.
	ActiveStream string `json:"active_stream,omitempty"`

	// DecisionsSynced is the fold of the committed decision record this client
	// last sent and saw applied (venue.DecisionRecordsHash). A push sends the
	// record again only when its fold differs from this one.
	DecisionsSynced string `json:"decisions_synced,omitempty"`

	// WritesSent holds, per item, what each translation's edition write said
	// when this client last saw a push that carried it applied
	// (venue.EditionWrite.Identity, keyed by venue.EditionWrite.Edition). A
	// push sends the writes whose identity differs, and no other.
	WritesSent map[string]map[string]string `json:"writes_sent,omitempty"`

	// TranslationsRead holds, per stream, the digest of each translated file when a
	// push last looked for corrections in it and the server had an answer for all
	// of them. A push reads a file again once it changed.
	TranslationsRead map[string]map[string]string `json:"translations_read,omitempty"`

	// Unwritten holds, per stream, the translations a pull received and could
	// not write into their files (HeldEdition). The position in the ref cache
	// moves past them, so they are kept here for the next pull to try again.
	// A cache that is lost while the position stands loses them: the server
	// sends one again only when it changes, or on a pull that replays the
	// feed.
	Unwritten map[string][]HeldEdition `json:"unwritten,omitempty"`

	// Pulled holds, per stream, the target files pulls wrote (PulledFile). The
	// position says which translations were read, not that their files are
	// still here. A file in this list that is gone from the checkout makes the
	// next pull read the change feed from its start, so the file is written
	// again.
	Pulled map[string][]PulledFile `json:"pulled,omitempty"`

	// PinnedAt holds, per stream, the release tag a pull at a tag last wrote
	// the target files from. Those files hold the tag's translations, not the
	// ones the position says were read, so the next live pull reads the change
	// feed from its start to write the live ones again, and clears the entry.
	PinnedAt map[string]string `json:"pinned_at,omitempty"`

	// GovernanceAgreed is the digest of the governance this checkout last
	// agreed with the venue (core/projector.GovernanceDigest), and
	// GovernanceHead the id of the venue's governance write that holds it. A
	// push writes the recipe's governance over that head only when the recipe
	// no longer holds it (host.StageGovernanceWrite).
	GovernanceAgreed string `json:"governance_agreed,omitempty"`
	GovernanceHead   string `json:"governance_head,omitempty"`

	// AssetsTold says that a push of this checkout has told that it sends the media
	// inside the files. It is told once.
	AssetsTold bool `json:"assets_told,omitempty"`

	// OpenPush is the last push the server accepted that this checkout has
	// not seen applied. What it sent joins Files once the server applied it.
	OpenPush *OpenPush `json:"open_push,omitempty"`

	// ClaimToken stores the claim token for anonymous projects. Kept in the
	// cache (not the recipe) to avoid committing credentials to git.
	ClaimToken string `json:"claim_token,omitempty"`

	// ServerMeta caches project metadata fetched from the server.
	ServerMeta *CachedProjectMeta `json:"server_meta,omitempty"`

	// ConceptBaseline snapshots the governed concepts and relations a concept
	// pull last wrote into the project's bound terms, so a later concept push
	// can diff local terms edits against what was pulled (ordinary edits go
	// up directly, governed edits become a reviewed change-set). It is
	// regenerable: every pull refreshes it.
	//
	// It is a DIFF BASIS, not a freshness record: whether it is still current
	// is the ref's terms component, and the compare-and-swap on a governed push
	// is what refuses a diff computed against ground that has moved.
	ConceptBaseline *ConceptBaseline `json:"concept_baseline,omitempty"`

	// TermsProposal records the governed terms edits this checkout's pushes
	// proposed for review, and those a reviewer declined, so a push proposes
	// a declined edit again only once it changed.
	TermsProposal *TermsProposal `json:"terms_proposal,omitempty"`

	// ServerContext records the collections the last pull observed on the
	// server, keyed by collection name. It is an OBSERVATION, never an
	// instruction: nothing derived from a recipe-owned entry is applied to
	// local governance, because kapi.yaml is the authority for those and a pull
	// that could rewrite them would make the same content resolve differently
	// depending on where it was last synced. What it buys is the ability to say
	// so: `kapi status` reports a recipe-owned collection the server governs
	// differently instead of letting the two diverge unremarked.
	ServerContext map[string]ServerCollection `json:"server_context,omitempty"`
}

// OpenPush is a push the server accepted, recorded before the checkout knows
// whether the server applied it (core/venue/connector.OpenPush).
type OpenPush struct {
	ID     string    `json:"id"`
	SentAt time.Time `json:"sent_at"`
	// Files is what the push sent, as SyncCache.Files holds it.
	Files map[string]*FileCache `json:"files,omitempty"`
	// Failed is why the server did not apply it, "" until the server said so.
	Failed string `json:"failed,omitempty"`
}

// ServerCollection is one collection as the server holds it, recorded by a pull.
type ServerCollection struct {
	// Coordinates is the point the server has the collection at.
	Coordinates map[string]string `json:"coordinates,omitempty"`
	// Channel is the channel bound to it server-side.
	Channel string `json:"channel,omitempty"`
	// VoiceProfile is the name of the voice profile bound to it server-side.
	VoiceProfile string `json:"voice_profile,omitempty"`
	// Owner is "recipe" or "workspace": which side is authoritative. Every
	// decision about what a pull may act on is a lookup of this field.
	Owner string `json:"owner,omitempty"`
}

// CachedProjectMeta caches server-side project metadata locally.
type CachedProjectMeta struct {
	TargetLanguages []string  `json:"target_languages,omitempty"`
	FetchedAt       time.Time `json:"fetched_at"`
}

// FileCache tracks the last known hashes for blocks and assets in a file.
type FileCache struct {
	Mtime  time.Time         `json:"mtime"`
	Size   int64             `json:"size"`
	Blocks map[string]string `json:"blocks"`           // blockID → contentHash
	Assets map[string]string `json:"assets,omitempty"` // sourceID → blobKey (SHA-256)
}

// SyncCachePathFor returns the on-disk path of the bowrain sync cache for
// the given Layout.
func SyncCachePathFor(layout coreproj.Layout) string {
	return filepath.Join(layout.SyncDir(), SyncCacheFilename)
}

// legacySyncCachePath is where the cache was written before it left work/. A
// cache found only there is read, and the next Save moves it.
func legacySyncCachePath(layout coreproj.Layout) string {
	return filepath.Join(layout.CacheDir(), SyncCacheFilename)
}

// LoadSyncCache loads the sync cache for the given project layout. Returns
// an empty (but non-nil) cache when the file is missing or corrupt; push
// and pull repopulate it.
//
// The file is read through the project root: a link that leads out of the
// project, or a file that is not a regular file, reads as no cache.
func LoadSyncCache(layout coreproj.Layout) *SyncCache {
	data, err := rootpath.ReadFile(layout.Root, SyncCachePathFor(layout))
	if errors.Is(err, fs.ErrNotExist) {
		data, err = rootpath.ReadFile(layout.Root, legacySyncCachePath(layout))
	}
	if err != nil {
		return newEmptySyncCache()
	}
	var cache SyncCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return newEmptySyncCache()
	}
	if cache.Files == nil {
		cache.Files = map[string]*FileCache{}
	}
	return &cache
}

// Save persists the sync cache to <state-dir>/sync/sync-cache.json, owner-only,
// creating the directory if missing, and removes a copy left at the path the
// cache had before. It writes nothing when the file already holds what it
// would write. The bytes go to a temporary file that is renamed into place, so
// a write cut off part-way leaves the file as it was rather than one that does
// not parse, which LoadSyncCache would read as an empty cache.
//
// The file has several writers. A caller holds the sync lock and saves a merge
// (MergeSyncCache), or changes the file through UpdateSyncCache.
func (c *SyncCache) Save(layout coreproj.Layout) error {
	if _, err := coreproj.EnsureLocalDir(layout, coreproj.SyncDirName); err != nil {
		return fmt.Errorf("project: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("project: marshal sync cache: %w", err)
	}
	// A file that already holds these bytes is left as it is, so a connector
	// that changed nothing writes nothing.
	if held, err := rootpath.ReadFile(layout.Root, SyncCachePathFor(layout)); err != nil || !bytes.Equal(held, data) {
		if err := writeStaged(SyncCachePathFor(layout), data); err != nil {
			return err
		}
	}
	_ = os.Remove(legacySyncCachePath(layout))
	return nil
}

// writeStaged writes data to path owner-only, through a temporary file in
// path's directory that is renamed onto it.
func writeStaged(path string, data []byte) error {
	s, err := atomicfile.StageWithinMode(filepath.Dir(path), path, 0o600, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
	if err != nil {
		return err
	}
	return s.Commit()
}

// UpdateSyncCache changes the checkout's sync cache under the sync lock: it
// loads the file, applies change, and saves it, so the change lands on what
// the last writer saved. A command that sets one field, such as a claim
// token, writes through it.
func UpdateSyncCache(ctx context.Context, layout coreproj.Layout, change func(*SyncCache)) error {
	if _, err := coreproj.EnsureLocalDir(layout, coreproj.SyncDirName); err != nil {
		return fmt.Errorf("project: %w", err)
	}
	l, err := filehome.Lock(ctx, SyncCachePathFor(layout))
	if err != nil {
		return fmt.Errorf("take the lock on the checkout's sync state: %w", err)
	}
	defer func() {
		l.Unlock()
		_ = l.Close()
	}()
	cache := LoadSyncCache(layout)
	change(cache)
	return cache.Save(layout)
}

// NewEmptySyncCache returns a cache describing nothing yet synced. Callers use
// it to discard a cache that belongs to a different server or project: what it
// records (the confirmed block hashes, the claim token, the project metadata)
// is true of that destination and of no other.
func NewEmptySyncCache() *SyncCache { return newEmptySyncCache() }

func newEmptySyncCache() *SyncCache {
	return &SyncCache{Files: map[string]*FileCache{}}
}

// StoreClaimToken records token as the claim token of the anonymous project
// projectID on serverURL. The token is sent only to the server and project it
// was issued for, so both are recorded with it. A cache that described another
// destination starts again empty: nothing it records is true of this one.
func (c *SyncCache) StoreClaimToken(serverURL, projectID, token string) {
	serverURL = config.NormalizeServerURL(serverURL)
	if (c.ServerURL != "" && config.NormalizeServerURL(c.ServerURL) != serverURL) || (c.ProjectID != "" && c.ProjectID != projectID) {
		*c = *newEmptySyncCache()
	}
	c.ServerURL = serverURL
	c.ProjectID = projectID
	c.ClaimToken = token
}

// TermsProposal is what a checkout last proposed of its governed terms edits.
// Ops and Withdrawn hold digests of proposed operations (each operation's
// type and payload).
type TermsProposal struct {
	// ChangesetID is the change-set the last push proposed Ops in.
	ChangesetID string   `json:"changeset_id,omitempty"`
	Ops         []string `json:"ops,omitempty"`
	// Withdrawn holds the operations of a change-set that was abandoned, or
	// rejected, while the checkout still holds the edits they came from. A
	// push leaves them out of its proposal.
	Withdrawn []string `json:"withdrawn,omitempty"`
}
