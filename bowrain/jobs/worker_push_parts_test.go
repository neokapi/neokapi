package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/termspush"
	"google.golang.org/protobuf/proto"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bloblocal "github.com/neokapi/neokapi/bowrain/storage/localblob"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicestore "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A push carries its content, its terminology edits and its context ledger
// objects in one manifest, and the worker applies them on one PostgreSQL
// transaction: the stores are wired exactly as bowrain-worker wires them
// (NewPostgresPushTransition over one pool). A part that fails leaves the
// project as the push found it, content included.

const (
	partsProject   = "proj-parts"
	partsWorkspace = "ws-parts"
	partsSlug      = "acme"
)

type partsEnv struct {
	deps *WorkerDeps
	db   *storage.PgDB
	cs   *bstore.PostgresStore
	ks   *knowledge.PostgresKnowledgeStore
	// granted is what the member who pushes holds, on the project and in the
	// workspace: the principal the commit handler records in the manifest.
	granted platauth.Permission
}

func newPartsEnv(t *testing.T) *partsEnv {
	t.Helper()
	return newPartsEnvGranting(t, platauth.PermAll)
}

// newPartsEnvGranting is newPartsEnv with a review gate that gives every
// member granted, on the project and on the workspace.
func newPartsEnvGranting(t *testing.T, granted platauth.Permission) *partsEnv {
	t.Helper()
	db := pgtest.NewTestDB(t)
	js, err := NewJobStore(db)
	require.NoError(t, err)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	voice, err := voicestore.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	ks, err := knowledge.NewPostgresKnowledgeStore(db)
	require.NoError(t, err)
	bs, err := bloblocal.New(t.TempDir())
	require.NoError(t, err)
	deps := &WorkerDeps{JobStore: js, ContentStore: cs, VoiceStore: voice, BlobStore: bs}
	// newPartsEnv's author manages terms, so the review gate gives the
	// terminology part effect.
	manager := func(string) termslog.Principals {
		return func(_ context.Context, projectID string, by store.Pusher) (principal.Principal, error) {
			return principal.Principal{Kind: principal.Person, UserID: by.UserID, ProjectID: projectID, Project: granted, Workspace: granted}, nil
		}
	}
	transition, err := NewPostgresPushTransition(t.Context(), db, cs, voice, ks, manager)
	require.NoError(t, err)
	deps.PushTransition = transition
	require.NoError(t, cs.CreateProject(t.Context(), &store.Project{
		ID: partsProject, Name: "Parts", WorkspaceID: partsWorkspace,
	}))
	return &partsEnv{deps: deps, db: db, cs: cs, ks: ks, granted: granted}
}

// termsStore is the workspace's terms store, read through the pool.
func (e *partsEnv) termsStore(t *testing.T) *sqlterms.PostgresStore {
	t.Helper()
	tb, err := sqlterms.NewPostgresStoreFromDB(e.db, partsSlug)
	require.NoError(t, err)
	return tb
}

// push writes a two-block chunk and a manifest carrying parts beside it, and
// runs the push job.
func (e *partsEnv) push(t *testing.T, jobID string, parts map[string]any) error {
	t.Helper()
	return e.pushBlocks(t, jobID, "Hello", parts)
}

// pushBlocks is push with the first block's source text given.
func (e *partsEnv) pushBlocks(t *testing.T, jobID, first string, parts map[string]any) error {
	t.Helper()
	return e.stagePush(t, jobID, first, parts)()
}

