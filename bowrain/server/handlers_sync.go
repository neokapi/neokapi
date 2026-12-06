package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	bowsync "github.com/neokapi/neokapi/bowrain/sync"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/storage/compression"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// The sync handlers scope to a stream via refParam (editor.go). Every sync
// route, workspace-scoped and flat alike, names the parameter :ref (AD-011).
// A handler that read any other name would find it empty and fall back to
// "main", so a branch-scoped push would land on the default stream whatever
// URL it arrived on.

// HandleSyncPushInit handles the first step of a push: Merkle tree diff negotiation.
// POST /sync/push/init
func (s *Server) HandleSyncPushInit(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}

	var req struct {
		ProjectID    string            `json:"project_id"`
		Stream       string            `json:"stream"`
		ContentTypes []string          `json:"content_types"`
		ItemHashes   map[string]string `json:"item_hashes"`
		RootHash     string            `json:"root_hash"`
		ContextHash  string            `json:"context_hash"`
		Collections  []string          `json:"collections"`
		// ContentModelEpoch is the generation of content model the producer
		// reads into, and AllowModelDowngrade is `push --force` carrying past
		// the refusal. See core/venue.ContentModelEpoch.
		ContentModelEpoch   int  `json:"content_model_epoch"`
		AllowModelDowngrade bool `json:"allow_model_downgrade"`
		// Settings are the recipe-owned project settings the producer's recipe
		// declares, so the answer can say which of them this push may apply.
		Settings venue.ProjectSettings `json:"settings"`
		// SourceLanguage is the language the producer takes each source
		// revision under: its recipe's source language.
		SourceLanguage model.LocaleID `json:"source_language"`
	}
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	// Always authorize and operate on the path-scoped project. The permission
	// middleware resolved access against c.Param("id"); a client-supplied
	// project_id is ignored to prevent cross-project access (IDOR).
	req.ProjectID = c.Param("id")
	// The path is authorized; a body-supplied stream never overrides it.
	req.Stream = refParam(c)

	if s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "content store not configured")
	}

	diffEngine := bowsync.NewDiffEngine(s.ContentStore, s.SyncCache)

	// The model generation is checked before anything else is computed: a push
	// that would flatten what a richer kapi wrote is refused here, so the
	// refusal costs no upload and no diff.
	if !req.AllowModelDowngrade {
		if err := diffEngine.CheckContentModelEpoch(c.Request().Context(),
			req.ProjectID, req.Stream, req.ContentModelEpoch); err != nil {
			if conflict, ok := errors.AsType[*bowsync.ContentModelConflict](err); ok {
				return apiErr(c, http.StatusConflict, conflict.Error())
			}
			return serverErr(c, err)
		}
	}

	// The project stamps every source revision under its own language, and the
	// producer takes the revisions it compares and the bases it carries under
	// its recipe's. Two languages would read every decision stale and send
	// every block on every push, so a push under another language is refused
	// before anything is computed.
	if req.SourceLanguage != "" {
		proj, err := s.ContentStore.GetProject(c.Request().Context(), req.ProjectID)
		if err != nil {
			return serverErr(c, err)
		}
		if proj != nil {
			if why := venue.SourceLanguageMismatch(req.SourceLanguage, proj.DefaultSourceLanguage); why != "" {
				return apiErr(c, http.StatusConflict, why)
			}
		}
	}

	// The context content type negotiates first, because its answer qualifies
	// the content fast path below: a push whose blocks are all unchanged but
	// whose recipe declares a new collection still has work to do.
	ctxDiff, err := diffEngine.CompareContext(c.Request().Context(), req.ProjectID, req.Stream, req.ContextHash, req.Collections)
	if err != nil {
		return serverErr(c, err)
	}

	// The freshness ref rides on the answer the push has already paid for, so
	// the commit that follows knows what to assert without a second round trip.
	// Best-effort: a ref that cannot be computed costs the push its
	// compare-and-swap, never its content.
	currentRef, refErr := bowsync.CurrentRef(c.Request().Context(),
		s.streamRefSource(), req.ProjectID, req.Stream)
	if refErr != nil {
		currentRef = ref.Ref{}
	}

	// How this venue takes chunks, decided once and stated here so the producer
	// knows before it chunks: the 2 MiB bound that shaped chunking is this
	// server's request limit, and nothing imposes it on a write that never
	// reaches this server.
	transport := s.chunkTransport(c.Request().Context())

	// The recipe-owned settings the project holds, at their effective values,
	// and which of the producer's this push may not apply. The producer's
	// commit carries only the settings that differ and are not refused, and
	// the producer reports the refusals. The commit decides again, against the
	// project as it then stands. Best-effort like the ref: a project that
	// cannot be read reports none, and the producer then sends none.
	var heldSettings venue.ProjectSettings
	var refusedSettings []venue.SettingRefusal
	if proj, perr := s.ContentStore.GetProject(c.Request().Context(), req.ProjectID); perr == nil && proj != nil {
		heldSettings = store.RecipeSettingsOf(proj)
		_, refusedSettings = store.DecideRecipeSettings(proj, req.Settings, s.settingsPusher(c, req.Stream))
	}

	// The digest of the governance document the stream holds, so the
	// producer's commit carries its own only when it differs.
	heldGovernance := s.heldGovernanceDigest(c.Request().Context(), req.ProjectID, req.Stream)

	// Fast path: root hash comparison. It answers "unchanged" only when the
	// declared context matches too. Otherwise the push proceeds carrying no
	// chunks and a manifest that is nothing but the context.
	if req.RootHash != "" && !ctxDiff.Changed {
		unchanged, err := diffEngine.CheckRootHash(c.Request().Context(), req.ProjectID, req.Stream, req.RootHash)
		if err == nil && unchanged {
			return c.JSON(http.StatusOK, map[string]any{
				"upload_id":              "",
				"status":                 "unchanged",
				"context_changed":        false,
				"undeclared_collections": ctxDiff.Undeclared,
				"transport":              transport,
				"ref":                    currentRef,
				"settings":               heldSettings,
				"settings_refused":       refusedSettings,
				"parts":                  apiclient.PushParts,
				"governance_digest":      heldGovernance,
			})
		}
	}

	// Full diff: compare item hashes.
	itemDiff, err := diffEngine.CompareItems(c.Request().Context(), req.ProjectID, req.Stream, req.ItemHashes)
	if err != nil {
		return serverErr(c, err)
	}

	uploadID := id.New()

	return c.JSON(http.StatusOK, map[string]any{
		"upload_id":              uploadID,
		"status":                 "diff_computed",
		"changed_items":          itemDiff.ChangedItems,
		"new_items":              itemDiff.NewItems,
		"deleted_items":          itemDiff.DeletedItems,
		"unchanged_item_count":   itemDiff.UnchangedCount,
		"context_changed":        ctxDiff.Changed,
		"undeclared_collections": ctxDiff.Undeclared,
		"transport":              transport,
		"ref":                    currentRef,
		"settings":               heldSettings,
		"settings_refused":       refusedSettings,
		"parts":                  apiclient.PushParts,
		"governance_digest":      heldGovernance,
	})
}

