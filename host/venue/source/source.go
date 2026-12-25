// Package source synchronizes a local project with a Bowrain server.
package source

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/bundle"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/schema"
)

// Project pairs the local recipe with its checkout layout.
type Project = bproject.Project

// Recipe holds the kapi recipe and its Bowrain settings.
type Recipe = bproject.Recipe

// SyncCache records the server state an incremental push is built from.
type SyncCache = bproject.SyncCache

// FileCache records the block and asset hashes for one file.
type FileCache = bproject.FileCache

// CachedProjectMeta holds the target languages last fetched from the server.
type CachedProjectMeta = bproject.CachedProjectMeta

// LoadSyncCache reads the checkout's synchronization state.
var LoadSyncCache = bproject.LoadSyncCache

// ResolveStream selects the stream for the checkout.
var ResolveStream = bproject.ResolveStream

// formatNameOf returns the format ID from a FormatSpec, or "" when unset.
func formatNameOf(spec *coreproj.FormatSpec) string {
	if spec == nil {
		return ""
	}
	return spec.Name
}

// StreamOf returns the recipe's configured stream name (the server block's
// stream), or "" when the recipe has no server block.
func StreamOf(recipe *Recipe) string {
	if recipe == nil || recipe.Server == nil {
		return ""
	}
	return recipe.Server.Stream
}

// Connector implements venueconn.SourceConnector for a local project connected
// to a venue. It talks to the venue server over its REST API.
type Connector struct {
	// app is the host whose project stores this connector reads and writes
	// through. Decisions live in the working-set schema of the project's one
	// store, and the App memoizes a single handle for it. So a
	// connector must be handed the App the surrounding process already uses,
	// never open a store of its own. Two pools on one file cannot serialize
	// their writers in process.
	app *host.App

	project   *Project
	client    *apiclient.Client
	formatReg *registry.FormatRegistry
	cache     *SyncCache
	stream    string // resolved stream name
	maxBatch  int    // Max blocks per push request

	// refsRead is the ref file as this connector last read it or saved it
	// (noteRefs). A field of refs that still equals it is one this connector
	// did not change, and is saved as the file holds it (settleRefs).
	refsRead *refcache.Cache
	// cacheRead is the sync cache as this connector last read it or saved it
	// (noteCache). A field of cache that still equals it is one this
	// connector did not change, and is saved as the file holds it
	// (bproject.MergeSyncCache).
	cacheRead *SyncCache
	// baselineSet reports that this connector set the terms snapshot itself
	// (SetConceptBaseline), so its own is the one to save.
	baselineSet bool

	// refs is the project's freshness layer: per stream, the position this
	// project has consumed and the governance identities its last contact with
	// the server established. Every "is this worth sending?" and every
	// compare-and-swap assertion reads it, and nothing else records those
	// facts. The sync cache holds block hashes and claim tokens only.
	refs *refcache.Cache

	// pushContext is the context content type this push carries: the
	// collections the recipe declares, with their coordinates and resolved
	// governance. Set by SetPushContext before Push; nil means the caller is
	// pushing content without making any claim about the declared context.
	pushContext *apiclient.PushContext
	// venueUnits maps the key a push sent a decision under, by item, to the
	// reader's key the checkout's record names the unit by
	// (pushedSources.keyDecisions), for the report of that push. A key that
	// more than one reader key resolved to names no record unambiguously.
	venueUnits map[[2]string][]string

	// pushTerms and pushLedger are the terminology edits and context ledger
	// objects this push carries beside its content. Set by SetPushParts.
	pushTerms *apiclient.TermsEdits
	// governanceAgreement is what the next push records as agreed with the
	// venue once it lands, and governanceWritten says the push carries a
	// governance write (SetGovernanceAgreement).
	governanceAgreement *host.GovernanceAgreement
	governanceWritten   bool
	// ingestWait replaces defaultIngestWait when set.
	ingestWait ingestWait
	pushLedger []apiclient.ContextObjectWire
	// preview makes the next push a preview into an overlay stream of the
	// given origin (SetPreview).
	preview bool
	origin  venue.OverlayOrigin
	head    string
}

// itemBlock associates a block with its source item name.
type itemBlock struct {
	itemName string
	block    *model.Block
}

// NewSourceConnector creates a SourceConnector for the given project.
//
// app is the host the caller already runs under: a command's App, or the
// daemon's one App per process. The connector reaches the project's store for
// decision staging through it. The App memoizes one handle per project root,
// and a connector that opened its own would be a second connection pool on
// `work/store.db` in the checkout's state directory.
func NewSourceConnector(ctx context.Context, app *host.App, project *Project, formatReg *registry.FormatRegistry) (*Connector, error) {
	return NewSourceConnectorOnStream(ctx, app, project, formatReg, "")
}

// NewSourceConnectorOnStream creates a SourceConnector on the named stream.
// An empty stream resolves one from the checkout, as NewSourceConnector does.
//
// A caller that serves many requests, such as the plugin daemon, names the
// stream here and sets each request's own with SetStream, so a checkout whose
// stream cannot be resolved still serves a request that names one.
func NewSourceConnectorOnStream(ctx context.Context, app *host.App, project *Project, formatReg *registry.FormatRegistry, stream string) (*Connector, error) {
	recipe := project.Recipe
	if !recipe.HasServer() {
		return nil, fmt.Errorf("no server configuration in kapi.yaml (add a `%s:` block)", schema.VenueKey)
	}

	serverURL := config.NormalizeServerURL(recipe.Server.ServerURL())
	projectID := recipe.Server.ProjectID()
	workspace := recipe.Server.Workspace()

	if serverURL == "" {
		return nil, fmt.Errorf("server URL not configured in the `%s:` block of kapi.yaml", schema.VenueKey)
	}
	if projectID == "" {
		return nil, fmt.Errorf("server project ID not configured in the `%s:` block of kapi.yaml", schema.VenueKey)
	}

	cache := LoadSyncCache(project.Layout)
	// What the file holds, before the connector settles what it sends. A
	// change below (a token it will not send, a cache for another
	// destination) is this connector's, and its save carries it.
	cacheRead := cache.Clone()

	// A claim token is sent only to the server and project it was recorded
	// with. One the cache records no server for is not sent anywhere.
	if cache.ClaimToken != "" && (cache.ServerURL == "" || cache.ProjectID == "") {
		fmt.Fprintln(os.Stderr, "kapi: the sync state holds a claim token but records no server and project it was issued for, so kapi does not send it")
		cache.ClaimToken = ""
	}

	// The cache describes ONE server's view of this project: the block hashes
	// the server confirmed. A user may point the project at a different server
	// or project, by switching between production and a local stack or by
	// redirecting with KAPI_SERVER_PROJECT_URL. The cache then describes none of
	// the new destination, and reusing it makes the first push conclude nothing has changed and send
	// nothing at all.
	//
	// The cache already recorded which server it belonged to; nothing ever
	// compared it. Comparing it turns a silently empty push into a full one.
	if cache.ServerURL != "" &&
		(config.NormalizeServerURL(cache.ServerURL) != serverURL || cache.ProjectID != projectID) {
		if cache.ClaimToken != "" {
			fmt.Fprintf(os.Stderr, "kapi: the sync state's claim token was issued for %s, not for the server and project kapi.yaml names, so kapi does not send it\n", cache.ServerURL)
		}
		cache = bproject.NewEmptySyncCache()
		cache.ServerURL = serverURL
		cache.ProjectID = projectID
	}
	// The refs are destination-keyed in their own right: Load discards a file
	// belonging to another server or project rather than reconciling it.
	refs := refcache.Load(project.Layout, serverURL, projectID)

	var client *apiclient.Client
	switch {
	case cache.ClaimToken != "":
		client = apiclient.NewClaimTokenClient(serverURL, projectID, cache.ClaimToken)
	case workspace != "":
		authInfo, err := signInFor(serverURL)
		if errors.Is(err, config.ErrNotSignedIn) {
			return nil, errors.New("workspace sync requires authentication: run 'kapi auth login'")
		}
		if err != nil {
			return nil, err
		}
		client = apiclient.NewWorkspaceClient(serverURL, workspace, projectID, authInfo.AccessToken)
		if authInfo.RefreshToken != "" {
			client.SetRefreshToken(authInfo.RefreshToken, func(newAccess, newRefresh string) {
				authInfo.AccessToken = newAccess
				authInfo.RefreshToken = newRefresh
				_ = config.SaveAuth(*authInfo)
			})
		}
	default:
		// No workspace or claim token in config, so try env-based auth (KAPI_SERVER_TOKEN).
		// This supports CI scenarios where auth is provided via environment variable.
		authInfo, err := signInFor(serverURL)
		if errors.Is(err, config.ErrNotSignedIn) {
			return nil, errors.New("server config requires either workspace or claim_token, or set KAPI_SERVER_TOKEN")
		}
		if err != nil {
			return nil, err
		}
		// Detect claim tokens (clm_ prefix) and route them correctly.
		if strings.HasPrefix(authInfo.AccessToken, "clm_") {
			client = apiclient.NewClaimTokenClient(serverURL, projectID, authInfo.AccessToken)
		} else {
			// Use flat project routes with bearer auth (works for API tokens and JWTs).
			client = apiclient.NewProjectBearerClient(serverURL, projectID, authInfo.AccessToken)
		}
	}

	if stream == "" {
		resolved, err := ResolveStream(project.Root, "", StreamOf(recipe))
		if err != nil {
			return nil, err
		}
		stream = resolved
	}
	stream = schema.NormalizeStreamName(stream)
	client.SetStream(stream)

	return &Connector{
		app:       app,
		project:   project,
		client:    client,
		formatReg: formatReg,
		cache:     cache,
		cacheRead: cacheRead,
		refs:      refs,
		stream:    stream,
		maxBatch:  1000,
		refsRead:  refs.Clone(),
	}, nil
}

// signInFor is the stored sign-in for serverURL (config.SignInFor): the
// recipe names the server, and anyone can write a recipe, so a token goes
// only to the server its sign-in names. A sign-in for another server is
// refused with what to set.
func signInFor(serverURL string) (*config.StoredAuth, error) {
	auth, _, err := config.SignInFor(serverURL)
	if !errors.Is(err, config.ErrNoSignInForServer) {
		return auth, err
	}
	authServer := "another server"
	if stored, lerr := config.LoadAuth(); lerr == nil && stored != nil {
		authServer = config.NormalizeServerURL(stored.ServerURL)
	}
	return nil, fmt.Errorf("auth token is for %s but project points to %s: run `kapi auth login --server %s` (in CI, set %s beside %s)",
		authServer, serverURL, termtext.ShellArg(serverURL), config.ServerURLEnvVar, config.TokenEnvVar)
}

// NewBundleConnectorOnStream creates a Connector that pulls from published
// bundles only (PullOptions.Bundle). It has no server client and needs no
// credentials: a bundle of a public project is read anonymously, and the
// pull reads nothing from the server. The recipe still names the server and
// project, because a bundle is published under the project's workspace and
// id, and the connector keeps the checkout's sync state as any other does.
func NewBundleConnectorOnStream(ctx context.Context, app *host.App, project *Project, formatReg *registry.FormatRegistry, stream string) (*Connector, error) {
	recipe := project.Recipe
	if !recipe.HasServer() {
		return nil, fmt.Errorf("no server configuration in kapi.yaml (add a `%s:` block)", schema.VenueKey)
	}
	serverURL := config.NormalizeServerURL(recipe.Server.ServerURL())
	projectID := recipe.Server.ProjectID()
	if serverURL == "" || projectID == "" {
		return nil, fmt.Errorf("the `%s:` block of kapi.yaml names no server and project", schema.VenueKey)
	}
	cache := LoadSyncCache(project.Layout)
	cacheRead := cache.Clone()
	if cache.ServerURL != "" &&
		(config.NormalizeServerURL(cache.ServerURL) != serverURL || cache.ProjectID != projectID) {
		cache = bproject.NewEmptySyncCache()
		cache.ServerURL = serverURL
		cache.ProjectID = projectID
	}
	refs := refcache.Load(project.Layout, serverURL, projectID)
	if stream == "" {
		resolved, err := ResolveStream(project.Root, "", StreamOf(recipe))
		if err != nil {
			return nil, err
		}
		stream = resolved
	}
	return &Connector{
		app:       app,
		project:   project,
		formatReg: formatReg,
		cache:     cache,
		cacheRead: cacheRead,
		refs:      refs,
		stream:    schema.NormalizeStreamName(stream),
		maxBatch:  1000,
		refsRead:  refs.Clone(),
	}, nil
}

// NewLocalConnector creates a Connector for local-only operations
// (listing files, scanning blocks) without requiring a server connection. It
// takes the same App for the same reason: local-only is about the server, not
// about the project's store.
func NewLocalConnector(ctx context.Context, app *host.App, project *Project, formatReg *registry.FormatRegistry) (*Connector, error) {
	cache := LoadSyncCache(project.Layout)
	return &Connector{
		app:       app,
		project:   project,
		formatReg: formatReg,
		cache:     cache,
		cacheRead: cache.Clone(),
		refs:      &refcache.Cache{},
	}, nil
}

// FileInfo describes a single tracked file with optional stats.
type FileInfo struct {
	Path       string // Relative path from project root
	Format     string // Detected format name
	BlockCount int    // Number of translatable blocks (-1 = not scanned)
	WordCount  int    // Total source word count (-1 = not scanned)
	DirtyCount int    // Blocks changed vs cache (-1 = not checked)
}