// stagePush uploads the push and queues its job, and returns what runs the
// job. Running it asserts nothing, so it may run on another goroutine.
func (e *partsEnv) stagePush(t *testing.T, jobID, first string, parts map[string]any) func() error {
	t.Helper()
	ctx := t.Context()
	chunk := &pb.SyncChunk{
		ContentType: "blocks",
		RecordCount: 2,
		Blocks: []*pb.SyncBlock{
			{Id: "b1", ItemName: "en.json", SourceText: first, Translatable: true},
			{Id: "b2", ItemName: "en.json", SourceText: "World", Translatable: true},
		},
	}
	data, err := proto.Marshal(chunk)
	require.NoError(t, err)
	sum := sha256.Sum256(data)
	_, err = e.deps.BlobStore.Upload(ctx, data, corestorage.UploadOptions{})
	require.NoError(t, err)

	manifest := map[string]any{
		"upload_id":      "upload-" + jobID,
		"project_id":     partsProject,
		"stream":         "main",
		"actor_id":       "user-1",
		"workspace_slug": partsSlug,
		"chunks": []map[string]any{{
			"index": 0, "content_type": "blocks", "hash": hex.EncodeToString(sum[:]),
			"record_count": 2, "byte_size": len(data),
		}},
		"items": []map[string]string{{"name": "en.json", "format": "json"}},
		"principal": principal.Principal{
			Kind: principal.Person, UserID: "user-1", WorkspaceID: partsWorkspace, ProjectID: partsProject,
			Project: e.granted, Workspace: e.granted,
		},
	}
	maps.Copy(manifest, parts)
	raw, err := json.Marshal(manifest)
	require.NoError(t, err)
	ref, err := e.deps.BlobStore.Upload(ctx, raw, corestorage.UploadOptions{})
	require.NoError(t, err)
	require.NoError(t, e.deps.JobStore.CreateJob(ctx, &TranslationJob{
		ID: jobID, ProjectID: partsProject, ItemName: SyncPushItemName,
		Model: ref.Key, PushID: "push-" + jobID, Status: StatusQueued, CreatedBy: "user-1",
	}))
	return func() error { return ProcessSyncPushJobForTest(ctx, e.deps, jobID) }
}

func (e *partsEnv) blocks(t *testing.T) int {
	t.Helper()
	got, err := e.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: partsProject, Stream: "main", ItemName: "en.json", Limit: 100})
	require.NoError(t, err)
	return len(got)
}

func (e *partsEnv) concepts(t *testing.T) []termtypes.Concept {
	t.Helper()
	got, err := e.termsStore(t).Concepts(t.Context())
	require.NoError(t, err)
	return got
}

func (e *partsEnv) contextObjects(t *testing.T) []string {
	t.Helper()
	got, err := e.cs.ListContextObjects(t.Context(), partsProject, workspace.RemoteLogDir)
	require.NoError(t, err)
	return got
}

func (e *partsEnv) contextKey(t *testing.T) string {
	t.Helper()
	key, err := e.cs.ContextKey(t.Context(), partsProject)
	require.NoError(t, err)
	return key
}

var (
	partsSegment     = workspace.SegmentName("w1", "000000000000000000000001")
	partsSegmentData = func() []byte {
		data, err := workspace.EncodeSegment([]workspace.Op{{
			ID: "000000000000000000000001", Project: "prj_parts", Kind: "context.observe",
			Payload: []byte(`{}`), At: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		}})
		if err != nil {
			panic(err)
		}
		return data
	}()
)

// partsTerms is one ordinary concept create and, when proposal is set, one
// governed operation.
func partsTerms(t *testing.T, proposal bool) *apiclient.TermsEdits {
	t.Helper()
	edits := &apiclient.TermsEdits{
		Creates: []apiclient.CreateConceptParams{{
			Domain:     "ui",
			Definition: "The main call to action.",
			Terms:      []apiclient.TermInfo{{Text: "Sign up", Locale: "en", Status: "approved"}},
		}},
	}
	if proposal {
		payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: termtypes.Concept{
			ID:    "c-banned",
			Terms: []termtypes.Term{{Text: "Click here", Locale: "en", Status: model.TermForbidden}},
		}})
		require.NoError(t, err)
		edits.Proposal = &apiclient.TermsProposal{
			Name:   "kapi push",
			Origin: "kapi-push/concepts",
			Ops:    []apiclient.ChangeSetOpInput{{Op: string(knowledge.OpConceptCreate), Payload: payload}},
		}
	}
	return edits
}