// heldGovernanceDigest is the digest of the governance document a stream
// holds, empty when it holds none or the store keeps none. Best-effort like
// the held settings: a digest that cannot be read is answered as none, and
// the producer then sends its document again.
func (s *Server) heldGovernanceDigest(ctx context.Context, projectID, stream string) string {
	r, ok := store.Governance(s.ContentStore)
	if !ok {
		return ""
	}
	g, err := r.GetProjectGovernance(ctx, projectID, stream)
	if err != nil || g == nil {
		return ""
	}
	return g.Digest
}

// pushCommitManifest is the body of POST /sync/push/commit as the handler
// decodes it. The manifest the push worker reads (jobs.syncPushManifest) has
// the same members, and pushManifestWhole spells it out.
//
// The members split in two. pushCommitHead holds what the handler reads or
// sets. The parts after it are what the worker reads and the handler passes
// on. A commit body runs to tens of megabytes, nearly all of it in those
// parts, so the handler keeps them as the bytes the client sent rather than
// decoding them and encoding them again (readPushCommit, encodePushManifest).
// The raw parts are skipped here. The typed ones are decoded, so a body whose
// tree, scope, property keys or context objects do not decode is refused with
// the error it always got.
type pushCommitManifest struct {
	pushCommitHead

	Items     skippedJSON `json:"items"`
	Contexts  skippedJSON `json:"contexts"`
	Decisions skippedJSON `json:"decisions"`
	Writes    skippedJSON `json:"writes"`
	// BlockPropertyKeys declares what this producer's readers record, so
	// the worker knows which stored properties this push is authoritative
	// about. See core/venue.BlockPropertyKeys.
	BlockPropertyKeys []string `json:"block_property_keys"`
	// Scope is the set of paths this push is authoritative over, and Tree
	// is what the producer read within it: per item, the block keys it
	// holds and the content hash of each. Together they are how a push says
	// what is GONE: a deletion sends no block, so the payload cannot say
	// it, and absence is only an answer inside a declared scope. See
	// core/venue.Tree and core/venue.Scope.
	Scope venue.Scope `json:"scope"`
	Tree  venue.Tree  `json:"tree"`
	// ContextObjects are the context ledger objects the project's context
	// lives in, when it lives here. Checked here (names, reach, key) and
	// stored by the worker in the push's transaction.
	ContextObjects []apiclient.ContextObjectWire `json:"context_objects"`
}

// pushCommitHead is the part of the manifest the handler reads or sets.
type pushCommitHead struct {
	UploadID  string     `json:"upload_id"`
	ProjectID string     `json:"project_id"`
	Stream    string     `json:"stream"`
	Chunks    []chunkRef `json:"chunks"`
	ActorID   string     `json:"actor_id"`
	// ActorTool and ActorTokenID name the tool and its token when a tool
	// token made the push; ActorID is then the member who issued it. Set
	// here from the signed-in caller, never from the client.
	ActorTool    string `json:"actor_tool"`
	ActorTokenID string `json:"actor_token_id"`
	// ActorReview is what this request may review, as its access resolution
	// answered: the member's permissions narrowed by everything that narrows
	// a request, an API token's scopes included. Set here, never taken from
	// the client. The worker accepts a pushed verdict only where this and the
	// member's own permissions agree.
	ActorReview   *jobs.PushReviewReach `json:"actor_review,omitempty"`
	WorkspaceSlug string                `json:"workspace_slug"`
	ConnectorID   string                `json:"connector_id"`
	// ExpectedRef is the compare-and-swap assertion: the governance
	// components this push last observed. Checked here so a client waiting
	// on `kapi push` is told at once, and again in the worker, which is
	// where the write actually lands.
	ExpectedRef ref.Ref `json:"expected_ref"`
	// ContentModelEpoch is the generation this push wrote, recorded on the
	// stream now that it has been accepted.
	ContentModelEpoch int `json:"content_model_epoch"`
	// Settings are the recipe-owned project settings this push asks to put
	// in force: the converge policy and the translate_after level. A push
	// to the default stream applies each one that tightens, and one that
	// loosens when the pusher may manage the project. Applied here, before
	// the job is queued, so the run a push starts already reads them.
	Settings venue.ProjectSettings `json:"settings"`

	// Terms is the terminology part (host/venue/client.TermsEdits), checked
	// here and applied by the worker in the push's transaction. TermsAuthor
	// and TermsOnBehalfOf are set here from the signed-in caller.
	Terms           json.RawMessage `json:"terms"`
	TermsAuthor     string          `json:"terms_author"`
	TermsOnBehalfOf string          `json:"terms_on_behalf_of"`
	// ContextKey, ContextOperations and ContextEvent are set here: the key
	// to bind, the context operations the project did not hold, and the
	// context change the worker publishes once the push commits.
	ContextKey        string            `json:"context_key"`
	ContextOperations int               `json:"context_operations"`
	ContextEvent      map[string]string `json:"context_event"`

	// Governance is the recipe's governance document
	// (core/project.EncodeGovernance), checked here and written by the
	// worker in the push's transaction, replacing the stream's.
	Governance json.RawMessage `json:"governance,omitempty"`
	// GovernanceFrom is set here: the digest of the document the stream held
	// when the push was authorized, empty for none. The worker replaces the
	// document only while the stream still holds it.
	GovernanceFrom string `json:"governance_from"`
}