// ListFiles scans all tracked files and returns per-file stats.
// It uses scanLocalBlocks for block extraction and compares against the
// sync cache for dirty detection. Results are sorted by path.
func (c *Connector) ListFiles(ctx context.Context, paths []string) ([]FileInfo, error) {
	_, blockMap, err := c.scanLocalBlocks(ctx, paths)
	if err != nil {
		return nil, err
	}

	var files []FileInfo
	for relPath, blocks := range blockMap {
		words := 0
		for _, b := range blocks {
			words += b.WordCount()
		}

		dirty := 0
		for _, b := range blocks {
			cached, found := c.lookupCachedHashForItem(relPath, convergence.BlockKey(b))
			if !found || cached != venue.RecordHash(b, c.sourceLanguage()) {
				dirty++
			}
		}

		absPath := filepath.Join(c.project.Root, relPath)
		formatName := c.detectFormat(absPath)

		files = append(files, FileInfo{
			Path:       relPath,
			Format:     formatName,
			BlockCount: len(blocks),
			WordCount:  words,
			DirtyCount: dirty,
		})
	}

	slices.SortFunc(files, func(a, b FileInfo) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return files, nil
}

// ID returns the connector identifier.
func (c *Connector) ID() string {
	return "bowrain-source"
}

// Name returns a human-readable name.
func (c *Connector) Name() string {
	return "Bowrain Local Source"
}

// Category returns the connector category.
func (c *Connector) Category() venueconn.Category {
	return venueconn.CategoryFile
}

// Status reports the sync state.
func (c *Connector) Status(ctx context.Context) (*venueconn.SyncStatus, error) {
	// Count local changes by scanning files and comparing to cache.
	hashMap, blockMap, err := c.scanLocalBlocks(ctx, nil)
	if err != nil {
		return &venueconn.SyncStatus{
			ConnectorID: c.ID(),
			Errors:      []string{err.Error()},
		}, nil
	}

	totalBlocks := 0
	pendingPush := 0
	for itemName, fileHashes := range hashMap {
		for blockID, hash := range fileHashes {
			totalBlocks++
			cachedHash, inCache := c.lookupCachedHashForItem(itemName, blockID)
			if !inCache || cachedHash != hash {
				pendingPush++
			}
		}
	}

	totalWords := 0
	for _, blocks := range blockMap {
		for _, b := range blocks {
			totalWords += b.WordCount()
		}
	}

	// Check remote changes by querying the server.
	pendingPull := 0
	if consumed := c.refs.Ref(c.stream).Content; consumed > 0 {
		resp, err := c.client.Pull(ctx, consumed, nil, 1)
		if err == nil && len(resp.Blocks) > 0 {
			pendingPull = len(resp.Blocks)
			if resp.HasMore {
				pendingPull = -1 // Unknown, but there are more
			}
		}
	}

	return &venueconn.SyncStatus{
		ConnectorID: c.ID(),
		LastSync:    c.cache.LastSync,
		ItemCount:   totalBlocks,
		FileCount:   len(hashMap),
		WordCount:   totalWords,
		PendingPush: pendingPush,
		PendingPull: pendingPull,
	}, nil
}

// BlockDelta describes how a single block has changed locally relative to the
// last-synced server state recorded in the sync cache.
type BlockDelta struct {
	// BlockID is the stable block identity within its file.
	BlockID string
	// Name is the keyed block name (JSON/YAML key, .strings key, …) or empty
	// for nameless prose blocks.
	Name string
	// Preview is a short excerpt of the block source text, for display.
	Preview string
	// Change is one of "added", "changed", or "removed".
	Change string
}

// FileDelta groups the local-vs-remote block changes for a single tracked file.
type FileDelta struct {
	Path    string       // path relative to project root
	Format  string       // detected format name
	Added   int          // blocks present locally but not in the sync cache
	Changed int          // blocks whose record hash differs from the cache
	Removed int          // blocks in the cache but no longer present locally
	Blocks  []BlockDelta // per-block detail, sorted by block ID
}

// Diff describes the overall local-vs-remote delta for a project.
type Diff struct {
	Files       []FileDelta // per-file changes, sorted by path (only files with changes)
	Added       int         // total blocks added locally
	Changed     int         // total blocks changed locally
	Removed     int         // total blocks removed locally
	PendingPull int         // remote changes available to pull (-1 = unknown, more available)
}

// HasChanges reports whether the diff carries any local or remote changes.
func (d *Diff) HasChanges() bool {
	return d.Added > 0 || d.Changed > 0 || d.Removed > 0 || d.PendingPull != 0
}

// Diff computes the per-file/per-block delta between the local files and the
// last-synced server state recorded in the sync cache. It reuses the same scan
// + cache-comparison machinery as Status, but reports detail (which blocks
// changed and how) rather than just counts.
//
// Local-vs-remote semantics, anchored on the sync cache:
//   - "added": block present locally, absent from the cache.
//   - "changed": block present in both, record hash differs (venue.RecordHash).
//   - "removed": block present in the cache, absent locally.
//
// It also queries the server for the count of pending remote changes, mirroring
// Status, so the caller can surface "remote changes available to pull".
func (c *Connector) Diff(ctx context.Context, paths []string) (*Diff, error) {
	hashMap, blockMap, err := c.scanLocalBlocks(ctx, paths)
	if err != nil {
		return nil, err
	}

	// Index blocks by item → blockID for name/preview lookups.
	metaByItem := map[string]map[string]blockMeta{}
	for itemName, blocks := range blockMap {
		m := map[string]blockMeta{}
		for _, b := range blocks {
			m[b.ID] = blockMeta{name: b.Name, preview: previewText(b.SourceText())}
		}
		metaByItem[itemName] = m
	}

	// Union of items seen locally and items present in the cache, so we can
	// detect removals (cache has the block, local scan does not).
	itemNames := map[string]struct{}{}
	for itemName := range hashMap {
		itemNames[itemName] = struct{}{}
	}
	for itemName := range c.cache.Files {
		itemNames[itemName] = struct{}{}
	}

	diff := &Diff{}
	for itemName := range itemNames {
		fileHashes := hashMap[itemName] // may be nil if the file is gone
		var cachedBlocks map[string]string
		if fc, ok := c.cache.Files[itemName]; ok {
			cachedBlocks = fc.Blocks
		}

		fd := FileDelta{
			Path:   itemName,
			Format: c.detectFormat(filepath.Join(c.project.Root, itemName)),
		}

		// Added / changed: walk local blocks against the cache.
		for blockID, hash := range fileHashes {
			cachedHash, inCache := cachedBlocks[blockID]
			if !inCache {
				fd.Added++
				fd.Blocks = append(fd.Blocks, blockDelta(metaByItem, itemName, blockID, "added"))
			} else if cachedHash != hash {
				fd.Changed++
				fd.Blocks = append(fd.Blocks, blockDelta(metaByItem, itemName, blockID, "changed"))
			}
		}

		// Removed: cached blocks no longer present locally.
		for blockID := range cachedBlocks {
			if _, ok := fileHashes[blockID]; !ok {
				fd.Removed++
				fd.Blocks = append(fd.Blocks, blockDelta(metaByItem, itemName, blockID, "removed"))
			}
		}

		if fd.Added == 0 && fd.Changed == 0 && fd.Removed == 0 {
			continue
		}

		slices.SortFunc(fd.Blocks, func(a, b BlockDelta) int {
			return cmp.Compare(a.BlockID, b.BlockID)
		})
		diff.Files = append(diff.Files, fd)
		diff.Added += fd.Added
		diff.Changed += fd.Changed
		diff.Removed += fd.Removed
	}

	slices.SortFunc(diff.Files, func(a, b FileDelta) int {
		return cmp.Compare(a.Path, b.Path)
	})

	// Query the server for pending remote changes, mirroring Status.
	if consumed := c.refs.Ref(c.stream).Content; c.client != nil && consumed > 0 {
		resp, err := c.client.Pull(ctx, consumed, nil, 1)
		if err == nil && len(resp.Blocks) > 0 {
			diff.PendingPull = len(resp.Blocks)
			if resp.HasMore {
				diff.PendingPull = -1
			}
		}
	}

	return diff, nil
}

// blockMeta carries the display name and source preview for a scanned block.
type blockMeta struct {
	name    string
	preview string
}

// blockDelta builds a BlockDelta for a block, pulling name/preview from the
// scanned metadata when available (removed blocks have no local metadata).
func blockDelta(metaByItem map[string]map[string]blockMeta, itemName, blockID, change string) BlockDelta {
	d := BlockDelta{BlockID: blockID, Change: change}
	if m, ok := metaByItem[itemName]; ok {
		if bm, ok := m[blockID]; ok {
			d.Name = bm.name
			d.Preview = bm.preview
		}
	}
	return d
}

// previewText trims and truncates block source text for compact display.
func previewText(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	const max = 60
	if len(s) > max {
		// Trim on a rune boundary.
		r := []rune(s)
		if len(r) > max {
			return string(r[:max]) + "…"
		}
	}
	return s
}

// Configure is a no-op for the Bowrain CLI source connector (configured via the kapi recipe).
func (c *Connector) Configure(config map[string]string) error {
	return nil
}

// Close saves the sync cache and the freshness refs.
//
// Both, always: they record two halves of one contact with the server, and
// writing one without the other leaves a project claiming content the server
// holds at a position the server never issued.
func (c *Connector) Close() error {
	return c.saveSyncStateOnClose()
}

// SetConceptBaseline records the governed-terminology baseline a concept pull
// just wrote into the project's bound terms onto the connector's in-memory
// sync cache. The baseline is persisted by the single final Close() alongside
// the block-sync state (stream cursors, file hashes) the connector accumulated
// during the same pull. So a concept pull folded into a block pull cannot be
// silently overwritten by the connector's own deferred Close(). A later concept
// push reloads this baseline to diff local terms edits against it.
func (c *Connector) SetConceptBaseline(b *bproject.ConceptBaseline) {
	c.cache.ConceptBaseline = b
	c.baselineSet = true
}

// SetTermsProposal records what the push proposed of the project's governed
// terms edits on the connector's in-memory sync cache, which Close saves.
func (c *Connector) SetTermsProposal(p *bproject.TermsProposal) {
	c.cache.TermsProposal = p
}

// ObserveTermsRef records the terms component a terminology pull observed on the
// server, on the connector's in-memory refs. The same single Close() persists
// it alongside the baseline it belongs with, for the same reason: two writers to
// one file mean the last one wins and the other's work is gone.
//
// An empty component is not recorded. A server too old to publish a ref says
// nothing about terminology, and storing that silence as "no terminology" would
// turn an old server into a permanent divergence report.
func (c *Connector) ObserveTermsRef(component string) {
	if component == "" {
		return
	}
	c.refs.SetIdentity(c.stream, ref.ComponentTerms, component)
}

// Governance answers the status report's second axis: the governance
// identities this project last observed, and the ones the venue publishes now.
//
// The venue's half is best-effort, so it is a pointer. An
// unreachable server, an unclaimed project, or a server too old for the
// endpoint each leaves it nil. Nil is a report ("not checked") and never a
// comparison against nothing. Reading a missing answer as an empty ref would say
// every component had moved, on a laptop that has no network.
//
// unreached is why the venue did not answer: a connection that failed, or a
// response that refused the request. It is nil when the venue answered, and
// when it answered that it has no such endpoint (404, 405), which is a server
// older than the ref and not one that could not be reached. The status report
// shows it rather than counts it could not take.
func (c *Connector) Governance(ctx context.Context) (observed ref.Ref, venue *ref.Ref, observedAt time.Time, unreached error) {
	observed = c.refs.Ref(c.stream)
	observedAt = c.refs.ObservedAt
	if c.client == nil {
		return observed, nil, observedAt, nil
	}
	current, err := c.client.Ref(ctx)
	if err != nil {
		if moved, ok := errors.AsType[*apiclient.WorkspaceMovedError](err); ok {
			return observed, nil, observedAt, moved
		}
		var status *apiclient.StatusError
		if errors.As(err, &status) && (status.StatusCode == http.StatusNotFound || status.StatusCode == http.StatusMethodNotAllowed) {
			return observed, nil, observedAt, nil
		}
		return observed, nil, observedAt, err
	}
	return observed, &current, observedAt, nil
}

// SetPushContext records the context content type the next Push carries: the
// recipe's declared collections, their coordinates, and the governance resolved
// for each. It is set from the command layer rather than built here because
// resolving a collection's voice means loading a profile file or a starter
// pack, which is the host's resolution ladder, not the connector's.
//
// Leaving it unset pushes content only. That is not the same as pushing an
// empty context: a push that declares nothing would read as a recipe whose
// collections were all removed.
func (c *Connector) SetPushContext(p *apiclient.PushContext) {
	c.pushContext = p
}

// SetPreview makes the next push a preview of the given origin (#4487): the
// content only, into the connector's stream as an overlay over main, which the
// venue drafts nothing in. Change detection then never trusts the sync cache,
// which records what reached any stream, and the push leaves the cache as it
// was. ClearPreview makes pushes ordinary again.
//
// head is the commit the content was built from, or "".
func (c *Connector) SetPreview(origin venue.OverlayOrigin, head string) {
	c.preview, c.origin, c.head = true, origin, head
}

// ClearPreview makes the next push an ordinary one.
func (c *Connector) ClearPreview() {
	c.preview, c.origin, c.head = false, venue.OverlayOrigin{}, ""
}

// SetPushParts sets the terminology edits and the context ledger objects the
// next push carries beside its content. The venue applies them in the push's
// transaction, so a push carrying them commits even when no content changed.
func (c *Connector) SetPushParts(terms *apiclient.TermsEdits, ledger []apiclient.ContextObjectWire) {
	c.pushTerms = terms
	c.pushLedger = ledger
}

// pushPartsPending reports whether the next push carries terminology edits or
// ledger objects.
func (c *Connector) pushPartsPending() bool {
	return !c.pushTerms.Empty() || len(c.pushLedger) > 0
}

// PushContextChanged reports whether the declared context differs from the one
// the last push carried, as recorded in the sync cache. It is the local half of
// the context fast path: an unedited recipe is not worth a round trip, but a
// recipe that gained a collection or changed a voice must reach the server even
// when not one block of content moved.
func (c *Connector) PushContextChanged() bool {
	if c.pushContext == nil {
		return false
	}
	return c.refs.Ref(c.stream).Context != c.pushContext.Hash
}

// GovernanceAgreement returns the governance this checkout last agreed with
// the venue, as the sync cache records it.
func (c *Connector) GovernanceAgreement() host.GovernanceAgreement {
	return host.GovernanceAgreement{Digest: c.cache.GovernanceAgreed, Head: c.cache.GovernanceHead}
}

// SetGovernanceAgreement sets what the next push records as agreed with the
// venue once it lands. written says the push carries a governance write,
// which is agreed only once the venue confirms it applied the push. Nil
// records nothing.
func (c *Connector) SetGovernanceAgreement(a *host.GovernanceAgreement, written bool) {
	c.governanceAgreement, c.governanceWritten = a, written
}

// RecordGovernanceAgreement records a as the governance this checkout agrees
// with the venue and saves the sync state. A pull calls it when the recipe
// holds the governance the venue's head holds, so a recipe edited after a pull
// is judged against that head.
func (c *Connector) RecordGovernanceAgreement(ctx context.Context, a host.GovernanceAgreement) error {
	if a.Digest == "" {
		return nil
	}
	if c.cache.GovernanceAgreed == a.Digest && c.cache.GovernanceHead == a.Head {
		return nil
	}
	c.cache.GovernanceAgreed, c.cache.GovernanceHead = a.Digest, a.Head
	return c.saveSyncState(ctx)
}

// Push sends source content from local files to Bowrain. A project that
// declares a redaction policy sends nothing (RefuseRedactedPush).
func (c *Connector) Push(ctx context.Context, opts venueconn.PushOptions) (*venueconn.PushResult, error) {
	if err := c.project.Recipe.RefuseRedactedPush(); err != nil {
		return nil, err
	}
	// Scan local files and extract blocks and media grouped by item. A file
	// the scan cannot read stops the push before anything is sent (scanLocal).
	scan, err := c.scanLocal(ctx, opts.Paths)
	if err != nil {
		return nil, fmt.Errorf("scan local files: %w", err)
	}
	hashMap, blockMap := scan.hashes, scan.blocks
	mediaHashMap, mediaMap := scan.mediaHashes, scan.media

	// What this push is authoritative over: the recipe's patterns, less every
	// file the scan matched and no format reads.
	scope := excludePaths(c.pushScope(opts.Paths), scan.formatless)

	// Fetch the venue's tree, once. It answers two different questions that
	// local state cannot answer.

	// The cache is this producer's record of what it last sent, and it is not
	// committed: a fresh clone has none, and another machine may have pushed
	// since. Trusting it makes a reset venue and a cold CI runner two different
	// kinds of wrong. One pushes nothing and reports success, and the other
	// pushes everything. One fetch answers for both, and the ref it comes with
	// is what the commit asserts, so a tree that went stale between fetch and
	// push is refused rather than acted on.

	// The tree is fetched even under --force. Force means "send everything regardless
	// of the diff", never "re-key everything": without priors, resolution below
	// would mint a fresh unit for every block and the declared tree would ask
	// the venue to drop every translation it holds.
	translated, err := c.translatedFiles(ctx)
	if err != nil {
		return nil, err
	}
	var serverTree *apiclient.TreeResponse
	if c.client != nil {
		fetch := func(ctx context.Context, scope venue.Scope) (*apiclient.TreeResponse, error) {
			return c.client.TreeLacking(ctx, scope, languagesHeld(translated, blockMap))
		}
		if c.preview {
			fetch = c.client.OverlayTree
		}
		fetched, terr := fetch(ctx, scope)
		var claimed *apiclient.ClaimRefusedError
		var moved *apiclient.WorkspaceMovedError
		switch {
		case terr == nil:
			serverTree = fetched
		case errors.As(terr, &claimed):
			return nil, claimed
		case errors.As(terr, &moved):
			return nil, moved
		default:
			slog.Warn("could not fetch the venue's tree; falling back to the local cache, so this push sends what this machine last recorded rather than what the venue lacks",
				"stream", c.stream, "error", terr)
		}
	}

	// Resolve each block's durable identity against what the venue holds.
	//
	// A reader names blocks by structure, and structure shifts: delete the
	// first paragraph of a section and every name below it is re-addressed, so
	// the venue would prune the last one's row, with its translation and its
	// approval, and land its text on its neighbour's. Resolution files content
	// under a key that is matched rather than named, so that stops happening.

	// Resolution runs BEFORE the declared tree is built, because the tree's
	// keys are what the venue prunes against, and after the fetch, because the
	// priors are the venue's. A venue that holds nothing offers no priors, and
	// every block is then minted a key of its own, as on any venue for content
	// it has never seen. Only a push whose tree fetch failed leaves its blocks
	// unresolved, keyed on their names.

	// The checkout's records (the decision ledger and the block history) name
	// each block by the key it had before the resolution below, so everything
	// the push says about a block is sent under the key resolved here
	// (pushedSources.keyDecisions, projectEditionWrites): the venue files
	// content, decisions and writes under one key, Block.Key.
	localKeys := localBlockKeys(blockMap)
	var priors *host.Priors
	if serverTree != nil {
		fetched := serverTree.Tree()
		priors = &host.Priors{
			Documents: fetched.Units(),
			Units:     fetched.Priors(),
			Keyed:     c.namesByKey,
		}
		warnUnsettled(ctx, host.ResolveIdentity(blockMap, *priors), localKeys)
	}

	// What this scan read, keyed by the identity just resolved. Together with
	// the scope this is how a push says a string, or a whole file, is GONE. A
	// deletion sends no block, so a payload of changes cannot express one.
	localTree := venue.TreeFromBlocks(blockMap)

	// What this push says about the files the venue holds and this checkout
	// lacks. The tree fetch above asked for the whole scope, so a file moved
	// out from under a pattern that now matches nothing is still the item it
	// was.
	missing := c.absences(ctx, scope, localTree, serverTree)
	scope = missing.scope

	var changed []itemBlock
	var held func(key, record string) bool
	if serverTree != nil && !opts.Force {
		held = serverTree.Tree().Holds()
	}
	for itemName, blocks := range blockMap {
		fileHashes := hashMap[itemName]
		for _, b := range blocks {
			key := convergence.BlockKey(b)
			switch {
			case opts.Force, c.preview && held == nil:
				changed = append(changed, itemBlock{itemName: itemName, block: b})
			case held != nil && missing.fresh[itemName]:
				// The venue has no item for this file: it is new, or it is
				// back after the venue retired it. Text the venue holds in
				// another file does not bring this one in.
				changed = append(changed, itemBlock{itemName: itemName, block: b})
			case held != nil:
				if !held(key, venue.RecordHash(b, c.sourceLanguage())) {
					changed = append(changed, itemBlock{itemName: itemName, block: b})
				}
			default:
				if cachedHash, inCache := c.lookupCachedHashForItem(itemName, key); !inCache || cachedHash != fileHashes[key] {
					changed = append(changed, itemBlock{itemName: itemName, block: b})
				}
			}
		}
	}

	// The translations the project's files hold and the venue lacks.
	carried, err := c.fileTranslations(ctx, translated, serverTree, blockMap, localKeys)
	if err != nil {
		return nil, err
	}
	sentTranslations := carried.sent()

	pushWords := 0
	for _, ib := range changed {
		pushWords += ib.block.WordCount()
	}

	// The committed decision record travels with the content it judges. A
	// malformed record fails the push rather than being skipped: state is
	// authoritative, and a push that silently dropped it would lose decisions
	// with nothing to report it.

	// Two questions decide whether it travels, and both are asked. The sync
	// cache says whether this record changed since this client last sent it.
	// That carries a decision committed since, and the records of what was
	// produced, past every "nothing changed" fast path. The tree's ref says
	// what the venue holds on the stream being pushed. So a stream this client
	// has not pushed to, and a venue whose ledger was reset, are told rather
	// than assumed to know it already. Without that check, both would hold less
	// than this project's record, with no later push to correct it.

	// A server run drafting translations moves the record's fold but not its
	// decisions component, so what a venue produces never makes this resend.
	decisions, derr := c.projectDecisions(ctx)
	if derr != nil {
		return nil, derr
	}
	// Each decision travels under the key the venue files its block by, and
	// each basis as the venue takes it, so the record the venue grades is the
	// one this checkout reads as current.
	sources := c.pushedSources(blockMap, localKeys, priors)
	c.venueUnits = sources.keyDecisions(ctx, decisions)
	decisions = newestPerUnit(decisions)
	if err := c.attachVerdictTimes(ctx, decisions); err != nil {
		return nil, err
	}
	decisionsHash := venue.DecisionRecordsHash(decisions)
	recordChangedHere := decisionsHash != c.cache.DecisionsSynced
	// A record that decides nothing has nothing to tell a venue about, so what
	// the venue holds settles nothing either: a project where no one has
	// reviewed anything keeps the cache's answer, and a push with nothing to
	// say still says nothing, whatever the venue's ledger holds for other
	// clients.
	ours := venue.DecisionsComponent(decisions)
	venueHoldsRecord := ours == "" ||
		(serverTree != nil && serverTree.Ref != nil && serverTree.Ref.Decisions == ours)
	sendRecord := recordChangedHere || !venueHoldsRecord || decided(sentTranslations, decisions)
	if !sendRecord {
		decisions = nil // the venue holds these decisions, and none changed here
	}

	// Beside the decisions, the recorded write that left each translation of
	// the documents this push reads as the checkout holds it: the source it
	// was made from and who wrote it. A run that wrote translations and
	// changed no source block still has these to send. Each goes until the
	// venue applied a push that carried it, and again when it changes.
	current, made, werr := c.projectEditionWrites(ctx, blockMap, localKeys)
	if werr != nil {
		return nil, werr
	}
	carried.stampOrigins(made)
	writes := current
	if !opts.Force {
		writes = c.unsentWrites(current, sentTranslations)
	}
	sendWrites := len(writes) > 0
	if c.preview {
		decisions, writes, sendRecord, sendWrites = nil, nil, false, false
	}

	if opts.DryRun {
		return &venueconn.PushResult{
			BlocksPushed: len(changed),
			FilesScanned: len(hashMap),
			WordCount:    pushWords,
			Gone:         missing.gone,
			Retired:      missing.gone,
			Kept:         missing.kept,
			Translations: carried.settled(nil),
		}, nil
	}

	// A recipe change moves no content and still has to reach the venue: a
	// collection added, a coordinate moved, a voice rebound, a decision
	// committed. Returning early on "no blocks changed" would leave the
	// declared structure stranded on the developer's machine.

	// A deletion is the one source change that sends nothing at all, because
	// the string is absent from the scan. So the tree, not the payload, is
	// what carries it. A venue holding an item or a block this scan did not
	// produce, inside the scope this push declares, is exactly that case, and
	// comparing the two trees is how it is seen. A push whose tree fetch failed
	// cannot make that comparison and does not pretend to: it stays additive.
	if len(changed) == 0 && len(missing.gone) == 0 && !missing.moved && !venueHoldsMoreBlocks(serverTree, localTree) &&
		!c.PushContextChanged() && !sendRecord && !sendWrites && len(carried.send) == 0 && !c.pushPartsPending() {
		if serverTree != nil && !c.preview && len(opts.Paths) == 0 {
			if err := c.noteAllSent(ctx, hashMap); err != nil {
				return nil, err
			}
		}
		return &venueconn.PushResult{FilesScanned: len(hashMap), Kept: missing.kept, Translations: carried.settled(nil)}, nil
	}

	// Generate per-item editor metadata (BlockIndex + PreviewHTML) for changed items.
	itemMeta := c.buildItemMeta(ctx, changed, blockMap)

	// Group changed blocks by item for the push API.
	blocksByItem := map[string][]*model.Block{}
	for _, ib := range changed {
		blocksByItem[ib.itemName] = append(blocksByItem[ib.itemName], ib.block)
	}

	// Push via init → diff → chunk → commit flow, carrying the declared
	// context so the collections land in the same transaction as the items.
	// The compare-and-swap asserts the ref this project last observed, not one
	// fetched now: the payload was built by diffing against the observed ref,
	// so that is the state it is correct against.

	// Block properties are declared over EVERY block this scan read, not the changed ones: the
	// declaration says what this producer's readers record, and a push carrying
	// one edited string still knows what a note is. Scoping it to the payload
	// would make a one-block push claim ignorance of the rest of the file, and
	// the server would preserve values the source had genuinely dropped.
	pushOpts := []apiclient.PushOption{
		apiclient.AssertRef(c.refs.Ref(c.stream)),
		apiclient.TransferUnder(c.sourceLanguage()),
		apiclient.DeclareBlockProperties(venue.BlockPropertyKeys(allScannedBlocks(blockMap))),
		apiclient.DeclareTree(scope, localTree),
		apiclient.CarryEditionWrites(writes),
		apiclient.CarryTranslations(carried.send),
		apiclient.CarryTerms(c.pushTerms),
		apiclient.CarryContextObjects(c.pushLedger),
	}
	// --force already means "send everything, ignore the cache". It also means
	// the one thing the server refuses on its own: writing content from an
	// older model than the stream holds. Deliberate is the whole difference
	// between a downgrade and an accident.
	if opts.Force {
		pushOpts = append(pushOpts, apiclient.AllowModelDowngrade())
	}
	if len(opts.Paths) == 0 {
		pushOpts = append(pushOpts, apiclient.ForWholeRecipe())
	}
	if c.preview {
		pushOpts = append(pushOpts, apiclient.AsPreview(c.origin, c.head))
	}
	resp, err := c.client.Push(ctx, blocksByItem, itemMeta, c.pushContext, decisions, pushOpts...)
	if err != nil {
		return nil, fmt.Errorf("push: %w", err)
	}
	totalStored := len(changed)
	var lastCursor int64
	pushID := ""
	var undeclared []string
	blocksUploaded := 0
	chunkCount := 0
	var served *ref.Ref
	if resp != nil {
		lastCursor = resp.NewCursor
		pushID = resp.PushID
		undeclared = resp.UndeclaredCollections
		blocksUploaded = resp.BlocksUploaded
		chunkCount = resp.ChunkCount
		served = resp.ServerRef
	}

	// What the push sent, on record before the wait below: a push that is
	// interrupted, or outlasts the wait, leaves the checkout able to ask what
	// became of it.
	c.openPush(ctx, pushID, hashMap)

	// Fetch and cache server metadata (best-effort).
	c.fetchAndCacheMetadata(ctx)

	// Push assets (Bowrain AD-007): upload changed media to blob storage.
	assets := &assetPushResult{}
	if c.client != nil && len(mediaMap) > 0 {
		assets = c.pushAssets(ctx, mediaHashMap, mediaMap, opts.Force)
	}

	// Confirm the server actually applied the push before recording that it
	// holds this content. The commit answers 202 and hands the work to a
	// worker; a failed ingest with the cache already written is content the
	// next push will conclude is present and never send again.
	ingest, governance, parts, ierr := c.confirmIngest(ctx, pushID, opts)
	if ierr != nil {
		return nil, c.pushStopped(ctx, pushID, ierr)
	}
	// The venue's pre-check answers before the worker does, and says the
	// same thing about the permission half. Keep whichever answer arrived.
	if governance == nil && resp != nil {
		governance = resp.Governance
	}

	// A preview sent content only, to an overlay: the checkout's records and
	// the sync cache describe what reached the project's own streams, and stay
	// as they were.
	if c.preview {
		c.refs.Consume(c.stream, lastCursor)
		c.refs.Touch(time.Now())
		firstAssets := c.firstAssets(assets)
		if err := c.saveSyncState(ctx); err != nil {
			return nil, err
		}
		return &venueconn.PushResult{
			BlocksPushed:   totalStored,
			BlocksUploaded: blocksUploaded,
			ChunkCount:     chunkCount,
			AssetsPushed:   assets.Pushed,
			AssetsFailed:   assets.Failed,
			AssetErrors:    assets.Errors,
			AssetsFirst:    firstAssets,
			AssetsTooLarge: scan.tooLarge,
			FilesScanned:   len(hashMap),
			WordCount:      pushWords,
			PushID:         pushID,
			Ingest:         ingest,
			Gone:           missing.gone,
			Kept:           missing.kept,
		}, nil
	}

	// The project's record follows the venue: a verdict it did not accept is
	// retired here, or every push from now on would send it again, be
	// refused again, and report it again.
	if sendRecord {
		if err := c.recordPushedVerdictTimes(ctx, decisions, governance, ingest == venueconn.IngestApplied); err != nil {
			return nil, err
		}
	}
	retired, rerr := c.retireRefusedVerdicts(ctx, governance)
	if rerr != nil {
		return nil, rerr
	}

	// The record counts as sent only once the venue applied the push that
	// carried it. An unconfirmed ingest clears the fold, so the next push sends
	// the record again rather than trusting a write that may not have landed.
	if sendRecord {
		if ingest == venueconn.IngestApplied {
			c.cache.DecisionsSynced = decisionsHash
		} else {
			c.cache.DecisionsSynced = ""
		}
	}
	c.noteWritesSent(blockMap, current, writes, ingest == venueconn.IngestApplied)

	// What the push sent counts as sent once the venue applied it. A push the
	// venue answered as unchanged had nothing left to apply.
	sent := sentFiles(hashMap, mediaHashMap, assets.FailedIDs)
	switch {
	case ingest == venueconn.IngestApplied, pushID == "", pushID == apiclient.PushUnchanged:
		c.noteSent(sent)
	case c.cache.OpenPush != nil && c.cache.OpenPush.ID == pushID:
		c.cache.OpenPush.Files = sent
	}
	// The governance this push agreed with the venue. A governance write is
	// agreed only once the venue applied the push that carried it.
	if a := c.governanceAgreement; a != nil && (!c.governanceWritten || ingest == venueconn.IngestApplied) {
		c.cache.GovernanceAgreed, c.cache.GovernanceHead = a.Digest, a.Head
	}
	c.cache.LastSync = time.Now().UTC()
	c.noteDestination()

	c.refs.Consume(c.stream, lastCursor)
	c.recordGovernanceAfterPush(ctx, pushID, ingest, served)
	c.refs.Touch(time.Now())

	firstAssets := c.firstAssets(assets)
	if err := c.saveSyncState(ctx); err != nil {
		return nil, err
	}

	// The venue's own list, once it applied the push. Until then, the files
	// the push declared gone.
	removed := parts.Retired
	if ingest != venueconn.IngestApplied {
		removed = missing.gone
	}

	return &venueconn.PushResult{
		BlocksPushed:          totalStored,
		BlocksUploaded:        blocksUploaded,
		ChunkCount:            chunkCount,
		AssetsPushed:          assets.Pushed,
		AssetsFailed:          assets.Failed,
		AssetErrors:           assets.Errors,
		AssetsFirst:           firstAssets,
		AssetsTooLarge:        scan.tooLarge,
		FilesScanned:          len(hashMap),
		WordCount:             pushWords,
		PushID:                pushID,
		UndeclaredCollections: undeclared,
		Ingest:                ingest,
		Governance:            governance,
		VerdictsRetired:       retired,
		Terms:                 parts.Terms,
		Ledger:                parts.Ledger,
		VoiceLeft:             parts.VoiceLeft,
		Translations:          carried.settled(parts.Translations),
		Gone:                  missing.gone,
		Retired:               removed,
		Returned:              parts.Returned,
		Kept:                  missing.kept,
		Outside:               parts.Outside,
	}, nil
}

// recordGovernanceAfterPush reads the server's governance components after a
// push and records them locally.
//
// The server may retain recipe-owned collections that the local recipe no longer
// declares. Its governance hash can therefore differ from a hash computed locally.
// Caching a local hash would cause subsequent pushes to report false conflicts.
//
// If ingest is unconfirmed or the reference cannot be read, clear the components
// carried by this push. Empty components allow the next push to repeat the
// idempotent write and retrieve the server's reference.
//
// If the push committed nothing, retain the reference returned by negotiation.
// It still describes the server and can initialize governance for a project
// that has never pulled.
func (c *Connector) recordGovernanceAfterPush(ctx context.Context, pushID, ingest string, negotiated *ref.Ref) {
	if pushID == "" || pushID == apiclient.PushUnchanged {
		if negotiated != nil {
			c.refs.Observe(c.stream, *negotiated)
		}
		return
	}
	if c.client != nil && ingest == venueconn.IngestApplied {
		if current, err := c.client.Ref(ctx); err == nil {
			c.refs.Record(c.stream, current)
			return
		}
	}
	for _, component := range []ref.Component{ref.ComponentContext, ref.ComponentDecisions} {
		c.refs.SetIdentity(c.stream, component, "")
	}
}

// pushAssets uploads changed media assets to the server.
// For each asset: checks cache → requests upload URL → uploads blob → registers metadata.
//
// It returns what landed, what did not, and why. Each asset is best-effort, so
// one refused blob must not abandon the blocks already stored. But a refusal
// must leave a trace. Counting successes only makes a push whose every image
// failed report the same "assets: 0" as a push with no images, and the reader
// of the translated page finds the pictures missing with nothing in the
// transcript to explain it.
func (c *Connector) pushAssets(
	ctx context.Context,
	mediaHashMap map[string]map[string]string,
	mediaMap map[string][]*model.Media,
	force bool,
) *assetPushResult {
	res := &assetPushResult{FailedIDs: map[string]map[string]bool{}}
	// note records one asset failure, keeping a bounded sample of the reasons
	// and remembering which asset it was so the cache does not record it as
	// synced. A hash written for a blob that never arrived is the same silent
	// loss one level down: the next push finds it unchanged and never retries.
	note := func(itemName, assetID string, err error) {
		res.Failed++
		if res.FailedIDs[itemName] == nil {
			res.FailedIDs[itemName] = map[string]bool{}
		}
		res.FailedIDs[itemName][assetID] = true
		if len(res.Errors) < maxAssetErrorsReported {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s: %v", itemName, assetID, err))
		}
	}
	for itemName, mediaList := range mediaMap {
		cachedAssets := map[string]string{}
		if fc, ok := c.cache.Files[itemName]; ok && fc.Assets != nil {
			cachedAssets = fc.Assets
		}

		for _, m := range mediaList {
			// Skip unchanged assets.
			if !force {
				if cachedKey, ok := cachedAssets[m.ID]; ok && cachedKey == m.BlobKey {
					continue
				}
			}

			// Request upload URL (dedup check).
			urlResp, err := c.client.GetAssetUploadURL(ctx, m.BlobKey, m.MimeType, m.Size)
			if err != nil {
				note(itemName, m.ID, fmt.Errorf("request upload URL: %w", err))
				continue // best-effort, per asset
			}

			// If blob doesn't exist yet and we have a SAS URL, upload directly.
			// For local backend (no SAS URL), the server proxies the upload
			// via the PushAsset metadata call. The blob was already uploaded
			// inline if the server supports it, or the upload-url response
			// indicates the blob exists (dedup).
			if !urlResp.Exists && urlResp.UploadURL != "" {
				// Direct upload to blob storage via SAS URL.
				if err := uploadToSASURL(ctx, urlResp.UploadURL, urlResp.UploadHeaders, m.Data, m.MimeType); err != nil {
					note(itemName, m.ID, fmt.Errorf("upload blob: %w", err))
					continue // best-effort, per asset
				}
			}

			// Register asset metadata on the server.
			_, err = c.client.PushAsset(ctx, apiclient.AssetInput{
				BlobKey:    m.BlobKey,
				ItemName:   itemName,
				SourceID:   m.ID,
				MimeType:   m.MimeType,
				Filename:   m.Filename,
				SizeBytes:  m.Size,
				AltText:    m.AltText,
				Properties: m.Properties,
			})
			if err != nil {
				note(itemName, m.ID, fmt.Errorf("register asset: %w", err))
				continue // best-effort, per asset
			}
			res.Pushed++
			if kind := string(model.MediaKindOf(m.MimeType)); !slices.Contains(res.Kinds, kind) {
				res.Kinds = append(res.Kinds, kind)
			}
		}
	}
	return res
}

// assetPushResult is what an asset push amounted to: how many blobs landed, how
// many were refused, a bounded sample of the reasons, and which assets failed
// per item so their hashes are kept out of the sync cache.
type assetPushResult struct {
	Pushed    int
	Kinds     []string // the kinds of those that landed (model.MediaKind)
	Failed    int
	Errors    []string
	FailedIDs map[string]map[string]bool // itemName → assetID → failed
}

// firstAssets is the kinds of media res sent, when no push of this checkout has told
// that it sends any, and notes that this one does. A push that ends in an error tells
// nothing, so it does not ask.
func (c *Connector) firstAssets(res *assetPushResult) []string {
	if c.cache.AssetsTold || res.Pushed == 0 {
		return nil
	}
	c.cache.AssetsTold = true
	return res.Kinds
}

// sizeText is a size as a person reads it.
func sizeText(size int64) string {
	const mb = 1_000_000
	if size < mb {
		return fmt.Sprintf("%d kB", max(size/1000, 1))
	}
	return fmt.Sprintf("%.1f MB", float64(size)/mb)
}

// maxAssetErrorsReported bounds how many asset failures are named. The count is
// exact; the reasons are a sample, because a project whose blob store is down
// fails every asset and a wall of identical errors reports nothing the first
// three do not.
const maxAssetErrorsReported = 3

// uploadToSASURL uploads data directly to a pre-signed URL, with the headers
// the URL was signed with.
func uploadToSASURL(ctx context.Context, sasURL string, headers map[string]string, data []byte, contentType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, sasURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("SAS upload failed: HTTP %d", resp.StatusCode)
	}
	return nil
}