func TestPushParts_AllPartsLandTogether(t *testing.T) {
	e := newPartsEnv(t)
	ctx := t.Context()

	err := e.push(t, "job-all", map[string]any{
		"terms":              partsTerms(t, true),
		"terms_author":       "user-1",
		"context_objects":    []apiclient.ContextObjectWire{{Name: partsSegment, Data: partsSegmentData}},
		"context_key":        "prj_parts",
		"context_operations": 1,
	})
	require.NoError(t, err)

	assert.Equal(t, 2, e.blocks(t), "the content landed")
	concepts := e.concepts(t)
	require.Len(t, concepts, 1, "the ordinary create landed")
	assert.Equal(t, "The main call to action.", concepts[0].Definition)
	ledger := e.contextObjects(t)
	assert.Contains(t, ledger, partsSegment, "the ledger landed")
	assert.Equal(t, "prj_parts", e.contextKey(t), "and bound the project's context")

	// The ordinary create is recorded beside it, in the same transaction, as
	// the terms.write a checkout records for the same write, with the
	// widening that puts a concept created for the whole workspace in force
	// across it.
	var recorded, widened []string
	for _, name := range ledger {
		if name == partsSegment {
			continue
		}
		obj, err := e.cs.GetContextObject(ctx, partsProject, name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(obj.Data, "prj_parts")
		require.NoError(t, err)
		for _, op := range ops {
			var body struct {
				Steps []struct {
					PutConcepts []termtypes.Concept `json:"put_concepts"`
					WidenRules  []workspace.Rule    `json:"widen_rules"`
				} `json:"steps"`
			}
			require.NoError(t, json.Unmarshal(op.Payload, &body))
			for _, s := range body.Steps {
				switch op.Kind {
				case projector.KindTerms:
					for _, c := range s.PutConcepts {
						recorded = append(recorded, c.ID)
					}
				case projector.KindRules:
					for _, r := range s.WidenRules {
						widened = append(widened, r.ID)
					}
				default:
					t.Fatalf("unexpected operation kind %s", op.Kind)
				}
			}
		}
	}
	assert.Equal(t, []string{concepts[0].ID}, recorded, "the create is recorded in the project's log")
	assert.Equal(t, []string{projector.RuleKindConcept + ":" + concepts[0].ID}, widened, "and its widening")

	open, err := e.ks.ListOpenChangeSetsByOrigin(ctx, partsWorkspace, termspush.Origin(partsProject, "user-1"))
	require.NoError(t, err)
	require.Len(t, open, 1, "the governed edit is one change-set")
	assert.Equal(t, knowledge.ChangeSetInReview, open[0].Status)

	raw, err := e.deps.JobStore.PushParts(ctx, "push-job-all")
	require.NoError(t, err)
	var parts venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &parts))
	require.NotNil(t, parts.Terms)
	assert.Equal(t, 1, parts.Terms.ConceptsApplied)
	assert.Equal(t, 1, parts.Terms.ConceptsProposed)
	assert.Equal(t, open[0].ID, parts.Terms.ChangesetID)
	require.NotNil(t, parts.Ledger)
	assert.Equal(t, venue.PushLedgerOutcome{Objects: 1, Operations: 1, Bound: true}, *parts.Ledger)

	// The same proposal again returns the change-set already in review.
	require.NoError(t, e.push(t, "job-again", map[string]any{"terms": partsTerms(t, true), "terms_author": "user-1"}))
	raw, err = e.deps.JobStore.PushParts(ctx, "push-job-again")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(raw), &parts))
	assert.True(t, parts.Terms.ChangesetUnchanged)
	assert.Equal(t, open[0].ID, parts.Terms.ChangesetID)
}