// HandleSyncPushCommit finalizes a push by validating the manifest and enqueuing the worker job.
// POST /sync/push/commit
func (s *Server) HandleSyncPushCommit(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}

	manifestPtr, parts, err := readPushCommit(c)
	if err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	manifest := *manifestPtr
	if err := store.ValidateRecipeSettings(manifest.Settings); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	// Force the project and actor to the authorized path/identity. The
	// permission middleware resolved access against c.Param("id") and the
	// authenticated user; a client-supplied project_id / actor_id / workspace
	// is not trusted (prevents writing into another tenant's project, IDOR).
	manifest.ProjectID = c.Param("id")
	// The fields this handler sets are never taken from the client.
	manifest.TermsAuthor, manifest.TermsOnBehalfOf = "", ""
	manifest.ContextKey, manifest.ContextOperations, manifest.ContextEvent = "", 0, nil
	manifest.GovernanceFrom = ""
	// The path is authorized; a manifest-supplied stream never overrides it.
	manifest.Stream = refParam(c)
	actor := requestActorOf(c)
	manifest.ActorID, manifest.ActorTool, manifest.ActorTokenID = actor.UserID, actor.Tool, actor.TokenID
	manifest.ActorReview = requestReviewReach(c)
	// Resolve the workspace slug from the path-scoped project rather than
	// trusting the client. Best-effort: the worker tolerates an empty slug.
	manifest.WorkspaceSlug = ""
	// The project's source language, for the pre-check: a verdict filed under
	// it approves a source.
	var sourceLanguage string
	if s.ContentStore != nil {
		if proj, err := s.ContentStore.GetProject(c.Request().Context(), manifest.ProjectID); err == nil && proj != nil {
			sourceLanguage = string(proj.DefaultSourceLanguage)
			if proj.WorkspaceID != "" && s.AuthStore != nil {
				if ws, err := s.AuthStore.GetWorkspace(c.Request().Context(), proj.WorkspaceID); err == nil && ws != nil {
					manifest.WorkspaceSlug = ws.Slug
				}
			}
		}
	}

	// The compare-and-swap, before anything is stored or queued.
	//
	// Only the components this manifest WRITES are asserted. A push carrying
	// blocks and nothing else asserts nothing, so content traffic cannot be
	// refused because governance moved beside it. That is why the ref has
	// components rather than one number.
	if err := s.assertGovernance(c.Request().Context(), manifest.ProjectID, manifest.Stream,
		manifest.ExpectedRef,
		writtenComponents(carriesRecords(parts["contexts"]), carriesDecisions(parts["decisions"]))...); err != nil {
		if resp, ok := governanceConflict(c, err); ok {
			return resp
		}
		return serverErr(c, err)
	}

	// Enforce upload budget. Cheap and manifest-local, so it runs before the
	// per-chunk storage probes below: an oversized manifest is rejected without
	// paying for a stat per chunk.
	maxPushBytes := s.Config.MaxPushBytes
	if maxPushBytes <= 0 {
		maxPushBytes = 256 * 1024 * 1024 // default 256MB
	}
	var totalBytes int64
	for _, chunk := range manifest.Chunks {
		totalBytes += chunk.ByteSize
	}
	if totalBytes > maxPushBytes {
		return apiErr(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("upload budget exceeded: %d bytes > %d bytes max", totalBytes, maxPushBytes))
	}

	// Every chunk the manifest names must already be a blob this server stored.
	//
	// The check runs for every blob store, ChunkedBlobStore included.
	// HandleSyncProxyChunkUpload stores every proxied chunk through
	// BlobStore.Upload, which is content-addressed, and the ChunkedBlobStore
	// staging methods have no caller. On the self-hosted local store this is
	// the only check between a client-supplied hash and the worker that
	// resolves it.
	for _, chunk := range manifest.Chunks {
		exists, err := s.BlobStore.Exists(c.Request().Context(), chunk.Hash)
		if err != nil || !exists {
			return apiErr(c, http.StatusBadRequest, fmt.Sprintf("chunk %d (hash %s) not found in storage", chunk.Index, chunk.Hash))
		}
	}

	// The terminology and context ledger parts, checked before anything is
	// applied: a part this request can already refuse refuses the whole push.
	if refused, err := s.acceptPushParts(c, &manifest); refused || err != nil {
		return err
	}

	// The governance document is read and authorized here, so a document
	// this build cannot resolve from, or one the pusher may not put in
	// force, refuses the push before anything is stored or queued.
	governanceFrom, refused, err := s.acceptPushGovernance(c, &manifest)
	if refused || err != nil {
		return err
	}

	appliedSettings, refusedSettings, err := s.applyRecipeSettings(c, manifest.ProjectID, manifest.Stream, manifest.Settings)
	if err != nil {
		return serverErr(c, err)
	}

	pushID := id.New()

	// Serialize manifest for the worker: the handler's fields, and the parts
	// it passes on as the body carried them.
	manifestJSON, err := encodePushManifest(&manifest.pushCommitHead, parts)
	if err != nil {
		return serverErr(c, err)
	}

	// Store manifest as a blob for the worker to read.
	ref, err := s.BlobStore.Upload(c.Request().Context(), manifestJSON, storage.UploadOptions{
		ContentType: "application/json",
		Filename:    fmt.Sprintf("manifest-%s.json", pushID),
	})
	if err != nil {
		return apiErr(c, http.StatusInternalServerError, "failed to store manifest")
	}

	// Enqueue the push job.
	if s.JobStore != nil && s.JobQueue != nil {
		job := &jobs.TranslationJob{
			ID:            pushID,
			WorkspaceSlug: manifest.WorkspaceSlug,
			ProjectID:     manifest.ProjectID,
			ItemName:      "__sync_push__",
			Stream:        manifest.Stream,
			TargetLocale:  manifest.Stream, // display only; the worker reads the manifest
			Model:         ref.Key,         // manifest blob key
			PushID:        pushID,
			Status:        jobs.StatusQueued,
			// The manifest already names the actor for the push-completed
			// event; the row needs it too, so a push that fails reaches the
			// person whose `kapi push` is waiting on it.
			CreatedBy: manifest.ActorID,
		}
		if err := s.JobStore.CreateJob(c.Request().Context(), job); err != nil {
			return apiErr(c, http.StatusInternalServerError, "failed to create push job")
		}
		if err := s.JobQueue.Enqueue(c.Request().Context(), pushID); err != nil {
			_ = s.JobStore.DeleteJob(c.Request().Context(), pushID)
			return apiErr(c, http.StatusInternalServerError, "failed to enqueue push job")
		}
	}

	if len(manifest.Governance) > 0 {
		s.auditGovernance(c, manifest.ProjectID, manifest.Stream, pushID, governanceFrom, project.GovernanceDigest(manifest.Governance))
	}

	// Raise the stream's model generation to the one this push carried, now
	// that it is accepted. On commit rather than at init: a push that
	// negotiated and then failed must not close a stream to producers whose
	// content it never delivered. Best-effort: the next push records it.
	if manifest.ContentModelEpoch > 0 {
		_ = bowsync.NewDiffEngine(s.ContentStore, s.SyncCache).RecordContentModelEpoch(
			c.Request().Context(), manifest.ProjectID, manifest.Stream, manifest.ContentModelEpoch)
	}

	resp := map[string]any{
		"push_id": pushID,
		"status":  "queued",
	}
	// What this request can already say the platform will not accept.
	if precheck := s.precheckPushVerdicts(c, parts["decisions"], sourceLanguage); !precheck.Empty() {
		resp["governance"] = precheck
	}
	if len(appliedSettings) > 0 {
		resp["settings_applied"] = appliedSettings
	}
	if len(refusedSettings) > 0 {
		resp["settings_refused"] = refusedSettings
	}
	return c.JSON(http.StatusAccepted, resp)
}

