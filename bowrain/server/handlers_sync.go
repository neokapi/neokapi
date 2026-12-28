package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/neokapi/neokapi/bowrain/principal"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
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
		// SourceLanguage is the language the producer takes each source
		// revision under: its recipe's source language.
		SourceLanguage model.LocaleID `json:"source_language"`
		// Preview and Origin say the push is a preview into an overlay of
		// that origin, so a push the stream's kind refuses is refused before
		// anything is uploaded (push_preview.go).
		Preview bool                 `json:"preview,omitempty"`
		Origin  *venue.OverlayOrigin `json:"origin,omitempty"`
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

	if r, err := s.streamKindRefusal(c.Request().Context(), req.ProjectID, req.Stream, req.Preview, req.Origin); err != nil {
		return streamUnavailable(c, err)
	} else if r.status != 0 {
		return r.write(c)
	}

	diffEngine := bowsync.NewDiffEngine(s.ContentStore, s.SyncCache).WithVoice(s.voiceHeld)

	// The model generation is checked before anything else is computed: a push
	// that would flatten what a richer kapi wrote is refused here, so the
	// refusal costs no upload and no diff.
	if !req.AllowModelDowngrade {
		if err := diffEngine.CheckContentModelEpoch(c.Request().Context(),
			req.ProjectID, req.Stream, req.ContentModelEpoch); err != nil {
			if conflict, ok := errors.AsType[*bowsync.ContentModelConflict](err); ok {
				return pushRefusal{http.StatusConflict, apiclient.PushContentModelNewerCode, conflict.Error()}.write(c)
			}
			return streamUnavailable(c, err)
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
				return pushRefusal{http.StatusConflict, apiclient.PushSourceLanguageCode, why}.write(c)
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

	// The id of this upload, which is also the id of the push its commit makes,
	// so a commit that arrives twice is one push (pushOfUpload). An unchanged
	// push has one too, because it may still commit decisions and context.
	uploadID := id.New()

	// Fast path: root hash comparison. It answers "unchanged" only when the
	// declared context matches too. Otherwise the push proceeds carrying no
	// chunks and a manifest that is nothing but the context.
	if req.RootHash != "" && !ctxDiff.Changed {
		unchanged, err := diffEngine.CheckRootHash(c.Request().Context(), req.ProjectID, req.Stream, req.RootHash)
		if err == nil && unchanged {
			return c.JSON(http.StatusOK, map[string]any{
				"upload_id":              uploadID,
				"commit_once":            true,
				"status":                 "unchanged",
				"context_changed":        false,
				"undeclared_collections": ctxDiff.Undeclared,
				"transport":              transport,
				"ref":                    currentRef,
				"parts":                  apiclient.PushParts,
			})
		}
	}

	// Full diff: compare item hashes.
	itemDiff, err := diffEngine.CompareItems(c.Request().Context(), req.ProjectID, req.Stream, req.ItemHashes)
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]any{
		"upload_id":              uploadID,
		"commit_once":            true,
		"status":                 "diff_computed",
		"changed_items":          itemDiff.ChangedItems,
		"new_items":              itemDiff.NewItems,
		"deleted_items":          itemDiff.DeletedItems,
		"unchanged_item_count":   itemDiff.UnchangedCount,
		"context_changed":        ctxDiff.Changed,
		"undeclared_collections": ctxDiff.Undeclared,
		"transport":              transport,
		"ref":                    currentRef,
		"parts":                  apiclient.PushParts,
	})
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
	// ActorName is the name the signed-in caller is shown by, for the events
	// the worker publishes. Set here, never from the client.
	ActorName string `json:"actor_name,omitempty"`
	// ActorTool and ActorTokenID name the tool and its token when a tool
	// token made the push; ActorID is then the member who issued it. Set
	// here from the signed-in caller, never from the client.
	ActorTool    string `json:"actor_tool"`
	ActorTokenID string `json:"actor_token_id"`
	// ActorClaim is the unclaimed project whose claim token made the push,
	// which names no member: ActorID is then empty. Set here, never from the
	// client.
	ActorClaim string `json:"actor_claim,omitempty"`
	// Principal is who made the push and what they may do, as the request's
	// access middleware resolved it. Set here, never taken from the client.
	Principal *principal.Principal `json:"principal,omitempty"`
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
	// ContentModelEpoch is the generation this push wrote. The worker records
	// it on the stream with the content.
	ContentModelEpoch int `json:"content_model_epoch"`
	// WholeRecipe says the scope is the recipe's own rather than the paths
	// of a scoped push.
	WholeRecipe bool `json:"whole_recipe,omitempty"`

	// Terms is the terminology part (host/venue/client.TermsEdits), checked
	// here and applied by the worker in the push's transaction. TermsAuthor
	// and TermsOnBehalfOf are set here from the signed-in caller.
	Terms           json.RawMessage `json:"terms"`
	TermsAuthor     string          `json:"terms_author"`
	TermsOnBehalfOf string          `json:"terms_on_behalf_of"`
	// ContextKey and ContextOperations are set here: the key to bind, and
	// how many context operations the project did not hold. What the push
	// changed of the context is the worker's to say, because the worker
	// admits the operations.
	ContextKey        string `json:"context_key"`
	ContextOperations int    `json:"context_operations"`

	// Preview makes the push a preview (#4487): content only, into an
	// overlay stream over main that no AI provider drafts (push_preview.go).
	Preview bool `json:"preview,omitempty"`
	// Origin is where a preview's overlay came from. A preview without one
	// is refused (push_preview.go).
	Origin *venue.OverlayOrigin `json:"origin,omitempty"`
	// Head is the commit a preview's content was built from. The worker
	// records it on the overlay once the content lands.
	Head string `json:"head,omitempty"`
}