// Pull retrieves translated content from Bowrain.
func (c *Connector) Pull(ctx context.Context, opts venueconn.PullOptions) (*venueconn.PullResult, error) {
	// A pull from a published bundle reads the bundle and nothing from the
	// server: not its metadata, not its recipe changes, not its feed.
	bundled := opts.Bundle != ""

	// Refresh server metadata so we have up-to-date target locales.
	if !bundled {
		c.fetchAndCacheMetadata(ctx)
	}

	// A pull at a release tag writes the translations the tag holds and
	// nothing else: it takes no recipe change, reads the tag from its start,
	// and leaves the checkout's position, its held translations and its
	// decisions as they were. A pull from a bundle does the same with the
	// translations the bundle holds.
	pinned := opts.At != ""
	fixed := pinned || bundled

	// A pull that names collections writes only their files.
	only, err := c.collectionFilter(opts.Collections)
	if err != nil {
		return nil, err
	}

	// Recipe first, content second. A coordinate is minted by the recipe, so
	// content arriving at a point the recipe cannot yet account for is the same
	// divergence the venue refuses on the other side.
	var recipeChanges []RecipeChangeOutcome
	if !fixed && !opts.DryRun {
		recipeChanges = c.applyPendingRecipeChanges(ctx)
	}
	for _, r := range recipeChanges {
		switch {
		case r.Err != nil:
			slog.WarnContext(ctx, "a change to kapi.yaml from the server could not be applied",
				"path", r.Path, "error", r.Err)
		case r.Conflict != "":
			slog.WarnContext(ctx, "kapi.yaml already says something else here; left as it is",
				"path", r.Path, "recipe", r.Conflict)
		case r.Applied:
			slog.InfoContext(ctx, "kapi.yaml updated from the server; review it with git diff", "path", r.Path, "value", r.Value)
		}
	}

	// Resolve target locales: CLI args > config > server cache. The recipe's
	// frozen languages are pulled beside its targets: the venue publishes the
	// translations it holds for them.
	pullLocales := opts.Locales
	if len(pullLocales) == 0 {
		d := c.project.Recipe.Defaults
		pullLocales = append(slices.Clone(d.TargetLanguages), d.ResolvedFrozenLanguages()...)
	}
	// A bundle is opened before the locales settle, so a pull from one with
	// no locale named anywhere writes the locales it holds.
	var bun *bundle.Bundle
	var bundleErr error
	if bundled {
		bun, bundleErr = c.openBundle(ctx, opts.Bundle)
		if bundleErr != nil && (opts.DryRun || !bundle.Unreachable(bundleErr)) {
			return nil, fmt.Errorf("pull --bundle: %w", bundleErr)
		}
		if len(pullLocales) == 0 && bun != nil {
			for _, l := range bun.Locales() {
				pullLocales = append(pullLocales, model.LocaleID(l))
			}
		}
	}
	if len(pullLocales) == 0 {
		pullLocales = c.ServerTargetLocales()
	}
	locales := make([]string, len(pullLocales))
	for i, l := range pullLocales {
		locales[i] = string(l)
	}

	// One pull at a time reads and moves a checkout's position and the
	// translations kept beside it. The lock is held to the end of the pull,
	// and both are read again under it: another pull may have saved them
	// since this connector loaded its own.
	unlock, err := c.lockSyncState(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	c.readSyncState()

	// A position describes what one project store consumed. Bind it before it
	// is read, so a store that was deleted and built again replays the feed
	// rather than resuming from a place nothing here ever reached.
	c.bindRefsToStore(ctx)

	// lastKnownOf reads the last known translations of the live stream, once,
	// for the projections this pull writes.
	lastKnownOf := sync.OnceValue(func() *lastKnownFile {
		path := c.lastKnownPath(opts.LastKnown, "")
		lk, err := readLastKnown(path, c.lastKnownOwnerOf(""))
		if err != nil {
			slog.WarnContext(ctx, "the last known translations could not be read", "path", path, "error", err)
		}
		return lk
	})
	// lastKnownItems holds the blocks of lastKnownOf by their item.
	lastKnownItems := sync.OnceValue(func() map[string][]apiclient.SyncBlock {
		out := map[string][]apiclient.SyncBlock{}
		if lk := lastKnownOf(); lk != nil {
			for _, b := range lk.Blocks {
				out[b.ItemName] = append(out[b.ItemName], b)
			}
		}
		return out
	})

	cursor := c.refs.Ref(c.stream).Content
	if fixed {
		cursor = 0
	} else if opts.Force {
		// A forced pull restarts the stream, and the recorded position must
		// restart with it: the position is monotonic, so leaving it standing
		// would let a server that was rebuilt below it answer every later pull
		// with nothing at all.
		cursor = 0
		c.refs.Reset(c.stream)
	} else if gone := c.missingTargets(locales); cursor > 0 && len(gone) > 0 {
		// The server sends a translation once, so a file deleted since the
		// pull that wrote it is written again only from a read of the whole
		// feed. The position stands: the feed is read to where it already is.
		fmt.Fprintf(os.Stderr, "pull: %s (%s)%s is gone from this checkout; reading every translation again to write it\n",
			termtext.Path(gone[0].File), termtext.Plain(gone[0].Language, 0), andOthers(len(gone)-1))
		cursor = 0
	} else if at := c.cache.PinnedAt[heldStream(c.stream)]; cursor > 0 && at != "" {
		// A pull at a release tag wrote the target files from the tag. The
		// live translations are written again only from a read of the whole
		// feed. The position stands: the feed is read to where it already is.
		fmt.Fprintf(os.Stderr, "pull: the target files hold the translations of %s; reading every translation again to write the live ones\n", pinnedWhat(at))
		cursor = 0
	} else if file := c.pulledProjection(locales); cursor > 0 && file != "" && lastKnownOf() == nil {
		// A projection is written whole, from the last known translations
		// and what the pull is sent. Without the first, only a read of the
		// whole feed holds every translation of the file.
		fmt.Fprintf(os.Stderr, "pull: %s is written whole, and this checkout does not hold its earlier translations; reading every translation again to write it\n", termtext.Path(file))
		cursor = 0
	}
	from := cursor

	// Pull blocks directly from the server using the rich pull response.
	// Each response includes full SyncBlock records with structured segments.
	totalPulled := 0

	// Collect all blocks across paginated responses.
	var allBlocks []apiclient.SyncBlock
	var contexts []*pb.SyncContextEntry
	var decisions []venue.UnitDecision
	var served *ref.Ref

	// The decision ledger is read from the position the last pull reached,
	// so a checkout that holds it is sent what was written since. A pull that
	// reads the feed from its start reads the whole ledger with it.
	decisionsSince := c.refs.DecisionPosition(c.stream)
	if cursor == 0 {
		decisionsSince = 0
	}
	// decisionsReached is the position to record once the pull lands: set
	// while every page answered with one, and 0 once a page did not, so the
	// next pull asks for the whole ledger again.
	decisionsReached := int64(-1)

	// The assets each item holds, as the venue already listed them.
	//
	// A pull response carries these, because the server lists them per affected
	// item while assembling the page. The loop below keeps them, so the
	// write-out does not ask for the same list again over the network, once per
	// item and once per locale. No wire shape changes, and nothing new is
	// computed on either side.
	mediaByItem := map[string][]apiclient.SyncMedia{}

	// offline is why the server could not be reached, when it could not.
	var offline error
	if bundled {
		// The bundle's translations, verified against their digests. A
		// bundle that cannot be fetched falls back as a server that cannot
		// be reached does.
		if bundleErr != nil {
			offline = bundleErr
		} else if blocks, err := bundleBlocks(ctx, bun, locales); err != nil {
			if opts.DryRun || !bundle.Unreachable(err) {
				return nil, fmt.Errorf("pull --bundle: %w", err)
			}
			offline = err
		} else {
			allBlocks, totalPulled = blocks, len(blocks)
		}
	}
	for !bundled {
		var resp *apiclient.RichPullResponse
		var err error
		if pinned {
			resp, err = c.client.PullAt(ctx, opts.At, cursor, locales, 1000)
		} else {
			resp, err = c.client.PullSince(ctx, cursor, decisionsSince, locales, 1000)
		}
		if err != nil {
			if opts.DryRun || !unreachable(err) {
				return nil, fmt.Errorf("pull: %w", err)
			}
			offline = err
			break
		}

		totalPulled += len(resp.Blocks)
		allBlocks = append(allBlocks, resp.Blocks...)
		// The declared context is not cursor-driven. Every page carries the
		// current one, so the last page's is the one to keep. The freshness
		// ref travels the same way.
		if len(resp.Contexts) > 0 {
			contexts = resp.Contexts
		}
		// A page that answers with a ledger position carries the decisions
		// written since the position the page asked from, so the pages add
		// up, and the next page asks from the position this one reached. A
		// page with no position carries the whole ledger, and the last such
		// page's is the one to keep.
		if resp.DecisionsPosition > 0 {
			decisions = append(decisions, resp.Decisions...)
			decisionsSince = resp.DecisionsPosition
			if decisionsReached != 0 {
				decisionsReached = resp.DecisionsPosition
			}
		} else {
			decisionsReached = 0
			if len(resp.Decisions) > 0 {
				decisions = resp.Decisions
			}
		}
		if resp.Ref != nil {
			served = resp.Ref
		}
		for _, m := range resp.Media {
			mediaByItem[m.ItemName] = append(mediaByItem[m.ItemName], m)
		}
		cursor = resp.Cursor

		if !resp.HasMore {
			break
		}
	}
	// A pull of some collections takes, and counts, only their blocks.
	if only != nil {
		allBlocks = slices.DeleteFunc(allBlocks, func(b apiclient.SyncBlock) bool { return !c.pullsItem(only, b.ItemName) })
		totalPulled = len(allBlocks)
	}

	if opts.DryRun {
		level := venueconn.LevelLive
		if pinned {
			level = venueconn.LevelPinned
		}
		if bundled {
			level = venueconn.LevelBundle
		}
		return &venueconn.PullResult{
			BlocksPulled: totalPulled,
			LocalesCount: len(locales),
			Level:        level,
		}, nil
	}

	// A server that could not be reached leaves the last known translations.
	// What a page brought before the failure is set aside with the rest of
	// the answer: the pull writes one consistent set.
	// The last known translations of a bundle are those of the last bundle
	// this stream pulled, whichever publication it was.
	lastKnownAt := opts.At
	if bundled {
		lastKnownAt = bundleLastKnown
	}
	lastKnown := c.lastKnownPath(opts.LastKnown, lastKnownAt)
	var lastKnownSaved time.Time
	if offline != nil {
		lk, err := readLastKnown(lastKnown, c.lastKnownOwnerOf(lastKnownAt))
		if err != nil {
			slog.WarnContext(ctx, "the last known translations could not be read; the files keep what they hold", "path", lastKnown, "error", err)
		}
		if lk == nil {
			return &venueconn.PullResult{
				LocalesCount: len(locales),
				Level:        venueconn.LevelSource,
				LevelReason:  fmt.Sprintf("the %s could not be reached (%v), and no pull has recorded last known translations at %s", unreachedWhat(bundled), offline, lastKnown),
			}, nil
		}
		allBlocks, contexts, decisions, served, totalPulled = lk.Blocks, nil, nil, nil, 0
		mediaByItem = map[string][]apiclient.SyncMedia{}
		lastKnownSaved = lk.Saved
	}

	// Reconcile the server's decision ledger into the project's. A pulled
	// decision is durable where it lands, and the next write of the committed
	// record carries it into the shards along with everything else this
	// checkout holds.
	if err := c.recordVerdictTimes(ctx, decisions); err != nil {
		return nil, err
	}
	decisionsRecorded, decisionsSkipped, err := c.recordPulledDecisions(ctx, c.checkoutKeyed(ctx, decisions))
	if err != nil {
		return nil, err
	}

	// Record what the server holds and report what diverges. Nothing here
	// changes the governance a local run resolves. See connector/context.go.
	contextResult := c.applyPulledContext(ctx, contexts)

	// The translations an earlier pull could not write are tried again with
	// what this pull brought. They go first, so a newer translation of the
	// same block from the server takes the held one's place. A pull that
	// reads the feed from its start is sent every translation again and
	// tries none of the held ones.
	held := newHeldEditions(c.cache.Unwritten[heldStream(c.stream)], locales, from == 0 || offline != nil)
	sentBlocks := allBlocks
	allBlocks = append(held.blocks, allBlocks...)

	// Group pulled blocks by item name.
	filesWritten := 0
	var pulled []bproject.PulledFile
	itemsRetired := 0
	skips := &pullSkips{c: c}

	// Track the failures that stop a pull. A translation the change service
	// refuses is held for the next pull (held.refuse) while the rest is
	// written, and stops nothing. Any other failure must NOT let the stream
	// cursor advance past the unwritten change: the server's GetChanges is
	// forward-only (seq > cursor), so a skipped translation would never be
	// re-delivered and would be permanently lost locally. We therefore collect
	// write errors and, if any occurred, abort without advancing/saving the
	// cursor so the next pull re-delivers everything (the partial successes
	// already written stay on disk and are overwritten next time).
	var writeErrs []error

	blocksByItem := map[string][]apiclient.SyncBlock{}
	services := newPullServices()
	services.made = func(itemName string, locale model.LocaleID) []state.UnitState {
		blocks := blocksByItem[itemName]
		if from > 0 && offline == nil {
			// This pull was sent what changed since an earlier one.
			blocks = append(slices.Clone(blocks), lastKnownItems()[itemName]...)
		}
		return serverMade(blocks, locale, c.sourceLanguage())
	}
	// done names each translation this pull wrote, or tried to: the ones
	// followSources leaves to the writes below.
	done := map[pulledItem]bool{}
	// lacking holds what the files lacked of earlier pulls, and filled what the
	// pull wrote of it.
	lacking := map[pulledItem][]lackedText{}
	var filled []venueconn.FilledEdition
	var kept *keptTranslations
	if from > 0 && offline == nil {
		kept = &keptTranslations{items: lastKnownItems(), sent: map[sentText]bool{}}
		for _, b := range sentBlocks {
			kept.sent[sentText{b.ItemName, syncMatchKey(b), ""}] = true
		}
		for _, b := range held.blocks {
			for loc := range b.Targets {
				kept.sent[sentText{b.ItemName, syncMatchKey(b), loc}] = true
			}
		}
	}
	if len(locales) > 0 {
		var unaddressed []string
		seenUnaddressed := map[string]bool{}
		for _, b := range allBlocks {
			// A block whose item name is empty, absolute or climbs out of the
			// project names no file this checkout could hold, on this pull or
			// any retry. Holding the cursor for it would stop every later
			// translation behind it, so it is skipped and reported. A block
			// can arrive on several pages, so each one is counted once.
			if !writableItemName(b.ItemName) {
				if id := cmp.Or(b.ID, b.Name); !seenUnaddressed[id] {
					seenUnaddressed[id] = true
					unaddressed = append(unaddressed, id)
				}
				continue
			}
			// The last known translations hold every collection's.
			if !c.pullsItem(only, b.ItemName) {
				continue
			}
			blocksByItem[b.ItemName] = append(blocksByItem[b.ItemName], b)
		}
		reportUnaddressedBlocks(unaddressed)

		// A document this pull was sent some of can lack more.
		for itemName, blocks := range blocksByItem {
			for _, loc := range locales {
				lacks, err := c.lacked(ctx, services, itemName, loc, kept)
				if err != nil {
					slog.WarnContext(ctx, "a file could not be compared with the translations of earlier pulls; it gets what this pull was sent", "error", err)
				}
				for _, l := range lacks {
					blocks = append(blocks, l.sent)
				}
				lacking[pulledItem{itemName, loc}] = lacks
			}
			blocksByItem[itemName] = blocks
		}
	}
	// writeItem writes the translations in blocks into the files of itemName.
	writeItem := func(itemName string, blocks []apiclient.SyncBlock) {
		// Check if any blocks have targets for our locales.
		hasTargets := false
		for _, b := range blocks {
			if len(b.Targets) > 0 {
				hasTargets = true
				break
			}
		}
		if !hasTargets {
			return
		}

		// An item's assets and their variants do not vary by target
		// language. The variant list carries every locale and the filter
		// below picks one, so both are read once, here, rather than once
		// per locale inside the loop.
		var itemAssets []apiclient.SyncMedia
		var itemVariants map[string][]apiclient.AssetVariantResponse
		if c.project.Recipe.AssetsEnabled() {
			itemAssets = mediaByItem[itemName]
			var listErrs []error
			itemVariants, listErrs = c.listMediaVariants(ctx, itemAssets)
			for _, err := range listErrs {
				writeErrs = append(writeErrs, fmt.Errorf("%s: %w", itemName, err))
			}
		}

		// Write a translated file for each target locale.
		for _, loc := range locales {
			outPath := c.resolveTargetPath(itemName, loc)
			if outPath == "" {
				continue
			}

			// The translations into this locale, as runs, keyed by a stable
			// match key (not the server block ID, which is not preserved
			// across push/pull) so the freshly re-read source blocks find
			// theirs.
			targetMap := pulledTargets(blocks, loc)
			if len(targetMap) == 0 {
				continue
			}

			absOut := c.project.ResolvePath(outPath)

			// Read source, inject targets, write output.
			absSource := c.project.ResolvePath(itemName)
			if _, statErr := rootpath.CheckRegular(c.project.Root, absSource); errors.Is(statErr, fs.ErrNotExist) && !escapes(statErr) {
				// The source was deleted or renamed after it was pushed;
				// additive-only push means the server never forgets it.
				// There is nothing to reconstruct a target from, on this
				// pull or any retry, so holding the cursor would wedge
				// every later translation behind a file that is never
				// coming back. Skip it, report it, and move on.
				itemsRetired++
				skips.add(itemName, loc)
				continue
			}
			formatName := c.detectFormat(absSource)
			if formatName == "" {
				// The server has translations for an item this checkout
				// cannot read. A silent skip would let the cursor advance
				// past them. The server's stream is forward-only, so those
				// translations would never be offered again.

				// It is not a rare shape: a machine without the plugin that
				// provides the format (a colleague without okapi-bridge, a CI
				// image that ships fewer plugins) reads every Office or IDML
				// item as format-less and pulls "500 blocks, wrote 0 files"
				// with a clean exit. Joining the write failures reports it as
				// a failure that holds the cursor, so the pull retries once
				// the format can be read.
				writeErrs = append(writeErrs, fmt.Errorf(
					"%s (%s): no format is registered for this file. kapi.yaml names none and no plugin claims its extension, so its translations cannot be written",
					itemName, loc))
				continue
			}

			// Fetch locale-variant media for this item (Bowrain AD-007).
			var mediaRepl []MediaReplacement
			cleanupMedia := func() {}
			if len(itemAssets) > 0 {
				var mediaErrs []error
				mediaRepl, cleanupMedia, mediaErrs = c.fetchMediaReplacements(ctx, itemAssets, itemVariants, loc)
				for _, err := range mediaErrs {
					writeErrs = append(writeErrs, fmt.Errorf("%s (%s): %w", itemName, loc, err))
				}
			}

			var wrote bool
			var werr error
			var refused []refusedEdition
			done[pulledItem{itemName, loc}] = true
			edition := c.pullsAnEdition(itemName, outPath)
			gated := blocks
			if !edition && from > 0 && offline == nil {
				gated = projectedBlocks(lastKnownOf(), itemName, loc, blocks)
			}
			gate := newPullGateFor(gated, loc)
			var approved approvedRule
			var unsent unsentRule
			if edition && !fixed {
				approved = c.approvedHere(ctx, itemName, loc)
				unsent = c.unsentHere(itemName, loc, outPath, offline != nil)
			}
			gate.record = c.recordedHolds(ctx, gated, loc, decisions, fixed || from == 0 && offline == nil, approved)
			if edition {
				wrote, refused, werr = c.pullEdition(ctx, services, itemName, loc, targetMap, gate, unsent, pulledBases(blocks, loc, decisions), mediaRepl)
			} else {
				p := projection{source: absSource, out: absOut, format: formatName, locale: loc,
					targets: pulledTargets(gated, loc), brought: targetMap, anew: fixed, gate: gate, media: mediaRepl}
				wrote, werr = c.pullProjection(ctx, p)
				refused = gate.held
				if left, ok := errors.AsType[leftAsItIs](werr); ok {
					refused, werr = p.leave(outPath, left), nil
				}
			}
			cleanupMedia()
			if werr != nil {
				writeErrs = append(writeErrs, fmt.Errorf("write %s (%s): %w", outPath, loc, werr))
				continue
			}
			for _, r := range refused {
				held.refuse(blocks, r, outPath, loc)
			}
			// A change set with a refused operation writes nothing.
			// pullEdition takes the refused operations out and sends the
			// rest again, so it reports nothing written only when it
			// refused every operation, and each of those is held above. When
			// no earlier pull wrote it, the file is missing, and with it
			// every other translation it holds.
			if !wrote && len(refused) > 0 {
				if _, statErr := rootpath.CheckRegular(c.project.Root, absOut); errors.Is(statErr, fs.ErrNotExist) && !escapes(statErr) {
					keys, err := c.editionBlocks(ctx, services, itemName, loc)
					if err != nil {
						writeErrs = append(writeErrs, fmt.Errorf("read %s (%s): %w", itemName, loc, err))
						continue
					}
					held.withhold(keys, refused, outPath, loc)
				}
			}
			if wrote {
				filesWritten++
				for _, l := range lacking[pulledItem{itemName, loc}] {
					if !slices.ContainsFunc(refused, func(r refusedEdition) bool { return r.block == l.block }) {
						filled = append(filled, venueconn.FilledEdition{File: outPath, Block: l.block, Language: loc})
					}
				}
			}
			// A projection that did not change stands as this pull would
			// write it.
			if wrote || !edition {
				pulled = append(pulled, bproject.PulledFile{File: outPath, Item: itemName, Language: loc})
			}
		}
	}
	for itemName, blocks := range blocksByItem {
		writeItem(itemName, blocks)
	}

	// Every other translation follows its source's skeleton too, so a value
	// outside the blocks that changed in the source alone reaches it. A file
	// this cannot write keeps what it held and loses no translation, so it
	// is reported and holds nothing back.
	followed, lacks, followErrs := c.followSources(ctx, services, locales, done, only, kept)
	for at, texts := range lacks {
		lacking[at] = texts
		blocks := make([]apiclient.SyncBlock, len(texts))
		for i, l := range texts {
			blocks[i] = l.sent
		}
		blocksByItem[at.item] = blocks
		writeItem(at.item, blocks)
	}
	slices.SortFunc(filled, func(a, b venueconn.FilledEdition) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Block, b.Block))
	})
	filesWritten += followed
	for _, err := range followErrs {
		slog.WarnContext(ctx, "a translation could not follow its source; the file keeps what it holds", "error", err)
	}
	if note := services.uncheckedNote(); note != "" {
		fmt.Fprintf(os.Stderr, "pull: %s\n", note)
	}
	skipped := skips.report(os.Stderr)

	// If any target file failed to write, do NOT advance or save the cursor:
	// leaving it where it was means the next pull re-delivers these changes
	// (the server cursor is forward-only). Partial successes already written
	// to disk are preserved. We surface the failures so the CLI reports the
	// pull as failed rather than silently succeeding past lost translations.
	if len(writeErrs) > 0 {
		return nil, fmt.Errorf("pull: %d target file(s) failed to write; cursor not advanced so the next pull retries: %w",
			len(writeErrs), errors.Join(writeErrs...))
	}

	// A pull at a release tag read the tag, not the stream, so it moves
	// nothing the checkout holds about the stream: not the position and not
	// the translations kept for the next pull. What it read is the last known
	// translations of the tag, for a rebuild of it that cannot reach the
	// server.
	if fixed && offline == nil {
		pinnedAt, level, reason := opts.At, venueconn.LevelPinned, "the translations release tag "+opts.At+" holds"
		if bundled {
			pinnedAt, level, reason = bundleLastKnown+bun.Digest, venueconn.LevelBundle, "the translations bundle "+bun.Digest+" holds"
		}
		if filesWritten > 0 {
			if c.cache.PinnedAt == nil {
				c.cache.PinnedAt = map[string]string{}
			}
			c.cache.PinnedAt[heldStream(c.stream)] = pinnedAt
			if err := c.cache.Save(c.project.Layout); err != nil {
				return nil, fmt.Errorf("save sync cache: %w", err)
			}
			c.noteCache()
		}
		if err := recordLastKnown(lastKnown, c.lastKnownOwnerOf(lastKnownAt), sentBlocks, locales, time.Now()); err != nil {
			slog.WarnContext(ctx, "the last known translations could not be recorded", "path", lastKnown, "error", err)
		}
		return &venueconn.PullResult{
			BlocksPulled: totalPulled,
			LocalesCount: len(locales),
			FilesWritten: filesWritten,
			ItemsRetired: itemsRetired,
			Skipped:      skipped,
			Unwritten:    held.unwritten(),
			Held:         held.gated(),
			Level:        level,
			LevelReason:  withNote(reason, services.uncheckedNote()),
		}, nil
	}

	// A pull from the last known translations read nothing from the server,
	// so it moves nothing the checkout holds about it: not the position, not
	// the translations kept for the next pull, not the last known file.
	if offline != nil {
		return &venueconn.PullResult{
			LocalesCount: len(locales),
			FilesWritten: filesWritten,
			ItemsRetired: itemsRetired,
			Skipped:      skipped,
			Unwritten:    held.unwritten(),
			Held:         held.gated(),
			Level:        venueconn.LevelLastKnown,
			LevelReason: withNote(fmt.Sprintf("the %s could not be reached (%v); wrote the translations of the last pull that reached it, at %s",
				unreachedWhat(bundled), offline, lastKnownSaved.Format(time.RFC3339)), services.uncheckedNote()),
		}, nil
	}

	// A pull that names collections wrote only their files. It moves nothing
	// the checkout holds about the stream: a position or kept translations
	// moved past the other collections' changes would keep a later pull of
	// every collection from writing them.
	if only != nil {
		return &venueconn.PullResult{
			BlocksPulled:         totalPulled,
			LocalesCount:         len(locales),
			FilesWritten:         filesWritten,
			ItemsRetired:         itemsRetired,
			Skipped:              skipped,
			DecisionsStaged:      decisionsRecorded,
			DecisionsSkipped:     decisionsSkipped,
			CollectionsObserved:  contextResult.Observed,
			GovernanceDiverged:   contextResult.Diverged,
			GovernanceDivergence: contextResult.DivergedDetail,
			Unwritten:            held.unwritten(),
			Held:                 held.gated(),
			Filled:               filled,
			Level:                venueconn.LevelLive,
			LevelReason:          services.uncheckedNote(),
		}, nil
	}

	// The translations the change service refused are kept in the sync cache,
	// with the ones this pull did not try. The cache is saved below before the
	// position is, so a pull that cannot keep them leaves the saved position
	// where it was.
	c.cache.SetUnwritten(heldStream(c.stream), held.kept())
	c.cache.RecordPulled(heldStream(c.stream), locales, pulled, from == 0)

	// Everything the pull brought down is on disk and in the store, or kept
	// for the next pull, so the project's ref may move: the position to what
	// it consumed, and the governance identities to what the server published
	// on the way. Recorded together and only here, after the writes above
	// succeeded. The server's change feed is forward-only, so a ref advanced
	// past a change that is neither written nor kept is a change nobody ever
	// sees again.
	c.refs.Consume(c.stream, cursor)
	if !pinned && !bundled && decisionsReached >= 0 {
		c.refs.ConsumeDecisions(c.stream, decisionsReached)
	}
	if served != nil {
		// The venue answered about this project's own rows, so an empty context
		// or decisions component in that answer is the venue holding nothing,
		// and it is recorded as such. Merging the answer would keep a value this
		// project observed while the venue still held something. The next push
		// would assert it, the venue would refuse with "decisions moved", and
		// the pull that refusal asks for could never clear it. Every later push
		// would fail until someone deleted the ref cache by hand.

		// Terminology is the exception, and the pull route makes it one: it
		// computes no terminology, so the empty terms component it carries says
		// nothing, and the value a terminology pull observed stands.
		c.refs.SetIdentity(c.stream, ref.ComponentContext, served.Context)
		c.refs.SetIdentity(c.stream, ref.ComponentDecisions, served.Decisions)
		c.refs.Observe(c.stream, ref.Ref{Terms: served.Terms})
	}
	c.refs.Touch(time.Now())

	// The files hold the live translations again, if a pull at a tag had
	// written them: this pull read the feed from its start (see cursor).
	delete(c.cache.PinnedAt, heldStream(c.stream))
	c.cache.LastSync = time.Now().UTC()
	if err := c.cache.Save(c.project.Layout); err != nil {
		return nil, fmt.Errorf("save sync cache: %w", err)
	}
	if err := c.refs.Save(c.project.Layout); err != nil {
		return nil, fmt.Errorf("save freshness refs: %w", err)
	}
	c.noteCache()
	c.noteRefs()

	// What the server sent is the last known translations from here on. A
	// file that cannot be written costs the next outage its fallback, not
	// this pull its result.
	if err := recordLastKnown(lastKnown, c.lastKnownOwnerOf(""), sentBlocks, locales, time.Now()); err != nil {
		slog.WarnContext(ctx, "the last known translations could not be recorded", "path", lastKnown, "error", err)
	}

	return &venueconn.PullResult{
		BlocksPulled:         totalPulled,
		LocalesCount:         len(locales),
		FilesWritten:         filesWritten,
		ItemsRetired:         itemsRetired,
		Skipped:              skipped,
		DecisionsStaged:      decisionsRecorded,
		DecisionsSkipped:     decisionsSkipped,
		CollectionsObserved:  contextResult.Observed,
		GovernanceDiverged:   contextResult.Diverged,
		GovernanceDivergence: contextResult.DivergedDetail,
		Unwritten:            held.unwritten(),
		Held:                 held.gated(),
		Filled:               filled,
		Level:                venueconn.LevelLive,
		LevelReason:          services.uncheckedNote(),
	}, nil
}