// acceptPushGovernance reads the governance document a push commit carries
// and decides whether the pusher may put it in force. A document the stream
// holds already is dropped from the manifest: it changes nothing and needs no
// permission. Any other document needs one of the permissions that govern the
// project's context (governingPermissions), as the context ledger does, and
// one that loosens what the held document puts in force
// (store.GovernanceLoosens) needs manage_project, as a loosening recipe
// setting does. It refuses, writing the answer, a document over
// store.MaxGovernanceDocument, one this build cannot read, or one the pusher
// may not put in force. from is the digest of the document it replaces, empty
// for the stream's first.
func (s *Server) acceptPushGovernance(c *echo.Context, m *pushCommitManifest) (from string, refused bool, err error) {
	if len(m.Governance) == 0 || string(m.Governance) == "null" {
		m.Governance = nil
		return "", false, nil
	}
	if len(m.Governance) > store.MaxGovernanceDocument {
		return "", true, apiErr(c, http.StatusRequestEntityTooLarge, fmt.Sprintf(
			"the governance document is %d bytes, more than the %d a push may carry", len(m.Governance), store.MaxGovernanceDocument))
	}
	next, err := project.DecodeGovernance(m.Governance)
	if err != nil {
		return "", true, apiErr(c, http.StatusBadRequest, "invalid governance document: "+err.Error())
	}
	ctx := c.Request().Context()
	var held *store.ProjectGovernance
	if r, ok := store.Governance(s.ContentStore); ok {
		if held, err = r.GetProjectGovernance(ctx, m.ProjectID, m.Stream); err != nil {
			return "", true, serverErr(c, err)
		}
	}
	digest := project.GovernanceDigest(m.Governance)
	if held != nil && held.Digest == digest {
		m.Governance = nil
		return "", false, nil
	}
	if perms, _ := c.Get("project_permissions").(platauth.Permission); perms&governingPermissions == 0 {
		if err := s.requirePermission(c, governingPermissions); err != nil {
			return "", true, err
		}
	}
	// The worker replaces the document only while the stream still holds the
	// one decided against here (applyPushGovernance), so a replacement that
	// lands in between refuses this push rather than slipping past the check.
	if held == nil {
		m.GovernanceFrom = ""
		return "", false, nil
	}
	m.GovernanceFrom = held.Digest
	heldProject, err := store.DecodeGovernance(held)
	if err != nil {
		// A held document this build cannot read cannot be compared, so only
		// someone who may loosen anything replaces it.
		if !hasPermission(c, platauth.PermManageProject) {
			s.emitAuthzDenied(c, platauth.PermManageProject, "governance_unreadable")
			return "", true, c.JSON(http.StatusForbidden, ErrorResponse{
				Error:   "the governance document the project holds cannot be read by this server, so replacing it needs manage_project: " + err.Error(),
				Message: "Ask someone who may manage the project to push this recipe.",
			})
		}
		return held.Digest, false, nil
	}
	paths, err := s.governancePaths(ctx, m.ProjectID, m.Stream)
	if err != nil {
		return "", true, serverErr(c, err)
	}
	if loosens := store.GovernanceLoosens(heldProject, next, paths, time.Now().UTC()); len(loosens) > 0 && !hasPermission(c, platauth.PermManageProject) {
		s.emitAuthzDenied(c, platauth.PermManageProject, "governance_loosens")
		return "", true, c.JSON(http.StatusForbidden, ErrorResponse{
			Error:   "the recipe loosens the governance the project holds, which needs manage_project: " + strings.Join(loosens, "; "),
			Message: "Ask someone who may manage the project to push this recipe, or keep the limits and voices it holds.",
			Details: strings.Join(loosens, "\n"),
		})
	}
	return held.Digest, false, nil
}