// HandleSyncPushCommit finalizes a push by validating the manifest and enqueuing the worker job.
// POST /sync/push/commit
func (s *Server) HandleSyncPushCommit(c *echo.Context) error {
	manifestPtr, parts, digest, err := readPushCommit(c)
	if err != nil {
		if perr := s.requirePermission(c, platauth.PermManageFiles); perr != nil {
			return perr
		}
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	// Content needs manage_files. A push of context alone, its ledger part
	// and its terms part, needs only a principal who may write to the
	// project: admission judges each operation where it lands, and keeps
	// what its pusher may not make as a suggestion.
	if pushCarriesContent(manifestPtr, parts) {
		if err := s.requirePermission(c, platauth.PermManageFiles); err != nil {
			return err
		}
	} else if _, err := s.requireContextWrite(c, "", platauth.PermManageFiles); err != nil {
		return err
	}
	manifest := *manifestPtr
	// Force the project and actor to the authorized path/identity. The
	// permission middleware resolved access against c.Param("id") and the
	// authenticated user; a client-supplied project_id / actor_id / workspace
	// is not trusted (prevents writing into another tenant's project, IDOR).
	manifest.ProjectID = c.Param("id")
	// The fields this handler sets are never taken from the client.
	manifest.TermsAuthor, manifest.TermsOnBehalfOf = "", ""
	manifest.Principal = nil
	manifest.ContextKey, manifest.ContextOperations = "", 0
	// The path is authorized; a manifest-supplied stream never overrides it.
	manifest.Stream = refParam(c)
	actor := requestActorOf(c)
	manifest.ActorID, manifest.ActorTool, manifest.ActorTokenID, manifest.ActorClaim = actor.UserID, actor.Tool, actor.TokenID, actor.Claim
	manifest.ActorName, _ = c.Get("name").(string)
	// The worker judges what the push carries by this principal, as the
	// request resolved it, and never works it out again from the role. What
	// the push writes to the terms lands in every project they apply in.
	if p, ok := principalOf(c); ok {
		p, err := s.withLogProjects(c, p)
		if err != nil {
			return err
		}
		manifest.Principal = &p
	}
	manifest.ActorReview = requestReviewReach(c)
	// Resolve the workspace slug from the path-scoped project rather than
	// trusting the client. Best-effort: the worker tolerates an empty slug.
	manifest.WorkspaceSlug = ""
	// The project's source language, for the pre-check: a verdict filed under
	// it approves a source.
	var sourceLanguage string
	workspaceID := ""
	if s.ContentStore != nil {
		if proj, err := s.ContentStore.GetProject(c.Request().Context(), manifest.ProjectID); err == nil && proj != nil {
			sourceLanguage = string(proj.DefaultSourceLanguage)
			workspaceID = proj.WorkspaceID
			if proj.WorkspaceID != "" && s.AuthStore != nil {
				if ws, err := s.AuthStore.GetWorkspace(c.Request().Context(), proj.WorkspaceID); err == nil && ws != nil {
					manifest.WorkspaceSlug = ws.Slug
				}
			}
		}
	}

	// accepted writes the response to a stored commit, with what this request
	// can already say the platform will not accept.
	accepted := func(pushID string) error {
		resp := map[string]any{"push_id": pushID, "status": "queued"}
		if precheck := s.precheckPushVerdicts(c, parts["decisions"], sourceLanguage); !precheck.Empty() {
			resp["governance"] = precheck
		}
		return c.JSON(http.StatusAccepted, resp)
	}

	// A commit that arrived before gets the response of the first one. This
	// comes before the checks below, because the first commit may have changed
	// what they compare: the governance ref moves, and the worker removes the
	// chunks it applied.
	pushID, committed, err := s.pushOfUpload(c.Request().Context(), &manifest, digest)
	if errors.Is(err, errOtherContent) {
		return otherContentRefusal.write(c)
	}
	if err != nil {
		return serverErr(c, err)
	}
	if committed {
		return accepted(pushID)
	}

	// A stream keeps its kind: a preview lands only in an overlay, and an
	// overlay takes nothing else.
	if r, err := s.pushStreamRefusal(c.Request().Context(), &manifest, parts); err != nil {
		return streamUnavailable(c, err)
	} else if r.status != 0 {
		return r.write(c)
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

	// Every chunk the manifest names must already be a blob this server
	// stored, staged for the project's workspace (staging.ChunkKey).
	//
	// The check runs for every blob store, ChunkedBlobStore included.
	// HandleSyncProxyChunkUpload stores every proxied chunk through
	// BlobStore.Upload, which is content-addressed, and the ChunkedBlobStore
	// staging methods have no caller. On the self-hosted local store this is
	// the only check between a client-supplied hash and the worker that
	// resolves it.
	chunkKey, err := s.chunkKeys(c)
	if err != nil {
		return err
	}
	for _, chunk := range manifest.Chunks {
		if !isContentHash(chunk.Hash) {
			return apiErr(c, http.StatusBadRequest, fmt.Sprintf("chunk %d: hash is not a sha256 digest", chunk.Index))
		}
		exists, err := s.BlobStore.Exists(c.Request().Context(), chunkKey(chunk.Hash))
		if err != nil {
			return serverErr(c, fmt.Errorf("look chunk %d up: %w", chunk.Index, err))
		}
		if !exists {
			return apiErr(c, http.StatusBadRequest, fmt.Sprintf("chunk %d (hash %s) not found in storage", chunk.Index, chunk.Hash))
		}
	}

	// The terminology and context ledger parts, checked before anything is
	// applied: a part this request can already refuse refuses the whole push.
	if refused, err := s.acceptPushParts(c, &manifest); refused || err != nil {
		return err
	}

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
			WorkspaceID:   workspaceID,
			ProjectID:     manifest.ProjectID,
			ItemName:      jobs.SyncPushItemName,
			Stream:        manifest.Stream,
			TargetLocale:  manifest.Stream, // display only; the worker reads the manifest
			Model:         ref.Key,         // manifest blob key
			PushID:        pushID,
			Status:        jobs.StatusQueued,
			// What CommitDigest returns: a push uses no AI provider.
			ProviderConfigID: digest,
			// The manifest already names the actor for the push-completed
			// event; the row needs it too, so a push that fails reaches the
			// person whose `kapi push` is waiting on it.
			CreatedBy: manifest.ActorID,
		}
		if err := s.JobStore.CreateJob(c.Request().Context(), job); err != nil {
			// The same commit may have made the job between the look above
			// and this insert.
			same, committed, lookErr := s.pushOfUpload(c.Request().Context(), &manifest, digest)
			if errors.Is(lookErr, errOtherContent) {
				return otherContentRefusal.write(c)
			}
			if lookErr == nil && committed {
				return accepted(same)
			}
			return apiErr(c, http.StatusInternalServerError, "failed to create push job")
		}
		if err := s.JobQueue.Enqueue(c.Request().Context(), pushID); err != nil {
			// The same commit may have arrived again during the attempt and
			// put the job in the queue. Its push stays.
			if deleted, delErr := s.JobStore.DeleteUnsentJob(c.Request().Context(), pushID); delErr != nil || deleted {
				return apiErr(c, http.StatusInternalServerError, "failed to enqueue push job")
			}
		}
	}

	return accepted(pushID)
}