// Each case carries content plus a part the transaction refuses. Nothing the
// push carried survives: not the blocks, not the other part.
func TestPushParts_AFailingPartRollsBackTheContent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *partsEnv)
		parts func(t *testing.T) map[string]any
		want  string
	}{
		{
			name: "a terms edit of a concept the workspace does not hold",
			parts: func(t *testing.T) map[string]any {
				edits := partsTerms(t, false)
				edits.Updates = []apiclient.ConceptEdit{{ConceptID: "c-missing", Concept: apiclient.UpdateConceptParams{Definition: "gone"}}}
				return map[string]any{
					"terms":           edits,
					"context_objects": []apiclient.ContextObjectWire{{Name: partsSegment, Data: partsSegmentData}},
					"context_key":     "prj_parts",
				}
			},
			want: "no such concept",
		},
		{
			name: "a ledger object the project holds with other bytes",
			setup: func(t *testing.T, e *partsEnv) {
				require.NoError(t, e.cs.PutContextObjects(t.Context(), partsProject, store.Member("someone"), []store.ContextObject{
					{Name: partsSegment, Data: []byte("other bytes\n")},
				}))
			},
			parts: func(t *testing.T) map[string]any {
				return map[string]any{
					"terms":           partsTerms(t, true),
					"context_objects": []apiclient.ContextObjectWire{{Name: partsSegment, Data: partsSegmentData}},
				}
			},
			want: "other bytes",
		},
		{
			name: "a ledger naming another project key than the bound one",
			setup: func(t *testing.T, e *partsEnv) {
				_, err := e.cs.BindContextKey(t.Context(), partsProject, "prj_first")
				require.NoError(t, err)
			},
			parts: func(t *testing.T) map[string]any {
				return map[string]any{
					"terms":           partsTerms(t, false),
					"context_objects": []apiclient.ContextObjectWire{{Name: partsSegment, Data: partsSegmentData}},
					"context_key":     "prj_second",
				}
			},
			want: "belongs to project key prj_first",
		},
		{
			name: "a proposal computed against terminology that has moved",
			setup: func(t *testing.T, e *partsEnv) {
				require.NoError(t, e.termsStore(t).AddConcept(t.Context(), termtypes.Concept{
					ID: "c-held", Terms: []termtypes.Term{{Text: "Held", Locale: "en", Status: model.TermApproved}},
				}))
			},
			parts: func(t *testing.T) map[string]any {
				edits := partsTerms(t, true)
				edits.Proposal.ExpectedTermsRef = "a-ref-from-before"
				return map[string]any{"terms": edits}
			},
			want: "terms governance moved since it was last observed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnv(t)
			if tc.setup != nil {
				tc.setup(t, e)
			}
			conceptsBefore := len(e.concepts(t))
			objectsBefore := e.contextObjects(t)
			keyBefore := e.contextKey(t)

			err := e.push(t, "job-fail", tc.parts(t))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)

			assert.Zero(t, e.blocks(t), "the content rolled back with the part")
			assert.Len(t, e.concepts(t), conceptsBefore, "no terminology edit survived")
			assert.Equal(t, objectsBefore, e.contextObjects(t), "no ledger object survived")
			assert.Equal(t, keyBefore, e.contextKey(t), "the context binding rolled back")
			open, err := e.ks.ListOpenChangeSetsByOrigin(t.Context(), partsWorkspace, termspush.Origin(partsProject, "user-1"))
			require.NoError(t, err)
			assert.Empty(t, open, "no change-set survived")

			job, err := e.deps.JobStore.GetJob(t.Context(), "job-fail")
			require.NoError(t, err)
			assert.Equal(t, StatusFailed, job.Status, "the producer is told the push failed")
		})
	}
}