// maxGovernancePaths bounds how many of a stream's content paths a
// governance check resolves, beside the points the documents declare.
const maxGovernancePaths = 5000

// governancePaths are the content paths a stream holds, the points a
// replaced governance document is compared at beside the ones it declares,
// at most maxGovernancePaths of them.
func (s *Server) governancePaths(ctx context.Context, projectID, stream string) ([]string, error) {
	items, err := s.ContentStore.ListItems(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list the stream's items: %w", err)
	}
	paths := make([]string, 0, min(len(items), maxGovernancePaths))
	for _, it := range items {
		if it == nil || it.Name == "" {
			continue
		}
		if len(paths) == maxGovernancePaths {
			break
		}
		paths = append(paths, it.Name)
	}
	return paths, nil
}

// auditGovernance records that a push replaces a stream's governance
// document: the pusher, the stream, the push and the digests before and after.
// It is recorded when the push is accepted, as a recipe setting a push changes
// is, and the push's transaction writes the document.
func (s *Server) auditGovernance(c *echo.Context, projectID, stream, pushID, from, to string) {
	workspaceID := ""
	if proj, err := s.ContentStore.GetProject(c.Request().Context(), projectID); err == nil && proj != nil {
		workspaceID = proj.WorkspaceID
	}
	s.emitAudit(c, auditEvent{
		Type:         platev.EventProjectSettingChanged,
		WorkspaceID:  workspaceID,
		ProjectID:    projectID,
		ResourceType: "project_governance",
		ResourceID:   stream,
		Data:         map[string]string{"stream": stream, "source": "push", "push_id": pushID},
		Before:       map[string]string{"governance_digest": from},
		After:        map[string]string{"governance_digest": to},
	})
}

// settingsPusher describes the caller of a push for the recipe-settings
// decision: the stream it pushes to, and whether it may manage the project.
func (s *Server) settingsPusher(c *echo.Context, stream string) store.SettingsPusher {
	return store.SettingsPusher{Stream: stream, MayLoosen: hasPermission(c, platauth.PermManageProject)}
}