// errOtherContent is a commit whose upload was committed before with another
// body.
var errOtherContent = errors.New("the upload was already committed with other content")

// otherContentRefusal is the response to it. The commit stores nothing, so the
// sentence tells the person to push again, which makes a new upload.
var otherContentRefusal = pushRefusal{http.StatusConflict, apiclient.PushUploadCommittedCode,
	"this push was already committed with other content, and the new content was not stored: push again"}

// pushOfUpload returns the id of the push that the commit m makes, and whether
// an earlier commit of the same upload made it already.
//
// The id of an upload is the id of its push. A client whose connection broke
// during the commit sends the commit again, and both make one push. The id
// comes from the client, so an earlier push counts only when the same caller
// made it to the same stream of the same project. In every other case, and
// for a client that sends no id of init, the push gets a new id. An earlier
// push of the same upload with another digest is errOtherContent.
func (s *Server) pushOfUpload(ctx context.Context, m *pushCommitManifest, digest string) (pushID string, committed bool, err error) {
	if s.JobStore == nil || !id.Valid(m.UploadID) {
		return id.New(), false, nil
	}
	job, err := s.JobStore.GetJob(ctx, m.UploadID)
	if noSuch(err) {
		return m.UploadID, false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("look push %s up: %w", m.UploadID, err)
	}
	if job.ItemName != jobs.SyncPushItemName || job.ProjectID != m.ProjectID ||
		job.Stream != m.Stream || job.CreatedBy != m.ActorID {
		return id.New(), false, nil
	}
	if job.CommitDigest() != digest {
		return "", false, errOtherContent
	}
	if job.Status != jobs.StatusQueued || s.JobQueue == nil {
		return job.ID, true, nil
	}
	// A server that stopped between the job row and the queue left a job
	// without a message in the queue, so the message is sent again. A job
	// with two messages runs once, because one worker claims it. The mark
	// comes first: the commit that made the job deletes it when the queue
	// rejects it, but not after the mark.
	queued, err := s.JobStore.MarkResent(ctx, job.ID)
	if err != nil {
		return "", false, fmt.Errorf("look push %s up: %w", job.ID, err)
	}
	if !queued {
		// Between the look and the mark a worker claimed the job, or the
		// other commit deleted it.
		if _, err := s.JobStore.GetJob(ctx, job.ID); noSuch(err) {
			return job.ID, false, nil
		} else if err != nil {
			return "", false, fmt.Errorf("look push %s up: %w", job.ID, err)
		}
		return job.ID, true, nil
	}
	if err := s.JobQueue.Enqueue(ctx, job.ID); err != nil {
		return "", false, fmt.Errorf("enqueue push %s: %w", job.ID, err)
	}
	return job.ID, true, nil
}