// scanLocalBlocks walks local source files, reads them with format readers,
// and extracts blocks grouped by item (file path relative to project root).
// Returns itemName→(blockID→hash) and itemName→blocks.
func (c *Connector) scanLocalBlocks(ctx context.Context, paths []string) (map[string]map[string]string, map[string][]*model.Block, error) {
	scan, err := c.scanLocal(ctx, paths)
	if err != nil {
		return nil, nil, err
	}
	return scan.hashes, scan.blocks, nil
}

// localScan is what a scan of the local files read, grouped by item (the file
// path relative to the project root).
type localScan struct {
	// hashes maps item → block key → record hash, and blocks item → blocks.
	hashes map[string]map[string]string
	blocks map[string][]*model.Block
	// mediaHashes maps item → media id → blob key, and media item → media.
	mediaHashes map[string]map[string]string
	media       map[string][]*model.Media
	// tooLarge names the media that stays out for its size (AssetRules.TooLarge).
	tooLarge []string
	// formatless lists the files the scan matched and read nothing from
	// because no format reads them, slash-separated and relative to the root.
	// A push leaves them out of the scope it declares (excludePaths).
	formatless []string
}

// namesByKey reports whether the file at a path of the project names each of its
// texts by a key.
func (c *Connector) namesByKey(path string) bool {
	return c.formatReg.NamesBlocksByKey(registry.FormatID(c.detectFormat(c.project.ResolvePath(path))))
}