// applyRecipeSettings puts in force the recipe-owned settings a push may apply
// and returns them, with the ones the project keeps. Each change is audited
// with the pusher, the setting and its value before and after. A push that
// carries no settings reads nothing.
func (s *Server) applyRecipeSettings(c *echo.Context, projectID, stream string, settings venue.ProjectSettings) (venue.ProjectSettings, []venue.SettingRefusal, error) {
	if len(settings) == 0 || s.ContentStore == nil {
		return nil, nil, nil
	}
	ctx := c.Request().Context()
	pusher := s.settingsPusher(c, stream)
	var refused []venue.SettingRefusal
	var changes []store.SettingChange
	proj, changed, err := s.ContentStore.EditProject(ctx, projectID, func(proj *store.Project) (bool, error) {
		var apply venue.ProjectSettings
		apply, refused = store.DecideRecipeSettings(proj, settings, pusher)
		changes = store.ApplyRecipeSettings(proj, apply)
		return len(changes) > 0, nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("apply project settings: %w", err)
	}
	if !changed {
		return nil, refused, nil
	}
	applied := venue.ProjectSettings{}
	recipe := platev.RecipeChange{Source: "push", Stream: stream}
	for _, ch := range changes {
		applied[ch.Setting] = ch.To
		recipe.Settings = append(recipe.Settings, platev.SettingChange{Name: ch.Setting, Before: ch.From, After: ch.To})
		s.emitAudit(c, auditEvent{
			Type:         platev.EventProjectSettingChanged,
			WorkspaceID:  proj.WorkspaceID,
			ProjectID:    projectID,
			ResourceType: "project_setting",
			ResourceID:   ch.Setting,
			Data:         map[string]string{"stream": stream, "source": "push"},
			Before:       map[string]string{ch.Setting: ch.From},
			After:        map[string]string{ch.Setting: ch.To},
		})
	}
	// One feed entry for the push's settings, however many it changed.
	s.emitAudit(c, auditEvent{
		Type:         platev.EventRecipeChanged,
		WorkspaceID:  proj.WorkspaceID,
		ProjectID:    projectID,
		ResourceType: "project",
		ResourceID:   projectID,
		Data:         recipe.Data(),
	})
	return applied, refused, nil
}

// requestReviewReach is what the request may review: whether its resolved
// permissions hold review, and the languages they are narrowed to. It reads
// what allowsLanguage reads, so the worker's bound and the pre-check agree.
func requestReviewReach(c *echo.Context) *jobs.PushReviewReach {
	languages, _ := c.Get("project_languages").([]string)
	return &jobs.PushReviewReach{
		Review:    hasPermission(c, platauth.PermReview),
		Languages: slices.Clone(languages),
		APIToken:  viaAPIToken(c),
	}
}

// viaAPIToken reports whether an API token authenticated the request, as the
// auth middleware recorded it. A push such a request commits carries no
// approval, whatever the token's scopes.
func viaAPIToken(c *echo.Context) bool {
	id, _ := c.Get("api_token_id").(string)
	return id != ""
}

// precheckPushVerdicts answers, in the request, the half of the review gate a
// request can answer: whether the pusher holds review permission for each
// language whose verdicts this push carries. The worker checks it again, with
// the separation-of-duties policy, where the write lands. This one tells a
// waiting `kapi push` at once rather than after a queue.
//
// A missing permission is reported in the response, never a 403 for the push:
// the content is not in question, and the pusher can be granted the
// permission afterwards.
//
// A verdict under sourceLanguage is counted as sent for review
// (PushGovernance.Proposed), once per unit, as the worker files it as a
// proposal for a reviewer. A server that records no proposals refuses it as
// venue.RefusedSourceApproval. Every verdict of an API token's request is
// refused as venue.RefusedTokenApproval.
func (s *Server) precheckPushVerdicts(c *echo.Context, raw json.RawMessage, sourceLanguage string) venue.PushGovernance {
	if len(raw) == 0 {
		return venue.PushGovernance{}
	}
	var decisions []venue.UnitDecision
	if err := json.Unmarshal(raw, &decisions); err != nil {
		return venue.PushGovernance{} // the worker fails a payload it cannot read
	}
	token := viaAPIToken(c)
	proposing := !token && s.SourceProposalStore != nil
	counts := map[[3]string]int{}
	proposed := map[[2]string]bool{}
	for _, d := range decisions {
		if !d.CarriesVerdict() {
			continue
		}
		locale := decisionLocale(d)
		if !token && locale != "" && allowsLanguage(c, platauth.PermReview, locale) {
			continue
		}
		if proposing && locale != "" && locale == sourceLanguage {
			proposed[[2]string{d.ItemName, d.Unit}] = true
			continue
		}
		reason := venue.RefusedNoReviewPermission
		switch {
		case token:
			reason = venue.RefusedTokenApproval
		case locale != "" && locale == sourceLanguage:
			reason = venue.RefusedSourceApproval
		}
		if locale == "" {
			locale = d.Variant
		}
		counts[[3]string{locale, venue.VerdictApproval, reason}]++
	}
	var report venue.PushGovernance
	if len(proposed) > 0 {
		report.Proposed = []venue.ProposedApprovals{{Locale: sourceLanguage, Count: len(proposed)}}
	}
	if len(counts) == 0 {
		return report
	}
	refusals := make([]venue.DecisionRefusal, 0, len(counts))
	for key, count := range counts {
		refusals = append(refusals, venue.DecisionRefusal{
			Locale: key[0], Kind: key[1], Reason: key[2], Count: count,
		})
	}
	slices.SortFunc(refusals, func(a, b venue.DecisionRefusal) int {
		if a.Locale != b.Locale {
			return strings.Compare(a.Locale, b.Locale)
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	report.Refusals = refusals
	return report
}

// decisionLocale reads the language out of a decision's variant, or empty when
// the variant is not one this venue can read.
func decisionLocale(d venue.UnitDecision) string {
	var key model.EditionKey
	if err := key.UnmarshalText([]byte(d.Variant)); err != nil {
		return ""
	}
	return string(key.Locale)
}

// pushGovernanceFor reads back what a push's review gate refused, as the worker
// recorded it on the job row. Best-effort: a report that cannot be read leaves
// the status response as it was rather than failing it.
func (s *Server) pushGovernanceFor(ctx context.Context, pushID string) *venue.PushGovernance {
	raw, err := s.JobStore.PushGovernance(ctx, pushID)
	if err != nil || raw == "" {
		return nil
	}
	var report venue.PushGovernance
	if json.Unmarshal([]byte(raw), &report) != nil || report.Empty() {
		return nil
	}
	return &report
}

// pushPartsFor reads back what a push's terminology and context ledger parts
// did, as the worker recorded it on the job row. Best-effort, like
// pushGovernanceFor.
func (s *Server) pushPartsFor(ctx context.Context, pushID string) *venue.PushParts {
	raw, err := s.JobStore.PushParts(ctx, pushID)
	if err != nil || raw == "" {
		return nil
	}
	var parts venue.PushParts
	if json.Unmarshal([]byte(raw), &parts) != nil || parts.Empty() {
		return nil
	}
	return &parts
}

// HandleSyncProxyChunkUpload handles chunk uploads for the proxy transport mode
// (local dev / self-hosted without Azure Blob SAS URLs).
// PUT /sync/push/chunks/:uploadId/:chunkIndex
func (s *Server) HandleSyncProxyChunkUpload(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
		return err
	}

	data, err := readBody(c, 2*1024*1024) // 2MB max per chunk
	if err != nil {
		return apiErr(c, http.StatusRequestEntityTooLarge, "chunk too large")
	}

	// Store the chunk under its content hash so the worker can retrieve it with
	// BlobStore.Download(hash). The hash matches the client's commit manifest.
	// The route's uploadId and chunkIndex do not determine the storage key.
	if _, err := s.BlobStore.Upload(c.Request().Context(), data, storage.UploadOptions{
		ContentType: "application/octet-stream",
	}); err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]any{"ok": true})
}

type chunkRef struct {
	Index       int    `json:"index"`
	ContentType string `json:"content_type"`
	Hash        string `json:"hash"`
	RecordCount int    `json:"record_count"`
	ByteSize    int64  `json:"byte_size"`
}

// readBody reads up to maxBytes from the request body.
func readBody(c *echo.Context, maxBytes int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(c.Request().Body, maxBytes))
}