// The worker records the review gate's verdict on the context operations a
// push brings, in the push's transaction. A member who may not manage terms
// keeps a suggestion: the keep is stored, and a verdict in the server's own
// segment names it. A manager's keep of a term rule waits for its review, and
// is named in the same way. A manager's keep of a note needs no verdict.
func TestPushParts_TheLedgerIsJudgedWithThePush(t *testing.T) {
	for _, tc := range []struct {
		name    string
		granted platauth.Permission
		subject string
		demoted bool
	}{
		{"translator", platauth.PermViewContent | platauth.PermTranslate, "term", true},
		{"manager", platauth.PermAll, "term", true},
		{"manager keeping a note", platauth.PermAll, "note", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnvGranting(t, tc.granted)
			ctx := t.Context()
			at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			observe := workspace.Op{
				ID: "000000000000000000000002", Project: "prj_parts", Kind: "context.observe", At: at,
				Payload: []byte(`{"actor":{"kind":"agent","name":"claude","session":"s1"},"subject":{"kind":"` + tc.subject + `"}}`),
			}
			keep := workspace.Op{
				ID: "000000000000000000000003", Project: "prj_parts", Kind: "context.keep", At: at,
				Payload: []byte(`{"actor":{"kind":"person"},"target":"000000000000000000000002"}`),
			}
			data, err := workspace.EncodeSegment([]workspace.Op{observe, keep})
			require.NoError(t, err)
			segment := workspace.SegmentName("w1", observe.ID)
			require.NoError(t, e.push(t, "job-judged", map[string]any{
				"context_objects":    []apiclient.ContextObjectWire{{Name: segment, Data: data}},
				"context_key":        "prj_parts",
				"context_operations": 2,
				"context_fresh":      []string{observe.ID, keep.ID},
			}))

			var demoted []string
			for _, name := range e.contextObjects(t) {
				if name == segment {
					continue
				}
				obj, err := e.cs.GetContextObject(ctx, partsProject, name)
				require.NoError(t, err)
				assert.Equal(t, store.ServerPusher(), obj.PushedBy, "the verdict is the server's own")
				ops, err := workspace.DecodeSegment(obj.Data, "prj_parts")
				require.NoError(t, err)
				for _, op := range ops {
					demoted = append(demoted, workspace.VerdictDemotes(op)...)
				}
			}
			if tc.demoted {
				assert.Equal(t, []string{keep.ID}, demoted, "the verdict names the keep and leaves the observation")
			} else {
				assert.Empty(t, demoted)
			}
		})
	}
}

// The worker refuses a ledger segment named under the server's writer name,
// though the commit handler refuses it first, and the push lands nothing.
func TestPushParts_TheServersWriterNameIsRefused(t *testing.T) {
	e := newPartsEnv(t)
	forged := workspace.SegmentName(store.ServerWriter, "000000000000000000000001")
	err := e.push(t, "job-reserved", map[string]any{
		"context_objects": []apiclient.ContextObjectWire{{Name: forged, Data: partsSegmentData}},
		"context_key":     "prj_parts",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only the server writes under")
	assert.Empty(t, e.contextObjects(t), "no ledger object is stored")
	assert.Zero(t, e.blocks(t), "the content rolls back with it")
}

// A claim token's push names no member. What it stores is stamped with the
// claim, never with nobody, and the review gate admits none of its governed
// operations: the keep it carried is demoted by the verdict recorded with it.
func TestPushParts_AClaimPushIsStampedWithTheClaim(t *testing.T) {
	e := newPartsEnv(t)
	ctx := t.Context()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	observe := workspace.Op{
		ID: "000000000000000000000012", Project: "prj_parts", Kind: "context.observe", At: at,
		Payload: []byte(`{"actor":{"kind":"agent","name":"claude","session":"s1"},"subject":{"kind":"term"}}`),
	}
	keep := workspace.Op{
		ID: "000000000000000000000013", Project: "prj_parts", Kind: "context.keep", At: at,
		Payload: []byte(`{"actor":{"kind":"person"},"target":"000000000000000000000012"}`),
	}
	data, err := workspace.EncodeSegment([]workspace.Op{observe, keep})
	require.NoError(t, err)
	segment := workspace.SegmentName("w1", observe.ID)
	require.NoError(t, e.push(t, "job-claim", map[string]any{
		"actor_id":           "",
		"actor_claim":        partsProject,
		"context_objects":    []apiclient.ContextObjectWire{{Name: segment, Data: data}},
		"context_key":        "prj_parts",
		"context_operations": 2,
		"context_fresh":      []string{observe.ID, keep.ID},
	}))

	obj, err := e.cs.GetContextObject(ctx, partsProject, segment)
	require.NoError(t, err)
	assert.Equal(t, store.Pusher{Claim: partsProject}, obj.PushedBy)

	readable, err := termslog.ReadGated(ctx, e.cs, &termslog.Gate{}, partsProject, "prj_parts")
	require.NoError(t, err)
	for _, a := range readable.Admitted {
		assert.NotEqual(t, keep.ID, a.Op.ID, "the claim's keep takes effect")
	}
}