// requestReviewReach is what the request may review: whether its resolved
// permissions hold review, and the languages they are narrowed to. It reads
// what allowsLanguage reads, so the worker's bound and the pre-check agree.
func requestReviewReach(c *echo.Context) *jobs.PushReviewReach {
	languages := callerLanguages(c)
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
	if json.Unmarshal([]byte(raw), &report) != nil || (report.Empty() && len(report.Verdicts) == 0) {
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

	// Store the chunk under the project's staging key for its content hash,
	// where the commit and the worker look for it. The hash matches the
	// client's commit manifest. The route's uploadId and chunkIndex do not
	// determine the storage key.
	chunkKey, err := s.chunkKeys(c)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if _, err := s.BlobStore.Upload(c.Request().Context(), data, storage.UploadOptions{
		ContentType: "application/octet-stream",
		Key:         chunkKey(hex.EncodeToString(sum[:])),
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

	if at := c.QueryParam("at"); at != "" {
		return s.syncPullAt(c, projectID, stream, at, cursor, limit)
	}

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

	// The decision ledger rides on every page. A client that sends
	// decisions_since holds the ledger up to that position and is sent only
	// what was written since, with the position to ask from next; a client
	// that does not send it is sent the whole ledger on every page, and keeps
	// the last page's. A store without the ledger capability sends none.
	s.pullDecisions(c, projectID, stream, &resp)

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
		s.trackPersonEvent(c.Request().Context(), userID, analytics.EventContentPulled, props)
	}

	return writePullResponse(c, resp)
}

// pullDecisions fills a pull page's decision ledger: the part written since
// the position the client sent (decisions_since), or the whole of it for a
// client that sent none. Best-effort, like the context: a ledger that cannot
// be read costs the page its decisions rather than its content.
func (s *Server) pullDecisions(c *echo.Context, projectID, stream string, resp *apiclient.RichPullResponse) {
	ctx := c.Request().Context()
	if raw := c.QueryParam("decisions_since"); raw != "" {
		since, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || since < 0 {
			since = 0
		}
		if dc, ok := s.ContentStore.(store.DecisionChangesReader); ok {
			decisions, position, derr := dc.ListUnitDecisionsSince(ctx, projectID, stream, since)
			if derr != nil {
				slog.WarnContext(ctx, "sync pull: the decision ledger could not be read",
					"project_id", projectID, "stream", stream, "error", derr)
				return
			}
			resp.Decisions = decisions
			resp.DecisionsPosition = position
			return
		}
	}
	if ds, ok := s.ContentStore.(store.DecisionStore); ok {
		if decisions, derr := ds.ListUnitDecisions(ctx, projectID, stream); derr == nil {
			resp.Decisions = decisions
		}
	}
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
					if p, perr := s.projectVoice(ctx, projectID).GetProfile(ctx, pid); perr == nil && p != nil {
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
	// The permission above is for the project in the path, so only that
	// project's jobs answer. Another project's push reads as an unknown one.
	jobList = slices.DeleteFunc(jobList, func(j *jobs.TranslationJob) bool {
		return j.ProjectID != c.Param("id")
	})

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
	// The reports below are read by push id alone, off the job row.
	if total == 0 {
		return c.JSON(http.StatusOK, resp)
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
		if !parts.Translations.Empty() {
			resp["translations"] = parts.Translations
		}
		// The files the push found gone, those that came back, and the
		// items the recipe does not mention.
		if len(parts.Retired) > 0 {
			resp["retired"] = parts.Retired
		}
		if len(parts.Returned) > 0 {
			resp["returned"] = parts.Returned
		}
		if parts.Outside != nil {
			resp["outside_recipe"] = parts.Outside
		}
		// The sources that stay as somebody changed them on the server, and
		// the conflicts a person decides.
		if !parts.Merges.Empty() {
			resp["merges"] = parts.Merges
		}
	}
	return c.JSON(http.StatusOK, resp)
}