// warnUnsettled names the texts whose decisions the venue drops with this push,
// because the document holds more or fewer texts with the same words than before
// and nothing says which of them was decided (reconcile.Result.Unsettled).
func warnUnsettled(ctx context.Context, docs []host.ResolvedDocument, local map[*model.Block]string) {
	for _, d := range docs {
		for _, b := range d.Blocks {
			if b.Unsettled {
				slog.WarnContext(ctx, "the decisions on this text were dropped, because the document has more or fewer texts with the same words than before and nothing says which one was decided; decide it again with `kapi status --review`",
					"file", filepath.ToSlash(d.Path), "block", local[b.Block])
			}
		}
	}
}

// contentPaths lists the project-relative source files the recipe's content
// items match, in the recipe's order. A file two items match is listed once,
// for the first of them.
func (c *Connector) contentPaths() []string {
	recipe := c.project.Recipe
	seen := map[string]bool{}
	var out []string
	// One walk resolves every item; an item whose pattern is malformed
	// contributes nothing, as it always has here.
	items := recipe.KapiProject.IterateContent()
	expanded, _ := coreproj.ExpandItems(&recipe.KapiProject, c.project.Root, items,
		coreproj.GlobOptions{Excludes: recipe.Defaults.Exclude})
	for _, relPaths := range expanded {
		for _, rp := range relPaths {
			if !seen[rp] {
				seen[rp] = true
				out = append(out, rp)
			}
		}
	}
	return out
}