// HandleSyncPull returns full blocks, terms, and media for a project since the
// given cursor. The response is a RichPullResponse (Bowrain AD-009 Phase 7) with structured
// SyncBlock records instead of raw change log entries. When the client sends
// Accept-Encoding: zstd, the response is zstd-compressed.
func (s *Server) HandleSyncPull(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.Services == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}

	ctx := c.Request().Context()
	projectID := c.Param("id")
	cursor, _ := strconv.ParseInt(c.QueryParam("cursor"), 10, 64)
	limit, _ := pageParams(c, 1000, store.DefaultBlockLimit)

	stream := refParam(c)

	var locales []string
	if raw := c.QueryParam("locales"); raw != "" {
		for l := range strings.SplitSeq(raw, ",") {
			if t := strings.TrimSpace(l); t != "" {
				locales = append(locales, t)
			}
		}
	}

	// One entry per changed block, at its latest change since the cursor. A page
	// serves each block's current state, so each block is served once, and a
	// block that changes after its page is served again past that page's cursor.
	cs, err := s.Services.Project.GetLatestChanges(ctx, projectID, stream, cursor, locales, limit)
	if err != nil {
		return serverErr(c, err)
	}

	resp := apiclient.RichPullResponse{
		Cursor:   cs.NewCursor,
		HasMore:  cs.HasMore,
		Contexts: s.pullContextEntries(ctx, projectID, stream),
	}

	// The freshness ref rides on the LAST page only. A client keeps the last
	// page's ref and discards every earlier one, so computing it per page would
	// be work whose answer is thrown away. A pull is a client's cheapest
	// contact with the server and has to stay cheap.
	if !resp.HasMore {
		if current, rerr := bowsync.CurrentRef(ctx, s.streamRefSource(), projectID, stream); rerr == nil {
			resp.Ref = &current
		}
	}

	// The decision ledger travels like the declared context: small, always
	// current, on every page rather than cursor-driven. A store without the
	// ledger capability sends none.
	if ds, ok := s.ContentStore.(store.DecisionStore); ok {
		if decisions, derr := ds.ListUnitDecisions(ctx, projectID, stream); derr == nil {
			resp.Decisions = decisions
		}
	}

	if len(cs.Changes) > 0 {
		// Collect unique block IDs from the change log.
		blockIDSet := make(map[string]struct{})
		itemSet := make(map[string]struct{})
		for _, ch := range cs.Changes {
			if ch.ChangeType != "source_removed" {
				blockIDSet[ch.BlockID] = struct{}{}
			}
		}

		if len(blockIDSet) > 0 {
			blockIDs := make([]string, 0, len(blockIDSet))
			for id := range blockIDSet {
				blockIDs = append(blockIDs, id)
			}

			// Fetch full blocks from the store.
			query := store.BlockQuery{
				ProjectID: projectID,
				Stream:    stream,
				IDs:       blockIDs,
				Limit:     len(blockIDs),
			}
			stored, err := s.Services.Project.GetBlocks(ctx, query)
			if err != nil {
				return serverErr(c, err)
			}

			resp.Blocks = make([]apiclient.SyncBlock, 0, len(stored))
			var unaddressed []string
			for _, sb := range stored {
				// The stream serves blocks by the item they belong to. A row
				// with no item is content no client can write, so it is left
				// out and the cursor still moves past its change.
				if sb.ItemName == "" {
					if sb.Block != nil {
						unaddressed = append(unaddressed, sb.Block.ID)
					}
					continue
				}
				resp.Blocks = append(resp.Blocks, apiclient.StoredBlockToSyncBlock(sb))
				itemSet[sb.ItemName] = struct{}{}
			}
			if len(unaddressed) > 0 {
				slog.WarnContext(ctx, "sync pull: left out block rows that belong to no item",
					"project_id", projectID, "stream", stream, "count", len(unaddressed), "block_ids", unaddressed)
			}
		}

		// Fetch media assets for affected items.
		if s.ContentStore != nil && len(itemSet) > 0 {
			for _, itemName := range slices.Sorted(maps.Keys(itemSet)) {
				assets, err := s.ContentStore.ListAssets(ctx, projectID, stream, itemName)
				if err != nil {
					continue // best-effort: skip media on error
				}
				for _, a := range assets {
					resp.Media = append(resp.Media, apiclient.AssetToSyncMedia(a))
				}
			}
		}
	}

	// Fire-and-forget analytics: only pulls that actually returned changed
	// content emit, so sync polling with no changes stays silent. Counts are
	// bucketed; never content.
	if s.PostHogClient != nil && len(resp.Blocks) > 0 {
		userID, _ := c.Get("user_id").(string)
		props := analytics.Props("", projectID)
		if wsID, ok := c.Get("workspace_id").(string); ok && wsID != "" {
			props[analytics.PropWorkspaceID] = wsID
		}
		props["block_count_bucket"] = analytics.CountBucket(len(resp.Blocks))
		props["has_more"] = resp.HasMore
		s.trackEvent(userID, analytics.EventContentPulled, props)
	}

	return writePullResponse(c, resp)
}