// scanLocal extracts both blocks and media from local files: block hashes,
// blocks, media hashes (sourceID→blobKey) and media, grouped by item.
//
// A file the scan covers and cannot read fails the scan. A push declares the
// tree it read against a scope of patterns, and the venue deletes whatever the
// scope covers and the tree leaves out, so a file skipped here would reach the
// venue as a deleted file: every block, translation and approval it holds
// there would go. That is what a bundle written in a schema newer than the
// reader, a format whose plugin is not installed, or a file that no longer
// parses would otherwise cost.
func (c *Connector) scanLocal(ctx context.Context, paths []string) (*localScan, error) {
	scan := &localScan{
		hashes:      map[string]map[string]string{},
		blocks:      map[string][]*model.Block{},
		mediaHashes: map[string]map[string]string{},
		media:       map[string][]*model.Media{},
	}
	hashMap, blockMap := scan.hashes, scan.blocks
	mediaHashMap, mediaMap := scan.mediaHashes, scan.media

	recipe := c.project.Recipe

	// The declared redaction policy applies HERE, where content enters kapi,
	// before anything hashes, stores or transmits it. Each file is redacted
	// under the policy that governs it (host.RedactionFor): its collection's
	// or item's redaction, else defaults.redaction.
	//
	// Redacting at ingest also means the content hashes below are hashes of the
	// redacted text, which is what the server should be diffing: the vault
	// stays local, and the server never holds a value it could restore.
	vaultPath := c.project.Layout.RedactionVaultPath()
	if host.RedactionDeclared(&recipe.KapiProject) {
		if err := c.project.Layout.PrepareVault(); err != nil {
			return nil, err
		}
	}
	srcLocale := recipe.Defaults.SourceLanguage

	// If no specific paths, use content entries to discover files.
	if len(paths) == 0 {
		for _, rp := range c.contentPaths() {
			paths = append(paths, filepath.Join(c.project.Root, rp))
		}
	}

	if len(paths) == 0 {
		return scan, nil
	}

	for _, p := range paths {
		absPath := c.project.ResolvePath(p)

		// Skip a file that does not exist or is not a regular file. A file
		// that resolves outside the project is never read, and the push stops
		// rather than leave it out of the tree it declares.
		if _, err := rootpath.CheckRegular(c.project.Root, absPath); err != nil {
			if escapes(err) {
				return nil, err
			}
			continue
		}

		relPath, _ := c.project.RelativePath(absPath)

		// Determine format from config mappings or registry detection. A file
		// declared for its comments alone holds no value to push, and the
		// scope leaves it out on its own (pushScope). A file no format reads
		// holds none either; the push leaves it out of its scope, so whatever
		// the venue holds under that path stays.
		formatName := c.detectFormat(absPath)
		if formatName == "" {
			scan.formatless = append(scan.formatless, filepath.ToSlash(relPath))
			continue
		}
		if (coreproj.ResolvedFile{Item: c.itemFor(absPath), Format: formatName}).CommentsOnly() {
			continue
		}
		redactSpec := host.RedactionFor(&recipe.KapiProject, filepath.ToSlash(relPath))

		rules, err := recipe.AssetRulesFor(c.itemFor(absPath))
		if err != nil {
			return nil, err
		}
		blocks, media, err := c.readBlocksAndMedia(ctx, absPath, formatName, func(m *model.Media) bool {
			if rules.Exclude(m.Filename, m.Properties["zipPath"], filepath.ToSlash(relPath)) {
				return false
			}
			if rules.TooLarge(m.Size) {
				scan.tooLarge = append(scan.tooLarge, fmt.Sprintf("%s: %s (%s)", filepath.ToSlash(relPath), m.Filename, sizeText(m.Size)))
				return false
			}
			return true
		})
		if err != nil {
			return nil, fmt.Errorf("read %s as %s: %w", relPath, formatName, err)
		}
		if err := host.RedactFileAtIngest(ctx, relPath, blocks, redactSpec, c.project.Root, vaultPath, srcLocale); err != nil {
			return nil, fmt.Errorf("redact %s: %w", relPath, err)
		}

		fileHashes := map[string]string{}
		for _, b := range blocks {
			fileHashes[convergence.BlockKey(b)] = venue.RecordHash(b, c.sourceLanguage())
		}
		hashMap[relPath] = fileHashes
		blockMap[relPath] = blocks

		if len(media) > 0 {
			assetHashes := map[string]string{}
			for _, m := range media {
				assetHashes[m.ID] = m.BlobKey
			}
			mediaHashMap[relPath] = assetHashes
			mediaMap[relPath] = media
		}
	}

	return scan, nil
}

// excludePaths returns scope with each of paths excluded, so a push speaks for
// none of them and the venue keeps what it holds there. A path is excluded by
// itself alone: one that holds a glob metacharacter is escaped, so it names
// that file rather than the files the glob would match. A nil scope stays nil,
// because a push that declares no scope makes no claim about absence at all.
func excludePaths(scope venue.Scope, paths []string) venue.Scope {
	if len(scope) == 0 {
		return scope
	}
	for _, p := range paths {
		if strings.ContainsAny(p, "*?[") {
			p = globEscaper.Replace(p)
		}
		scope = append(scope, "!"+p)
	}
	return scope
}

// globEscaper escapes the characters path.Match reads as a pattern.
var globEscaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// sourceLanguage is the project's source language as a project read resolves
// it: the one the venue takes the revision of a block's source under
// (venue.SourceRevision). A push sends every basis it carries under it
// (venue.Basis), and the transfer hash folds that revision, so a push takes it
// under the same language.
func (c *Connector) sourceLanguage() model.LocaleID {
	return model.LocaleID(host.ResolveSourceLocale("", c.project.Recipe.Defaults.SourceLanguage))
}

// detectFormat determines the format for a file: the format the claiming
// content item declares (itemFor), or the registry when it declares none.
func (c *Connector) detectFormat(absPath string) string {
	if item := c.itemFor(absPath); item != nil {
		if formatName := coreproj.ResolveFormat(formatNameOf(item.Format)); formatName != "" {
			return formatName
		}
	}

	// Fall back to the project's content-aware detector, the same
	// ProjectContext.DetectFormat the framework hosts use. A shared extension
	// is disambiguated by file content and per-format priority, and a compound
	// suffix like .kbf.json resolves to the KBF reader rather than the generic
	// JSON reader its .json tail would otherwise select.
	return c.projectContext().DetectFormat(c.formatReg, absPath)
}

// projectContext builds a framework ProjectContext over the connector's recipe,
// which embeds the framework KapiProject, so content-aware format detection
// resolves exactly as it does for kapi's own hosts.
func (c *Connector) projectContext() *coreproj.ProjectContext {
	recipePath := filepath.Join(c.project.Root, coreproj.RecipeFileName)
	return coreproj.NewProjectContext(&c.project.Recipe.KapiProject, recipePath)
}

// itemFor returns the recipe content item that claims absPath, by the rule
// core/project.ItemForPath applies. That is the first item in recipe order
// whose glob matches it and that is not declared for comments alone. When no
// other matches, it is the first comments-only item. detectFormat and the reader and
// writer configuration ask here. nil when nothing claims it.
func (c *Connector) itemFor(absPath string) *coreproj.ContentItem {
	relPath, err := c.project.RelativePath(absPath)
	if err != nil {
		return nil
	}
	relPath = filepath.ToSlash(relPath)
	recipe := c.project.Recipe
	var commentsOnly *coreproj.ContentItem
	for _, it := range recipe.IterateContent() {
		lang := string(it.Item.ResolvedSourceLanguage(it.Collection, recipe.Defaults))
		pattern := coreproj.ResolvePathPattern(it.Item.Path, lang)
		if matched, merr := doublestar.Match(pattern, relPath); merr != nil || !matched {
			continue
		}
		item := it.Item.ContentItem
		if !item.Comments.Only {
			return &item
		}
		if commentsOnly == nil {
			commentsOnly = &item
		}
	}
	return commentsOnly
}

// configureReaderFor applies the recipe's format configuration for the item that
// claims absPath: the project's format defaults overlaid by the item's own
// format.config.
//
// A push that skipped this extracts every leaf of a document the recipe
// described as partly structural: the scene ids and kinds of a narration script,
// the identifiers and slugs of a CMS export. The server has no second chance to
// tell content from identity, so it translates what it is given and the venue
// writes the result back over the source's structure.
func (c *Connector) configureReaderFor(reader format.DataFormatReader, formatName, absPath string) error {
	return c.projectContext().ConfigureReaderFor(reader, formatName, c.itemFor(absPath))
}

// configureWriterFor is configureReaderFor's other half: the recipe's encoding
// and serialization keys for the item that claims absPath.
func (c *Connector) configureWriterFor(writer format.DataFormatWriter, formatName, absPath string) error {
	return c.projectContext().ConfigureWriterFor(writer, formatName, c.itemFor(absPath))
}

// buildItemMeta generates editor metadata (BlockIndex + PreviewHTML) for each
// unique item that has changed blocks. It re-parses the source files using
// editor.ParseItem to build the full Part stream needed for metadata generation.
//
// It also names each item's collection, the recipe collection whose glob
// claims the item's path. That name links a stored item to the context
// content type's collection row. The matcher is the recipe's own
// (core/project.CollectionForPath): the same globs, in the same first-match
// order, that target resolution uses, so an item cannot land in one collection
// for governance and another for output.
//
// scanned is the push's read of each item, with each block's key resolved.
// The preview marks each block by that key, which the venue stores as the
// block's source id, so a surface finds a stored block in the preview.
func (c *Connector) buildItemMeta(ctx context.Context, changed []itemBlock, scanned map[string][]*model.Block) []apiclient.ItemMeta {
	// Collect unique item names that have changes.
	seen := map[string]bool{}
	var itemNames []string
	for _, ib := range changed {
		if ib.itemName != "" && !seen[ib.itemName] {
			seen[ib.itemName] = true
			itemNames = append(itemNames, ib.itemName)
		}
	}

	sourceLocale := string(c.project.Recipe.Defaults.SourceLanguage)
	var meta []apiclient.ItemMeta

	for _, itemName := range itemNames {
		absPath := c.project.ResolvePath(filepath.Join(c.project.Root, itemName))
		formatName := c.detectFormat(absPath)
		if formatName == "" {
			continue
		}

		reader, err := c.formatReg.NewReader(registry.FormatID(formatName))
		if err != nil {
			continue
		}
		// The block index names the blocks the push sends, so it reads the file
		// under the same recipe config and skeleton wiring readBlocksAndMedia does.
		if err := c.configureReaderFor(reader, formatName, absPath); err != nil {
			reader.Close()
			continue
		}
		coreproj.WireReadSkeleton(c.formatReg, formatName, reader)

		f, err := rootpath.OpenRegular(c.project.Root, absPath)
		if err != nil {
			reader.Close()
			continue
		}

		doc := &model.RawDocument{
			URI:      absPath,
			FormatID: formatName,
			Reader:   f,
			ReaderAt: f,
		}

		result, err := editor.ParseItem(ctx, reader, doc, sourceLocale, formatName, itemName)
		f.Close()
		if err != nil {
			continue
		}
		carryResolvedKeys(result.Blocks, scanned[itemName])

		meta = append(meta, apiclient.ItemMeta{
			Name:        itemName,
			Format:      formatName,
			BlockIndex:  result.BlockIndexJSON,
			PreviewHTML: result.PreviewHTML(),
			Collection:  c.project.Recipe.CollectionForPath(filepath.ToSlash(itemName)),
		})
	}

	return meta
}

// carryResolvedKeys gives each block of a fresh read the key the push resolved
// for the same block of the scan. A block is the same when its reader id names
// a scanned block with the same reader name. The scan reads with media
// extraction on and the fresh read does not, so a reader can number the two
// reads differently; a block whose id names another block is then matched by
// its reader name, when exactly one scanned block carries that name.
func carryResolvedKeys(blocks, scanned []*model.Block) {
	byID := make(map[string]*model.Block, len(scanned))
	byName := make(map[string]*model.Block, len(scanned))
	shared := map[string]bool{}
	for _, b := range scanned {
		byID[b.ID] = b
		if b.Name == "" {
			continue
		}
		if _, seen := byName[b.Name]; seen {
			shared[b.Name] = true
		}
		byName[b.Name] = b
	}
	for _, b := range blocks {
		match, ok := byID[b.ID]
		if !ok || match.Name != b.Name {
			match, ok = byName[b.Name]
			ok = ok && b.Name != "" && !shared[b.Name]
		}
		if ok && match.Key != "" {
			b.Key = match.Key
		}
	}
}

// readBlocks reads a file and extracts blocks using the format reader.
func (c *Connector) readBlocks(ctx context.Context, filePath, formatName string) ([]*model.Block, error) {
	blocks, _, err := c.readBlocksAndMedia(ctx, filePath, formatName, func(*model.Media) bool { return false })
	return blocks, err
}

// heldLanguage is the project's name for the language of the translations in the
// file f, at filePath: de for a file that names de-DE. The push sends them under
// it. A file that names no language, or its source language, holds the one whose
// target it is. It is empty for a file that holds none of the project's
// languages, and for one that is the target of several and names none of them.
// f is at its start again afterwards.
func (c *Connector) heldLanguage(reader format.DataFormatReader, f *os.File, filePath string) (model.LocaleID, error) {
	item := c.itemFor(filePath)
	if item == nil {
		return "", nil
	}
	named, err := format.NamedTranslationLanguages(reader, &model.RawDocument{URI: filePath, Reader: io.NopCloser(f)})
	if err != nil {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("read %s: %w", filePath, err)
	}
	targets := item.ResolvedTargetLanguages(nil, c.project.Recipe.Defaults)
	another := false
	for _, target := range targets {
		spelled, other := format.SpellingOf(target, c.sourceLanguage(), named)
		if !spelled.IsEmpty() {
			return target, nil
		}
		another = another || len(other) > 0
	}
	if _, ok := reader.(format.TranslationLanguages); !ok || another || item.Target == "" {
		return "", nil
	}
	rel, err := c.project.RelativePath(filePath)
	if err != nil {
		return "", nil //nolint:nilerr // a file outside the project is nobody's target
	}
	rel = filepath.ToSlash(rel)
	var held model.LocaleID
	for _, target := range targets {
		if filepath.ToSlash(filepath.Clean(c.resolveTargetPath(rel, string(target)))) != rel {
			continue
		}
		if !held.IsEmpty() {
			return "", nil
		}
		held = target
	}
	return held, nil
}

// readBlocksAndMedia reads a file and extracts both blocks and media using the format reader.
//
// The media it returns outlive this call, because a push scans every changed
// file before uploading any asset. So a deferred slice is materialized here rather
// than left pointing into a document that is about to close. That is the one
// consumer that needs the bytes; everything else on the read path
// keeps them in the container.
//
// take says whether to read a medium, before anything of it is held.
func (c *Connector) readBlocksAndMedia(ctx context.Context, filePath, formatName string, take func(*model.Media) bool) ([]*model.Block, []*model.Media, error) {
	reader, err := c.formatReg.NewReader(registry.FormatID(formatName))
	if err != nil {
		return nil, nil, fmt.Errorf("create reader for %s: %w", formatName, err)
	}
	defer reader.Close()

	// What the recipe says this file is, before anything the push asks for: the
	// extraction rules determine which of its leaves are content at all.
	if err := c.configureReaderFor(reader, formatName, filePath); err != nil {
		return nil, nil, fmt.Errorf("apply the format config in kapi.yaml for %s: %w", formatName, err)
	}

	// Enable media extraction if the format supports it.
	if cfg := reader.Config(); cfg != nil {
		_ = cfg.ApplyMap(map[string]any{"extract_media": true})
	}
	// The check, the block cache and the change service read every document
	// with the skeleton a write would wire, and pull writes with one. Reading
	// the same way gives the venue the block ids they name.
	coreproj.WireReadSkeleton(c.formatReg, formatName, reader)

	f, err := rootpath.OpenRegular(c.project.Root, filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("open file %s: %w", filePath, err)
	}
	defer f.Close()

	held, err := c.heldLanguage(reader, f, filePath)
	if err != nil {
		return nil, nil, err
	}
	// The language of the texts says what a file that names it for its
	// translations holds. A read for no translations goes by the file alone.
	var source model.LocaleID
	if !held.IsEmpty() {
		source = c.sourceLanguage()
	}
	doc := &model.RawDocument{
		URI:          filePath,
		FormatID:     formatName,
		SourceLocale: source,
		TargetLocale: held,
		Reader:       f,
		ReaderAt:     f,
	}
	// A package format reads its entries straight out of the file handle
	// instead of buffering the container.
	if info, serr := f.Stat(); serr == nil {
		doc.ReaderAt, doc.Size = f, info.Size()
	}

	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, nil, fmt.Errorf("open document %s: %w", filePath, err)
	}

	// A reader reports a document it cannot read on the stream. The first such
	// error is the answer, and the stream is drained so the reader can finish.
	var blocks []*model.Block
	var media []*model.Media
	var readErr error
	ch := reader.Read(ctx)
	for pr := range ch {
		if pr.Error != nil {
			if readErr == nil {
				readErr = pr.Error
			}
			continue
		}
		if readErr != nil || pr.Part == nil {
			continue
		}
		switch pr.Part.Type {
		case model.PartBlock:
			if b, ok := pr.Part.Resource.(*model.Block); ok {
				blocks = append(blocks, b)
			}
		case model.PartMedia:
			if m, ok := pr.Part.Resource.(*model.Media); ok {
				if _, placed := m.Picture(); placed {
					continue // it says where a picture stands, and holds none
				}
				if !take(m) {
					continue
				}
				if merr := m.Materialize(); merr != nil {
					continue // best-effort: skip an asset we cannot read
				}
				media = append(media, m)
			}
		}
	}
	if readErr != nil {
		return nil, nil, readErr
	}
	return blocks, media, nil
}

// writableItemName reports whether a pulled item name is a path inside the
// project: non-empty, relative, and never climbing above the root. Any other
// name addresses no file a pull may write.
func writableItemName(itemName string) bool {
	return filepath.IsLocal(filepath.FromSlash(itemName))
}

// reportUnaddressedBlocks warns once about pulled blocks whose item name is not
// writable, naming how many there are and the first few ids.
func reportUnaddressedBlocks(ids []string) {
	if len(ids) == 0 {
		return
	}
	const shown = 5
	named := strings.Join(ids[:min(len(ids), shown)], ", ")
	if len(ids) > shown {
		named += fmt.Sprintf(" and %d more", len(ids)-shown)
	}
	fmt.Fprintf(os.Stderr, "pull: skipping %d block(s) the server sent without a writable item name (%s); no file can hold them, so the cursor moves past them\n",
		len(ids), named)
}

// resolveTargetPath maps a pulled item to the output path its translation is
// written to, using the same matcher and target expansion the local engine
// uses (project.MatchGlob + project.ResolveTargetPath): one template
// vocabulary, one behavior. A template that resolves back to the SOURCE path
// would make a pull overwrite the source with a translation. The in-place
// guard at the bottom makes that impossible regardless of template. Only a file
// that holds translations beside its text is a target of its own.
//
// An item the recipe claims without a target template resolves to "", and the
// pull writes nothing for it. Naming no target makes content source-only: a run
// reads and checks it, and a translation the server holds for it stays there.
func (c *Connector) resolveTargetPath(itemName, locale string) string {
	recipe := c.project.Recipe
	srcLang := string(recipe.Defaults.SourceLanguage)

	out := ""
	for _, it := range recipe.IterateContent() {
		entryLang := string(it.Item.ResolvedSourceLanguage(it.Collection, recipe.Defaults))
		pattern := coreproj.ResolvePathPattern(it.Item.Path, entryLang)
		if !coreproj.MatchGlob(pattern, itemName) {
			continue
		}
		if it.Item.Target == "" {
			return ""
		}
		resolved, err := coreproj.ResolveTargetPathIn(pattern, it.Item.Base, it.Item.Target, itemName, locale, recipe.Defaults.LocaleFormat)
		if err != nil {
			return "" // a name the template cannot hold safely has no target
		}
		out = resolved
		break
	}

	if out == "" {
		out = swapSourceLocale(itemName, srcLang, locale)
	}

	// A target-language write must never land on the source file, unless the
	// file holds translations beside its text. Whatever else produced the
	// collision (a template without {lang}, a mapping bug), the locale-suffixed
	// sibling is always a safe destination.
	if filepath.Clean(out) == filepath.Clean(itemName) {
		if c.holdsTranslations(itemName) {
			return itemName
		}
		ext := filepath.Ext(itemName)
		out = strings.TrimSuffix(itemName, ext) + "." + locale + ext
	}
	return out
}