// pullContextEntries renders the project's collections as the pull's context
// content type: which collections exist, the point each occupies, who governs
// it, and which side owns it.
//
// Every collection is carried, workspace-owned and recipe-owned alike.
// Ownership is what the client keys its own decisions on, so withholding the
// rows it may not act on would leave it unable to tell "not mine to touch" from
// "not there at all".
//
// The voice profile travels as its NAME, resolved from the bound id: a name is
// what a recipe and a brand hub agree on, while an id is one instance's
// bookkeeping. Best-effort throughout: a collection listing that fails, or a
// profile id that no longer resolves, costs the pull its context rather than
// its content.
func (s *Server) pullContextEntries(ctx context.Context, projectID, stream string) []*pb.SyncContextEntry {
	if s.ContentStore == nil {
		return nil
	}
	collections, err := s.ContentStore.ListCollections(ctx, projectID, stream)
	if err != nil || len(collections) == 0 {
		return nil
	}

	profileNames := map[string]string{}
	entries := make([]*pb.SyncContextEntry, 0, len(collections))
	for _, col := range collections {
		if col == nil {
			continue
		}
		e := &pb.SyncContextEntry{
			Name:        col.Name,
			Coordinates: col.Context,
			Channel:     col.ConnectorConfig[coreprofile.PropertyChannel],
			Owner:       venue.NormalizeContextOwner(col.Owner),
			ContentHash: col.ContextHash,
		}
		if col.PreviewKind != "" || col.PreviewURL != "" {
			e.Preview = &pb.SyncPreviewSource{Kind: col.PreviewKind, Url: col.PreviewURL}
		}
		if pid := col.ConnectorConfig[coreprofile.PropertyProfileID]; pid != "" {
			name, cached := profileNames[pid]
			if !cached {
				if s.VoiceStore != nil {
					if p, perr := s.VoiceStore.GetProfile(ctx, pid); perr == nil && p != nil {
						name = p.Name
					}
				}
				profileNames[pid] = name
			}
			e.VoiceProfile = name
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b *pb.SyncContextEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	return entries
}

// carriesRecords reports whether a manifest's raw payload holds at least one
// record.
//
// The length of the raw message will not do: a JSON `null` is four bytes and an
// empty array is two, so measuring the bytes makes a push that writes no
// governance look like one that does. Such a push would then be refused
// because governance moved somewhere it never touched.
func carriesRecords(raw json.RawMessage) bool {
	var records []json.RawMessage
	if err := json.Unmarshal(raw, &records); err != nil {
		return false
	}
	return len(records) > 0
}

// carriesDecisions reports whether a manifest's decision records include one
// that decides something (venue.UnitDecision.IsDecision). Records that only say
// what was produced for a unit write no decision, so they assert nothing about
// the decisions component: they merge by record time, and a server run writes
// its own between any client's pull and push.
func carriesDecisions(raw json.RawMessage) bool {
	var records []venue.UnitDecision
	if err := json.Unmarshal(raw, &records); err != nil {
		return false
	}
	return venue.CarriesDecision(records)
}

// writtenComponents names the governance components a push commit writes, and
// so the only ones its compare-and-swap may assert.
func writtenComponents(contexts, decisions bool) []ref.Component {
	var out []ref.Component
	if contexts {
		out = append(out, ref.ComponentContext)
	}
	if decisions {
		out = append(out, ref.ComponentDecisions)
	}
	return out
}

// syncCompressorPool is a lazily-initialized zstd compression pool for pull responses.
var syncCompressorPool = compression.NewPool(nil)

// writePullResponse marshals the response as JSON and optionally compresses with zstd.
func writePullResponse(c *echo.Context, resp apiclient.RichPullResponse) error {
	data, err := json.Marshal(resp)
	if err != nil {
		return apiErr(c, http.StatusInternalServerError, "marshal response")
	}

	// Compress with zstd if the client accepts it.
	if strings.Contains(c.Request().Header.Get("Accept-Encoding"), "zstd") {
		compressed, err := syncCompressorPool.Compress(data)
		if err != nil {
			return apiErr(c, http.StatusInternalServerError, "compress response")
		}
		c.Response().Header().Set("Content-Encoding", "zstd")
		c.Response().Header().Set("Content-Type", "application/json")
		return c.Blob(http.StatusOK, "application/json", compressed)
	}

	return c.JSONBlob(http.StatusOK, data)
}

// HandleSyncGetBlocks returns blocks with full structured content for a specific item.
// Returns []SyncBlock with segments, spans, annotations, and metadata.
func (s *Server) HandleSyncGetBlocks(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.Services == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}

	projectID := c.Param("id")
	itemName := c.QueryParam("item_name")

	stream := refParam(c)

	limit := 1000
	if l := c.QueryParam("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > store.DefaultBlockLimit {
		limit = store.DefaultBlockLimit
	}
	offset := 0
	if o := c.QueryParam("offset"); o != "" {
		if parsed, err := strconv.Atoi(o); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	query := store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
		Limit:     limit,
		Offset:    offset,
	}

	blocks, err := s.Services.Project.GetBlocks(c.Request().Context(), query)
	if err != nil {
		return serverErr(c, err)
	}

	result := make([]apiclient.SyncBlock, len(blocks))
	for i, sb := range blocks {
		result[i] = apiclient.StoredBlockToSyncBlock(sb)
	}

	return c.JSON(http.StatusOK, result)
}

// pushStatus names where a push's jobs stand. A push with no jobs is its own
// answer: the deployment runs no worker, or the job is not recorded yet, and
// neither is a push whose work completed.
func pushStatus(total, completed, failed, inProgress int) string {
	switch {
	case total == 0:
		return "no_jobs"
	case inProgress > 0:
		return "in_progress"
	case failed > 0 && completed == 0:
		return "failed"
	default:
		return "completed"
	}
}

// HandleSyncPushStatus returns the aggregated status of jobs triggered by a push.
// GET /api/v1/projects/:id/sync/status?push_id=xxx
func (s *Server) HandleSyncPushStatus(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.JobStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "job system not configured")
	}

	pushID := c.QueryParam("push_id")
	if pushID == "" {
		return apiErr(c, http.StatusBadRequest, "push_id is required")
	}

	jobList, err := s.JobStore.ListJobsByPushID(c.Request().Context(), pushID)
	if err != nil {
		return serverErr(c, err)
	}

	total := len(jobList)
	completed := 0
	failed := 0
	inProgress := 0
	reason := ""

	for _, j := range jobList {
		switch j.Status {
		case jobs.StatusCompleted:
			completed++
		case jobs.StatusFailed:
			failed++
			if reason == "" {
				reason = j.Error
			}
		case jobs.StatusProcessing, jobs.StatusQueued:
			inProgress++
		}
	}

	resp := map[string]any{
		"push_id":     pushID,
		"status":      pushStatus(total, completed, failed, inProgress),
		"total":       total,
		"completed":   completed,
		"failed":      failed,
		"in_progress": inProgress,
	}
	// Why the push failed, so the person who ran `kapi push` reads the cause
	// and the remedy rather than only that it failed.
	if reason != "" {
		resp["reason"] = reason
	}
	// What the push's review gate did not accept. The producer polls this
	// endpoint until the ingest lands, so it is where a refusal decided in
	// the worker reaches the person who ran `kapi push`.
	if report := s.pushGovernanceFor(c.Request().Context(), pushID); report != nil {
		resp["governance"] = report
	}
	// What the push's terminology and context ledger parts did, once its
	// transaction committed.
	if parts := s.pushPartsFor(c.Request().Context(), pushID); parts != nil {
		if parts.Terms != nil {
			resp["terms"] = parts.Terms
		}
		if parts.Ledger != nil {
			resp["ledger"] = parts.Ledger
		}
		if len(parts.VoiceLeft) > 0 {
			resp["voice_left"] = parts.VoiceLeft
		}
	}
	return c.JSON(http.StatusOK, resp)
}