// holdsTranslations reports whether the format of an item holds translations
// beside its text, as a PO file and a string catalog do.
func (c *Connector) holdsTranslations(itemName string) bool {
	info := c.formatReg.FormatInfo(registry.FormatID(c.detectFormat(c.project.ResolvePath(itemName))))
	return info != nil && info.HoldsTranslations()
}

// swapSourceLocale maps a path no recipe item claims to its translation's path.
// A path segment or a file stem spelled exactly as the source locale becomes
// the target locale (`locales/en/app.json`, `strings/en.json`); a path without
// one gets the locale suffixed before its extension. The comparison is by whole
// segment, so the `en` inside `gen-refs` or `content` stays where it is.
func swapSourceLocale(itemName, srcLang, locale string) string {
	if srcLang != "" {
		segs := strings.Split(itemName, "/")
		for i, seg := range segs {
			ext := filepath.Ext(seg)
			switch {
			case seg == srcLang:
				segs[i] = locale
			case ext != "" && strings.TrimSuffix(seg, ext) == srcLang:
				segs[i] = locale + ext
			default:
				continue
			}
			return strings.Join(segs, "/")
		}
	}
	ext := filepath.Ext(itemName)
	return strings.TrimSuffix(itemName, ext) + "." + locale + ext
}

// MediaReplacement describes a locale-variant media file to substitute in the
// output. The variant asset travels as a *model.Media reference (a local file
// path the writer streams from), never as inline bytes on this struct.
type MediaReplacement struct {
	ZipPath string       // original ZIP entry path (e.g., "word/media/image1.png")
	Media   *model.Media // locale-variant asset reference
}

// MediaReplacementSetter is implemented by writers that support locale-variant media substitution.
type MediaReplacementSetter interface {
	SetMediaReplacement(zipPath string, media *model.Media)
}

// targetMatchKey computes a stable key for matching a pulled translation to a
// locally re-parsed source block. Server-assigned block IDs are not preserved
// across push/pull, so matching on b.ID fails (translations would never land).
// Keyed catalogs (JSON, YAML, .strings, …) carry a stable block name. A block
// with no name is known by its source, inline codes included: two texts with
// the same words and other links are two texts.
func targetMatchKey(name string, source func() []model.Run) string {
	if name != "" {
		return namedMatch + name
	}
	return "s:" + runsKey(source())
}

// namedMatch starts the match key of a block with a name.
const namedMatch = "n:"

// localMatchKey is the match key of a block this checkout reads.
func localMatchKey(b *model.Block) string { return targetMatchKey(b.Name, b.SourceRuns) }

// syncMatchKey is the match key of a block the server sent.
func syncMatchKey(sb apiclient.SyncBlock) string {
	return targetMatchKey(sb.Name, func() []model.Run { return apiclient.SyncBlockToBlock(sb).SourceRuns() })
}

// listMediaVariants reads the variants of an item's assets, once.
//
// A variant list is locale-INDEPENDENT: the endpoint answers with every variant
// an asset has and the caller filters. Asking inside the per-locale loop would
// fetch the same list once per target language and throw all but one row away
// each time: three locales, three identical round trips per asset. Listing it
// once here avoids that, and it needs no new endpoint.
//
// A download URL is minted by this call, and expires. Listing here rather than
// with the pull keeps it close to its use: an expired URL is a variant silently
// missing from a written file, so the gap between minting and downloading is
// the thing worth keeping short.
func (c *Connector) listMediaVariants(ctx context.Context, assets []apiclient.SyncMedia) (map[string][]apiclient.AssetVariantResponse, []error) {
	if c.client == nil || len(assets) == 0 {
		return nil, nil
	}
	out := make(map[string][]apiclient.AssetVariantResponse, len(assets))
	var errs []error
	for _, asset := range assets {
		variants, err := c.client.ListAssetVariants(ctx, asset.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("list variants of asset %s (%s): %w", asset.Filename, asset.ID, err))
			continue
		}
		out[asset.ID] = variants
	}
	return out, errs
}

// fetchMediaReplacements materializes the approved variants for one locale to
// temp files and returns MediaReplacement entries that reference them by path
// (so the writer streams the asset rather than buffering it). The returned
// cleanup removes the temp files and must be called once the writer is done
// with them.
//
// A variant that cannot be fetched is REPORTED, not skipped. A silent skip
// would write the file without its media and let the pull exit zero, a failure
// a written file cannot show you. The errors join the write failures, so the
// cursor is held and the next pull tries again. An unreadable format has the
// same contract.
func (c *Connector) fetchMediaReplacements(
	ctx context.Context,
	assets []apiclient.SyncMedia,
	variantsByAsset map[string][]apiclient.AssetVariantResponse,
	locale string,
) ([]MediaReplacement, func(), []error) {
	noop := func() {}
	if c.client == nil || len(assets) == 0 {
		return nil, noop, nil
	}
	var errs []error

	var tmpDir string
	cleanup := func() {
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
	}

	var replacements []MediaReplacement
	for _, asset := range assets {
		variants := variantsByAsset[asset.ID]

		for _, v := range variants {
			if v.Locale != locale || v.Status != "approved" {
				continue
			}
			if v.DownloadURL == "" {
				// The venue holds the bytes and will not say where. On a
				// deployment whose blob store cannot presign this was every
				// variant, every time, and the file was written without its
				// media and reported as a success.
				errs = append(errs, fmt.Errorf(
					"variant %s of %s (%s): the venue returned no download location",
					v.Locale, asset.Filename, asset.ID))
				continue
			}

			// Download the variant binary and materialize it to a temp file so
			// the writer can stream it into the output instead of holding every
			// variant's bytes in memory.
			data, err := c.client.DownloadBlob(ctx, v.DownloadURL)
			if err != nil {
				errs = append(errs, fmt.Errorf(
					"download variant %s of %s: %w", v.Locale, asset.Filename, err))
				continue
			}
			if tmpDir == "" {
				tmpDir, err = os.MkdirTemp("", "bowrain-media-*")
				if err != nil {
					cleanup()
					return nil, noop, append(errs, fmt.Errorf("create a temp dir for media: %w", err))
				}
			}
			name := fmt.Sprintf("%s-%s", asset.ID, v.Locale)
			if strings.ContainsAny(name, `/\`) || !filepath.IsLocal(name) {
				errs = append(errs, fmt.Errorf(
					"variant %s of %s: the venue named the asset %q, which is not a file name", v.Locale, asset.Filename, asset.ID))
				continue
			}
			variantPath := filepath.Join(tmpDir, name)
			if err := os.WriteFile(variantPath, data, 0o644); err != nil {
				errs = append(errs, fmt.Errorf(
					"materialize variant %s of %s: %w", v.Locale, asset.Filename, err))
				continue
			}

			// Use the asset's zipPath property if available, otherwise
			// fall back to sourceID which contains the ZIP path.
			zipPath := strings.TrimPrefix(asset.SourceID, "media:")

			replacements = append(replacements, MediaReplacement{
				ZipPath: zipPath,
				Media:   &model.Media{URI: variantPath, Filename: filepath.Base(zipPath), Size: int64(len(data))},
			})
		}
	}

	return replacements, cleanup, errs
}

// fetchAndCacheMetadata fetches project metadata from the server and caches it.
// Errors are non-fatal, because metadata is best-effort.
func (c *Connector) fetchAndCacheMetadata(ctx context.Context) {
	if c.client == nil {
		return
	}

	meta, err := c.client.GetProjectMetadata(ctx)
	if err != nil {
		return
	}

	c.cache.ServerMeta = &CachedProjectMeta{
		TargetLanguages: meta.TargetLanguages,
		FetchedAt:       time.Now().UTC(),
	}
}

// ServerTargetLocales returns target locales from the server cache.
// Returns nil if no cached metadata is available.
func (c *Connector) ServerTargetLocales() []model.LocaleID {
	if c.cache.ServerMeta == nil || len(c.cache.ServerMeta.TargetLanguages) == 0 {
		return nil
	}
	locales := make([]model.LocaleID, len(c.cache.ServerMeta.TargetLanguages))
	for i, l := range c.cache.ServerMeta.TargetLanguages {
		locales[i] = model.LocaleID(l)
	}
	return locales
}

// pushScope is what this push is authoritative over.
//
// It is stated as PATTERNS, never as the paths the scan resolved. A scope
// built from what the scan found could never contain a deleted file, the one
// whose absence it is supposed to explain. The recipe's globs say "I speak for everything that
// looks like this", which covers a file that matched once and is now gone.
//
// The recipe's exclusions ride along negated, because a directory swept into a
// glob and then excluded is not content the source deleted.
//
// A scoped `kapi push <path>` narrows it to those paths: a directory names
// everything beneath it, a file names itself. That is what makes the scoped
// push safe by construction rather than by nobody looking. The files outside
// it are out of scope by the same rule that governs the rest, and the venue
// enforces it.
func (c *Connector) pushScope(paths []string) venue.Scope {
	recipe := c.project.Recipe
	claims := c.commentsOnly()

	var scope venue.Scope
	if len(paths) == 0 {
		for ci := range recipe.Collections {
			coll := &recipe.Collections[ci]
			for ii, item := range coll.EffectiveItems() {
				// An item that holds nothing a push sends declares no pattern,
				// or the venue would delete what the pattern covers.
				if item.Comments.Only || claims.items[[2]int{ci, ii}] {
					continue
				}
				lang := string(item.ResolvedSourceLanguage(coll, recipe.Defaults))
				if pattern := coreproj.ResolvePathPattern(item.Path, lang); pattern != "" {
					scope = append(scope, pattern)
				}
			}
		}
	} else {
		for _, p := range paths {
			rel, err := filepath.Rel(c.project.Root, c.project.ResolvePath(p))
			if err != nil || strings.HasPrefix(rel, "..") {
				// A path outside the project is not something this push can
				// speak for. Declaring it would claim authority over content
				// this producer never reads.
				continue
			}
			rel = filepath.ToSlash(rel)
			// A named file that holds nothing a push sends declares no path.
			if claims.files[rel] {
				continue
			}
			if item, _, ok := recipe.ItemForPath(rel); ok && item.Comments.Only {
				continue
			}
			scope = append(scope, rel)
		}
	}
	if len(scope) == 0 {
		return nil
	}
	for _, ex := range recipe.Defaults.Exclude {
		if ex != "" {
			scope = append(scope, "!"+ex)
		}
	}
	return scope
}

// commentsOnlyClaims is what a recipe declares for comments alone: the files
// that are (project.ResolvedFile.CommentsOnly), and the items, keyed by
// collection and item index, whose every claimed file is.
type commentsOnlyClaims struct {
	items map[[2]int]bool
	files map[string]bool
}

// commentsOnly resolves the recipe's content and collects its comments-only
// claims. A recipe that does not resolve collects none, and an item's own
// `comments.only` still decides for it.
func (c *Connector) commentsOnly() commentsOnlyClaims {
	claims := commentsOnlyClaims{items: map[[2]int]bool{}, files: map[string]bool{}}
	resolved, err := c.projectContext().ResolveContent(c.formatReg)
	if err != nil {
		return claims
	}
	values := map[[2]int]bool{}
	for _, rf := range resolved {
		key := [2]int{rf.CollectionIndex, rf.ItemIndex}
		if !rf.CommentsOnly() {
			values[key] = true
			delete(claims.items, key)
			continue
		}
		claims.files[filepath.ToSlash(rf.Relative)] = true
		if !values[key] {
			claims.items[key] = true
		}
	}
	return claims
}

// lookupCachedHashForItem finds a block's cached hash for a specific item.
// venueHoldsMoreBlocks reports whether the venue holds, in a file this scan
// read, a block the scan did not produce. A file the scan did not read at all
// is the absence absences answers for.
//
// It answers whether to push, never what to delete. The deletion is decided at
// the far side, from the declared tree, which is why a fresh clone with no
// cache still prunes. It reads the venue's tree rather than the local cache
// because the cache is what this machine last sent: a deletion made on another
// machine, or a push that half landed, shows in the tree alone.
func venueHoldsMoreBlocks(serverTree *apiclient.TreeResponse, localTree venue.Tree) bool {
	if serverTree == nil {
		return false
	}
	for _, item := range serverTree.Items {
		local, scanned := localTree[item.Path]
		if !scanned {
			continue
		}
		have := make(map[string]struct{}, len(local.Keys))
		for _, k := range local.Keys {
			have[k] = struct{}{}
		}
		for _, k := range item.Keys {
			if _, still := have[k]; !still {
				return true
			}
		}
	}
	return false
}

func (c *Connector) lookupCachedHashForItem(itemName, blockID string) (string, bool) {
	fc, ok := c.cache.Files[itemName]
	if !ok {
		return "", false
	}
	hash, found := fc.Blocks[blockID]
	return hash, found
}

// Stream returns the resolved stream name for this connector.
func (c *Connector) Stream() string {
	return c.stream
}

// SetStream overrides the resolved stream (e.g. from --stream flag).
func (c *Connector) SetStream(stream string) {
	c.stream = schema.NormalizeStreamName(stream)
	if c.client != nil {
		c.client.SetStream(c.stream)
	}
}

// Client returns the underlying Client for direct API calls (e.g. PushStatus).
func (c *Connector) Client() *apiclient.Client {
	return c.client
}

// Ensure Connector implements SourceConnector at compile time.
var _ venueconn.SourceConnector = (*Connector)(nil)

// allScannedBlocks flattens a scan's per-item blocks into one slice, for the
// facts a push declares about itself rather than about its payload.
func allScannedBlocks(blockMap map[string][]*model.Block) []*model.Block {
	var all []*model.Block
	for _, blocks := range blockMap {
		all = append(all, blocks...)
	}
	return all
}

// escapes reports whether err says a path leads outside the project.
func escapes(err error) bool {
	_, ok := errors.AsType[*rootpath.EscapeError](err)
	return ok
}

// readInRoot reads the file at path when it is a regular file that resolves
// inside root (rootpath.OpenRegular).
func readInRoot(root, path string) ([]byte, error) {
	f, err := rootpath.OpenRegular(root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// recipeWorkspaceFor is the workspace a sync cache records after a push the
// server confirmed: the workspace of the recipe's own connection, when that
// connection names the server and project the push reached. A push an
// environment override sent elsewhere records none, so a relink of that
// cache cannot say it belongs to the recipe's server project.
func recipeWorkspaceFor(server *schema.ServerSpec, serverURL, projectID string) string {
	if server == nil {
		return ""
	}
	own := schema.ParseProjectURL(server.URL)
	if config.NormalizeServerURL(own.ServerURL) != config.NormalizeServerURL(serverURL) || own.ProjectID != projectID {
		return ""
	}
	return own.Workspace
}
