package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// The platform is authoritative for review governance: a push moves content, it
// does not decide. These tests are the proof, and they run the whole worker
// against a real store, because every part of the answer is persistence
// rather than arithmetic: the rung on a decoded block, the ledger row, the
// authorship the policy reads.

// pushAuthority is a review.Authority with the answers stated rather than
// resolved: which languages the pusher may review, and what the workspace
// policy is.
type pushAuthority struct {
	review   map[string]bool
	mode     platauth.SoDMode
	failWith error
	// modeUnread is the error reading the policy meets.
	modeUnread error
}

func (a pushAuthority) GetSoDMode(context.Context, string) (platauth.SoDMode, error) {
	if a.modeUnread != nil {
		return "", a.modeUnread
	}
	if a.mode == "" {
		return platauth.SoDOff, nil
	}
	return a.mode, nil
}

func (a pushAuthority) AllowsLanguage(_ context.Context, q review.Query) (bool, error) {
	if a.failWith != nil {
		return false, a.failWith
	}
	return a.review[q.Locale], nil
}

// governedPush is one push, as the worker receives it: blocks, decision
// records, and the authenticated pusher who sent them.
type governedPush struct {
	projectID string
	actor     string
	// tool is the tool whose token made the push, empty for a person.
	tool   string
	blocks []*model.Block
	// again is sent in a second chunk, after blocks.
	again []*model.Block
	// loose are blocks of no item, sent in the first chunk beside blocks.
	loose     []*model.Block
	item      string
	decisions []venue.UnitDecision
	writes    []venue.EditionWrite
	// reach is what the committing request could review, as the commit
	// handler records it. Nil is a request holding review permission in
	// every language, which the authority then narrows to the member.
	reach *PushReviewReach
	// noReach sends no reach: a push committed before the record existed.
	noReach bool
}

// run puts the push through the worker and returns the job's outcome.
func (p governedPush) run(t *testing.T, deps *WorkerDeps, jobID string) error {
	t.Helper()
	ctx := t.Context()

	var chunks []map[string]any
	for i, blocks := range [][]*model.Block{p.blocks, p.again} {
		if i > 0 && len(blocks) == 0 {
			continue
		}
		syncBlocks := make([]*pb.SyncBlock, 0, len(blocks))
		for _, b := range blocks {
			syncBlocks = append(syncBlocks, venue.BlockToProto(b, p.item))
		}
		if i == 0 {
			for _, b := range p.loose {
				syncBlocks = append(syncBlocks, venue.BlockToProto(b, ""))
			}
		}
		chunk := &pb.SyncChunk{ContentType: "blocks", RecordCount: int32(len(syncBlocks)), Blocks: syncBlocks}
		chunkData, err := proto.Marshal(chunk)
		require.NoError(t, err)
		sum := sha256.Sum256(chunkData)
		_, err = stageChunk(t, ctx, deps, p.projectID, chunkData)
		require.NoError(t, err)
		chunks = append(chunks, map[string]any{
			"index": i, "content_type": "blocks", "hash": hex.EncodeToString(sum[:]),
			"record_count": len(syncBlocks), "byte_size": len(chunkData),
		})
	}

	items, _ := json.Marshal([]map[string]string{{"name": p.item, "format": "json"}})
	decisions, _ := json.Marshal(p.decisions)
	writes, _ := json.Marshal(p.writes)
	manifest := map[string]any{
		"project_id": p.projectID,
		"stream":     "main",
		"actor_id":   p.actor,
		"actor_tool": p.tool,
		"chunks":     chunks,
		"items":      json.RawMessage(items),
		"decisions":  json.RawMessage(decisions),
		"writes":     json.RawMessage(writes),
	}
	switch {
	case p.noReach:
	case p.reach != nil:
		manifest["actor_review"] = p.reach
	default:
		manifest["actor_review"] = PushReviewReach{Review: true}
	}
	manifestData, _ := json.Marshal(manifest)
	ref, err := deps.BlobStore.Upload(ctx, manifestData, corestorage.UploadOptions{})
	require.NoError(t, err)

	job := &TranslationJob{
		ID: jobID, ProjectID: p.projectID, ItemName: SyncPushItemName,
		Model: ref.Key, PushID: "push-" + jobID, Status: StatusQueued,
	}
	require.NoError(t, deps.JobStore.CreateJob(ctx, job))
	return ProcessSyncPushJobForTest(ctx, deps, job.ID)
}

// storedTarget is the rung the venue holds for one block's locale.
func storedTarget(t *testing.T, deps *WorkerDeps, projectID, item, locale string) model.TargetStatus {
	t.Helper()
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{
		ProjectID: projectID, Stream: "main", ItemName: item, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	target, ok := rows[0].Block.Edition(model.Variant(model.LocaleID(locale)))
	require.True(t, ok, "the content must land whatever the gate said about its rung")
	return model.TargetStatus(target.Status)
}

// heldDecision is the ledger row for one unit, or false when the venue holds
// none.
func heldDecision(t *testing.T, deps *WorkerDeps, projectID, unit, variant string) (venue.UnitDecision, bool) {
	t.Helper()
	ds, ok := deps.ContentStore.(store.DecisionStore)
	require.True(t, ok)
	rows, err := ds.ListUnitDecisions(t.Context(), projectID, "main")
	require.NoError(t, err)
	for _, d := range rows {
		if d.Unit == unit && d.Variant == variant {
			return d, true
		}
	}
	return venue.UnitDecision{}, false
}

// reviewedBlock is one translated, approved unit as a push carries it.
func reviewedBlock(id, source, locale, target string, status model.TargetStatus) *model.Block {
	b := &model.Block{ID: id, Name: id, Translatable: true}
	b.SetSourceText(source)
	b.SetTargetText(model.LocaleID(locale), target)
	b.SetEditionStatus(model.Variant(model.LocaleID(locale)), model.Status(status))
	return b
}

func TestPushReviewGovernance(t *testing.T) {
	const item = "en.json"
	const locale = "fr"

	// The unit's durable identity is the store's, so the decision records are
	// built after the first push has told us what it is.
	setup := func(t *testing.T, auth review.Authority) (*WorkerDeps, string) {
		t.Helper()
		deps := newTestWorkerDeps(t)
		deps.ReviewAuthority = auth
		projectID := "gov-" + t.Name()
		require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
			&store.Project{ID: projectID, Name: "Governed", DefaultSourceLanguage: "en"}))
		return deps, projectID
	}

	t.Run("a reviewer's approval is stored, and attributed to them", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{review: map[string]bool{locale: true}})
		push := governedPush{
			projectID: pid, actor: "u-reviewer", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
			decisions: []venue.UnitDecision{{
				ItemName: item, Unit: "b1", Variant: locale,
				Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
				DecidedBy: "someone-else@example.com", Updated: "2026-09-03T10:00:00Z",
			}},
		}
		require.NoError(t, push.run(t, deps, "job-approve"))

		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))
		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok, "an approval the pusher may make is recorded")
		assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
		assert.Equal(t, "u-reviewer", d.DecidedBy,
			"the decider is the authenticated pusher, never the string the client sent")
	})

	t.Run("without review permission the rung is refused and the content lands", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{review: map[string]bool{}})
		push := governedPush{
			projectID: pid, actor: "u-translator", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
			decisions: []venue.UnitDecision{{
				ItemName: item, Unit: "b1", Variant: locale,
				Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
				DecidedBy: "u-translator", Updated: "2026-09-03T10:00:00Z",
			}},
		}
		require.NoError(t, push.run(t, deps, "job-refused"), "a refused rung never fails the push")

		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, locale),
			"the translation lands; the rung above translated does not")
		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok, "the basis is kept: the venue knows the translation exists")
		assert.Empty(t, d.ReviewState, "no verdict is recorded for a pusher who may not review")
		assert.Empty(t, d.DecidedBy)
		assert.Equal(t, string(model.TargetStatusTranslated), d.Status)
	})

	t.Run("an established block without permission is refused as an approval", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{review: map[string]bool{}})
		push := governedPush{
			projectID: pid, actor: "u-translator", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", "de", "Guten Tag", model.TargetStatusEstablished)},
		}
		require.NoError(t, push.run(t, deps, "job-rung"))
		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, "de"))

		report := jobGovernance(t, deps, "push-job-rung")
		require.Len(t, report.Refusals, 1)
		assert.Equal(t, venue.VerdictApproval, report.Refusals[0].Kind)
		assert.Equal(t, "de", report.Refusals[0].Locale)
		assert.Equal(t, venue.RefusedNoReviewPermission, report.Refusals[0].Reason)
		assert.Equal(t, 1, report.Refusals[0].Count)
	})

	t.Run("separation of duties refuses the pusher's own writing", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{
			review: map[string]bool{locale: true}, mode: platauth.SoDBlock,
		})
		// The pusher wrote this translation by hand: the venue holds a target
		// it attributes to them.
		seedHandWritten(t, deps, pid, item, "u-author", locale, "Bonjour")

		push := governedPush{
			projectID: pid, actor: "u-author", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
		}
		require.NoError(t, push.run(t, deps, "job-sod"))
		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, locale))

		report := jobGovernance(t, deps, "push-job-sod")
		require.Len(t, report.Refusals, 1)
		assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
	})

	t.Run("separation of duties holds a translation written on a checkout across pushes", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{
			review: map[string]bool{locale: true}, mode: platauth.SoDBlock,
		})
		source := &model.Block{ID: "b1", Name: "b1", Translatable: true}
		source.SetSourceText("Hello")
		handWrite := venue.EditionWrite{ItemName: item, Unit: "b1", Variant: locale,
			Revision: frRevision("Bonjour"), Writer: venue.WriterPerson, Origin: "apply"}
		// Ada writes the translation by hand on her checkout and pushes. The
		// venue holds no translation of it: the push carries her write alone.
		require.NoError(t, governedPush{projectID: pid, actor: "u-ada", item: item,
			blocks: []*model.Block{source}, writes: []venue.EditionWrite{handWrite}}.run(t, deps, "job-write"))

		approval := venue.UnitDecision{
			ItemName: item, Unit: "b1", Variant: locale,
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
			Updated: time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
		}
		// Later she approves it, and pushes the approval alone.
		require.NoError(t, governedPush{projectID: pid, actor: "u-ada", item: item,
			decisions: []venue.UnitDecision{approval}}.run(t, deps, "job-own-approval"))
		report := jobGovernance(t, deps, "push-job-own-approval")
		require.Len(t, report.Refusals, 1)
		assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
		d, _ := heldDecision(t, deps, pid, "b1", locale)
		assert.Empty(t, d.ReviewState, "her approval of her own translation is not recorded")

		// Ben's checkout pulled her record and sends her write again beside
		// his approval: he did not write it, and his approval stands.
		approval.Updated = time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339)
		require.NoError(t, governedPush{projectID: pid, actor: "u-ben", item: item,
			decisions: []venue.UnitDecision{approval}, writes: []venue.EditionWrite{handWrite}}.run(t, deps, "job-ben"))
		assert.True(t, jobGovernance(t, deps, "push-job-ben").Empty())
		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok)
		assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
		assert.Equal(t, "u-ben", d.DecidedBy)
	})

	t.Run("a warning policy records the conflict and accepts the rung", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{
			review: map[string]bool{locale: true}, mode: platauth.SoDWarn,
		})
		seedHandWritten(t, deps, pid, item, "u-author", locale, "Bonjour")

		push := governedPush{
			projectID: pid, actor: "u-author", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
		}
		require.NoError(t, push.run(t, deps, "job-sod-warn"))
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))
		assert.True(t, jobGovernance(t, deps, "push-job-sod-warn").Empty(),
			"warn allows the verdict, so there is nothing to report as refused")
	})

	t.Run("a file that returns is judged against the approvals it returns with", func(t *testing.T) {
		authority := pushAuthority{review: map[string]bool{locale: true}}
		deps, pid := setup(t, authority)
		established := func(key string) []*model.Block {
			return []*model.Block{reviewedBlock(key, "Hello", locale, "Bonjour", model.TargetStatusEstablished)}
		}
		require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item, blocks: established("b1")}.run(t, deps, "job-approve"))
		require.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))
		require.NoError(t, deps.ContentStore.(store.PushApplyStore).ApplyPush(t.Context(), func(tx store.PushApplier) error {
			_, err := tx.RetireItems(t.Context(), pid, []string{item})
			return err
		}))

		// Someone who may not review pushes the file back, under another key.
		authority.review[locale] = false
		back := governedPush{projectID: pid, actor: "u-translator", item: item, blocks: established("b2")}
		require.NoError(t, back.run(t, deps, "job-back"))
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))
		assert.True(t, jobGovernance(t, deps, "push-job-back").Empty())
	})

	t.Run("re-pushing a verdict the venue already holds is not a decision", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{review: map[string]bool{locale: true}})
		approved := venue.UnitDecision{
			ItemName: item, Unit: "b1", Variant: locale,
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			DecidedBy: "u-reviewer", Updated: "2026-09-03T10:00:00Z",
		}
		first := governedPush{
			projectID: pid, actor: "u-reviewer", item: item,
			blocks:    []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
			decisions: []venue.UnitDecision{approved},
		}
		require.NoError(t, first.run(t, deps, "job-first"))

		// The same record, sent by somebody who holds no review permission at
		// all. It is not a new decision, so it is not refused.
		deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
		again := governedPush{
			projectID: pid, actor: "u-nobody", item: item,
			blocks:    []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
			decisions: []venue.UnitDecision{approved},
		}
		require.NoError(t, again.run(t, deps, "job-again"))

		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok)
		assert.Equal(t, venue.ReviewStateApproved, d.ReviewState, "the standing approval is untouched")
		assert.Equal(t, "u-reviewer", d.DecidedBy, "and it still names the person who made it")

		report := jobGovernance(t, deps, "push-job-again")
		for _, r := range report.Refusals {
			assert.NotEqual(t, venue.VerdictApproval, r.Kind,
				"re-sending what the venue holds must not be reported as a refused decision: %+v", r)
		}
	})

	t.Run("a rejection lands at draft, and counts as one only from a reviewer of the language", func(t *testing.T) {
		rejection := venue.UnitDecision{
			ItemName: item, Unit: "b1", Variant: locale,
			Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected, Note: "Too formal.",
			Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
			DecidedBy: "u-somebody", DecidedAt: "2026-09-03T10:00:00Z", Updated: "2026-09-03T10:00:00Z",
		}
		push := func(actor string, token bool) governedPush {
			p := governedPush{
				projectID: "", actor: actor, item: item,
				blocks:    []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusDraft)},
				decisions: []venue.UnitDecision{rejection},
			}
			if token {
				p.reach = &PushReviewReach{Review: true, APIToken: true}
			}
			return p
		}
		waiting := func(t *testing.T, deps *WorkerDeps, pid string) int {
			t.Helper()
			_, n, err := deps.ContentStore.ListPendingReview(t.Context(), store.PendingReviewQuery{ProjectID: pid, Stream: "main"})
			require.NoError(t, err)
			return n
		}
		for _, tc := range []struct {
			name    string
			permits map[string]bool
			token   bool
			reason  string
		}{
			{"a reviewer of the language", map[string]bool{locale: true}, false, ""},
			{"a translator", map[string]bool{}, false, venue.RefusedRejection},
			{"a reviewer of another language", map[string]bool{"de-DE": true}, false, venue.RefusedRejection},
			{"a token of somebody who may review", map[string]bool{locale: true}, true, venue.RefusedTokenApproval},
		} {
			t.Run(tc.name, func(t *testing.T) {
				deps, pid := setup(t, pushAuthority{review: tc.permits})
				// A colleague's translation waits for review.
				require.NoError(t, governedPush{projectID: pid, actor: "u-colleague", item: item,
					blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusTranslated)}}.run(t, deps, "job-write"))
				require.Equal(t, 1, waiting(t, deps, pid))

				p := push("u-pusher", tc.token)
				p.projectID = pid
				require.NoError(t, p.run(t, deps, "job-reject"))
				assert.Equal(t, model.TargetStatusDraft, storedTarget(t, deps, pid, item, locale))
				d, ok := heldDecision(t, deps, pid, "b1", locale)
				require.True(t, ok)
				report := jobGovernance(t, deps, "push-job-reject")
				if tc.reason == "" {
					assert.Equal(t, venue.ReviewStateRejected, d.ReviewState)
					assert.Equal(t, "u-pusher", d.DecidedBy)
					assert.True(t, report.Empty())
					assert.Zero(t, waiting(t, deps, pid), "a reviewer has decided on it")
					return
				}
				assert.Empty(t, d.ReviewState, "nobody who may review has decided on it")
				assert.Empty(t, d.DecidedBy)
				assert.Equal(t, 1, waiting(t, deps, pid), "so it waits for a reviewer")
				assert.Equal(t, []venue.DecisionRefusal{{Locale: locale, Kind: venue.VerdictDemotion, Reason: tc.reason, Count: 1}}, report.Refusals)

				// The producer that takes the answer sends no rejection again,
				// and one that keeps its own is refused again.
				require.NoError(t, p.run(t, deps, "job-reject-again"))
				assert.Equal(t, 1, waiting(t, deps, pid))
			})
		}

		t.Run("a rejection the platform holds is no new one", func(t *testing.T) {
			deps, pid := setup(t, pushAuthority{review: map[string]bool{locale: true}})
			p := push("u-reviewer", false)
			p.projectID = pid
			require.NoError(t, p.run(t, deps, "job-reject"))
			deps.ReviewAuthority = pushAuthority{}
			p.actor = "u-translator"
			require.NoError(t, p.run(t, deps, "job-again"))
			d, ok := heldDecision(t, deps, pid, "b1", locale)
			require.True(t, ok)
			assert.Equal(t, venue.ReviewStateRejected, d.ReviewState)
			assert.Equal(t, "u-reviewer", d.DecidedBy)
			assert.True(t, jobGovernance(t, deps, "push-job-again").Empty())
			assert.Zero(t, waiting(t, deps, pid))
		})

		t.Run("a reviewer's decision stands against a translator's rejection", func(t *testing.T) {
			deps, pid := setup(t, pushAuthority{review: map[string]bool{locale: true}})
			p := push("u-reviewer", false)
			p.projectID = pid
			require.NoError(t, p.run(t, deps, "job-reject"))
			deps.ReviewAuthority = pushAuthority{}
			p.actor = "u-translator"
			p.blocks = []*model.Block{reviewedBlock("b1", "Hello", locale, "Salut", model.TargetStatusDraft)}
			p.decisions = []venue.UnitDecision{rejection}
			p.decisions[0].Revision, p.decisions[0].Updated = frRevision("Salut"), "2026-09-04T10:00:00Z"
			require.NoError(t, p.run(t, deps, "job-other"))
			d, ok := heldDecision(t, deps, pid, "b1", locale)
			require.True(t, ok)
			assert.Equal(t, frRevision("Bonjour"), d.Revision, "the reviewer rejected the earlier wording")
			report := jobGovernance(t, deps, "push-job-other")
			require.Len(t, report.Units, 1)
			require.NotNil(t, report.Units[0].Held, "which goes back to the producer")
			assert.Equal(t, 1, waiting(t, deps, pid), "and the new wording waits for review")
		})
	})

	t.Run("an unanswerable permission fails the push rather than demoting", func(t *testing.T) {
		deps, pid := setup(t, pushAuthority{failWith: errors.New("auth store unreachable")})
		push := governedPush{
			projectID: pid, actor: "u-reviewer", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
		}
		err := push.run(t, deps, "job-unanswerable")
		require.Error(t, err, "a question that could not be asked is not an answer of no")

		rows, qerr := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{
			ProjectID: pid, Stream: "main", ItemName: item, Limit: 10,
		})
		require.NoError(t, qerr)
		assert.Empty(t, rows, "the transition rolled back, so the producer still holds the work")
	})

	t.Run("a deployment that cannot check permissions refuses a push carrying a verdict", func(t *testing.T) {
		deps, pid := setup(t, nil)
		deps.ReviewAuthority = nil
		withVerdict := governedPush{
			projectID: pid, actor: "u-reviewer", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
		}
		require.Error(t, withVerdict.run(t, deps, "job-nogate"))

		// A push claiming nothing is unaffected: it needs no gate.
		plain := governedPush{
			projectID: pid, actor: "u-translator", item: item,
			blocks: []*model.Block{reviewedBlock("b2", "Bye", locale, "Au revoir", model.TargetStatusTranslated)},
		}
		require.NoError(t, plain.run(t, deps, "job-plain"))
	})
}

// A push that lowers a target the venue holds at established, keeping the
// translation and the source the approval blessed, is withdrawing that
// approval. The web asks review permission for the language before it lets an
// un-review or a rejection do the same, and the worker asks the same question.
// A refused withdrawal keeps the venue's rung and ledger record, and the record
// travels back so the producer can hold the same; an edited translation is not
// a withdrawal and lands at translated, as an edit on the web does.
func TestPushReviewGovernance_ApprovalWithdrawal(t *testing.T) {
	const item = "en.json"
	const locale = "fr"
	const source, text = "Hello", "Bonjour"

	// approved is the ledger record an approval leaves, as a push carries it;
	// withdrawn is the same unit's record after a local un-review: the basis,
	// written later.
	approved := venue.UnitDecision{
		ItemName: item, Unit: "b1", Variant: locale,
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Revision: frRevision(text), Basis: srcRevision(source),
		DecidedBy: "u-reviewer", DecidedAt: "2026-09-03T10:00:00Z", Updated: "2026-09-03T10:00:00Z",
	}
	withdrawn := approved.AsBasis(model.TargetStatusTranslated)
	withdrawn.Updated = "2026-09-04T10:00:00Z"

	// venueHolding is a venue holding the unit at one rung, decided by a
	// reviewer, with the review authority the test under it wants.
	venueHolding := func(t *testing.T, rung model.TargetStatus, held venue.UnitDecision, auth review.Authority) (*WorkerDeps, string) {
		t.Helper()
		deps := newTestWorkerDeps(t)
		deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}}
		pid := "gov-withdraw-" + t.Name()
		require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
			&store.Project{ID: pid, Name: "Established", DefaultSourceLanguage: "en"}))
		first := governedPush{
			projectID: pid, actor: "u-reviewer", item: item,
			blocks:    []*model.Block{reviewedBlock("b1", source, locale, text, rung)},
			decisions: []venue.UnitDecision{held},
		}
		require.NoError(t, first.run(t, deps, "job-hold"))
		require.Equal(t, rung, storedTarget(t, deps, pid, item, locale))
		deps.ReviewAuthority = auth
		return deps, pid
	}

	// withdrawal is the push a local un-review produces: the same translation
	// at translated, and the basis where the approval was.
	withdrawal := func(pid, actor string) governedPush {
		return governedPush{
			projectID: pid, actor: actor, item: item,
			blocks:    []*model.Block{reviewedBlock("b1", source, locale, text, model.TargetStatusTranslated)},
			decisions: []venue.UnitDecision{withdrawn},
		}
	}

	t.Run("without review permission the approval stands and is reported", func(t *testing.T) {
		deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{review: map[string]bool{}})
		require.NoError(t, withdrawal(pid, "u-translator").run(t, deps, "job-withdraw"),
			"a refused withdrawal never fails the push")

		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale),
			"the venue's rung stands")
		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok)
		assert.Equal(t, venue.ReviewStateApproved, d.ReviewState, "and so does its ledger record")
		assert.Equal(t, "u-reviewer", d.DecidedBy)

		report := jobGovernance(t, deps, "push-job-withdraw")
		require.Len(t, report.Refusals, 1)
		assert.Equal(t, venue.DecisionRefusal{
			Locale: locale, Kind: venue.VerdictDemotion, Reason: venue.RefusedEstablishedWithdrawal, Count: 1,
		}, report.Refusals[0], "stated twice, on the block and in its record, and counted once")
		require.Len(t, report.Units, 1)
		unit := report.Units[0]
		assert.Equal(t, "b1", unit.Unit)
		assert.Equal(t, venue.RefusedEstablishedWithdrawal, unit.Reason)
		require.NotNil(t, unit.Held, "the record the venue kept travels back for the producer to hold")
		assert.Equal(t, venue.ReviewStateApproved, unit.Held.ReviewState)
		assert.Equal(t, "u-reviewer", unit.Held.DecidedBy)
		assert.Equal(t, approved.Revision, unit.Held.Revision)
	})

	// The governance compares the source revision the venue holds with the
	// pushed block's, taken under the project's source language. A worker that
	// cannot read the project cannot take it, so it refuses the push rather than
	// read the withdrawal as an edit and land it unjudged.
	t.Run("a push to a project the worker cannot read is refused", func(t *testing.T) {
		deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{review: map[string]bool{}})
		pg, ok := deps.ContentStore.(*bstore.PostgresStore)
		require.True(t, ok)
		deps.ContentStore = unreadableProject{pg}
		lowered := governedPush{
			projectID: pid, actor: "u-translator", item: item,
			blocks: []*model.Block{reviewedBlock("b1", source, locale, text, model.TargetStatusTranslated)},
		}
		require.Error(t, lowered.run(t, deps, "job-unread"))

		deps.ContentStore = pg
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale),
			"the approval stands")
	})

	t.Run("with review permission the withdrawal lands and is audited", func(t *testing.T) {
		deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{review: map[string]bool{locale: true}})
		bus := &recordingBus{}
		deps.EventBus = bus
		require.NoError(t, withdrawal(pid, "u-reviewer-2").run(t, deps, "job-withdraw-ok"))

		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, locale))
		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok)
		assert.Empty(t, d.ReviewState, "the ledger holds the basis the push carried")
		assert.Equal(t, string(model.TargetStatusTranslated), d.Status)
		assert.True(t, jobGovernance(t, deps, "push-job-withdraw-ok").Empty())

		decided := pushDecided(t, bus)
		require.Len(t, decided, 1, "one entry for the push's rungs in the language")
		assert.Equal(t, "u-reviewer-2", decided[0].Actor)
		assert.Equal(t, `{"unreviewed":1}`, decided[0].Data["decisions"],
			"one rung change, however many times the push stated it")
		assert.Equal(t, "push", decided[0].Data["via"])
	})

	t.Run("a rejection of an established target is held to the same permission", func(t *testing.T) {
		rejected := withdrawn
		rejected.Status = string(model.TargetStatusDraft)
		rejected.ReviewState = venue.ReviewStateRejected
		for _, tc := range []struct {
			name    string
			permits map[string]bool
			want    model.TargetStatus
		}{
			{"refused", map[string]bool{}, model.TargetStatusEstablished},
			{"accepted", map[string]bool{locale: true}, model.TargetStatusDraft},
		} {
			t.Run(tc.name, func(t *testing.T) {
				deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{review: tc.permits})
				push := governedPush{
					projectID: pid, actor: "u-translator", item: item,
					blocks:    []*model.Block{reviewedBlock("b1", source, locale, text, model.TargetStatusDraft)},
					decisions: []venue.UnitDecision{rejected},
				}
				require.NoError(t, push.run(t, deps, "job-reject"))
				assert.Equal(t, tc.want, storedTarget(t, deps, pid, item, locale))
				d, ok := heldDecision(t, deps, pid, "b1", locale)
				require.True(t, ok)
				if tc.want == model.TargetStatusDraft {
					assert.Equal(t, venue.ReviewStateRejected, d.ReviewState)
					assert.True(t, jobGovernance(t, deps, "push-job-reject").Empty())
					return
				}
				assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
				assert.Len(t, jobGovernance(t, deps, "push-job-reject").Refusals, 1)
			})
		}
	})

	t.Run("an edited translation is not a withdrawal and lands at translated", func(t *testing.T) {
		deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{review: map[string]bool{}})
		edited := withdrawn
		edited.Revision = frRevision("Salut")
		push := governedPush{
			projectID: pid, actor: "u-translator", item: item,
			blocks:    []*model.Block{reviewedBlock("b1", source, locale, "Salut", model.TargetStatusTranslated)},
			decisions: []venue.UnitDecision{edited},
		}
		require.NoError(t, push.run(t, deps, "job-edit"))

		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, locale),
			"an approval judged one translation; rewriting it invalidates the approval, as an edit on the web does")
		d, ok := heldDecision(t, deps, pid, "b1", locale)
		require.True(t, ok)
		assert.Empty(t, d.ReviewState)
		assert.Equal(t, edited.Revision, d.Revision)
		assert.True(t, jobGovernance(t, deps, "push-job-edit").Empty())
	})

	t.Run("a basis record alone does not overwrite a standing approval", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			permits map[string]bool
			want    string
		}{
			{"without permission", map[string]bool{}, venue.ReviewStateApproved},
			{"with permission", map[string]bool{locale: true}, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{review: tc.permits})
				// The block as it was pulled, still established; only the
				// record says otherwise.
				push := governedPush{
					projectID: pid, actor: "u-translator", item: item,
					blocks:    []*model.Block{reviewedBlock("b1", source, locale, text, model.TargetStatusEstablished)},
					decisions: []venue.UnitDecision{withdrawn},
				}
				require.NoError(t, push.run(t, deps, "job-basis"))
				d, ok := heldDecision(t, deps, pid, "b1", locale)
				require.True(t, ok)
				assert.Equal(t, tc.want, d.ReviewState)
				if tc.want == "" {
					assert.True(t, jobGovernance(t, deps, "push-job-basis").Empty())
					return
				}
				assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))
				report := jobGovernance(t, deps, "push-job-basis")
				require.Len(t, report.Refusals, 1)
				assert.Equal(t, venue.VerdictDemotion, report.Refusals[0].Kind)
				require.Len(t, report.Units, 1)
				assert.NotNil(t, report.Units[0].Held)
			})
		}
	})

	t.Run("a permission that cannot be resolved fails the push rather than deciding", func(t *testing.T) {
		deps, pid := venueHolding(t, model.TargetStatusEstablished, approved, pushAuthority{failWith: errors.New("auth store unreachable")})
		require.Error(t, withdrawal(pid, "u-reviewer").run(t, deps, "job-unanswerable"))
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale),
			"the transition rolled back")

		deps.ReviewAuthority = nil
		require.Error(t, withdrawal(pid, "u-reviewer").run(t, deps, "job-nogate"),
			"a deployment with no way to ask refuses a push that withdraws an approval")
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))
	})
}

// jobGovernance reads back what the worker recorded about a push's refusals.
func jobGovernance(t *testing.T, deps *WorkerDeps, pushID string) venue.PushGovernance {
	t.Helper()
	raw, err := deps.JobStore.PushGovernance(t.Context(), pushID)
	require.NoError(t, err)
	var report venue.PushGovernance
	if raw != "" {
		require.NoError(t, json.Unmarshal([]byte(raw), &report))
	}
	return report
}

// seedHandWritten puts a translation in the venue attributed to one person, so
// the separation-of-duties policy has an author to recognise.
func seedHandWritten(t *testing.T, deps *WorkerDeps, projectID, item, author, locale, text string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, deps.ContentStore.StoreItem(ctx, projectID, "main", &store.Item{
		Name: item, Format: "json", ItemType: "file",
	}))
	b := &model.Block{ID: "b1", Name: "b1", Translatable: true}
	b.SetSourceText("Hello")
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", item, []*model.Block{b}))

	rows, err := deps.ContentStore.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID, Stream: "main", ItemName: item, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	rows[0].Block.SetTargetText(model.LocaleID(locale), text)
	wctx := bstore.WithChangeContext(ctx, bstore.ChangeContext{Actor: author})
	require.NoError(t, deps.ContentStore.StoreBlocks(wctx, projectID, "main", []*model.Block{rows[0].Block}))
}

// pushDecided is the review.push_decided records a push published, and fails
// the test if it published any per-target review.decided.
func pushDecided(t *testing.T, bus *recordingBus) []platev.Event {
	t.Helper()
	var decided []platev.Event
	for _, ev := range bus.published() {
		switch ev.Type {
		case platev.EventReviewPushDecided:
			decided = append(decided, ev)
		case platev.EventReviewDecided:
			t.Errorf("a push recorded a per-target review.decided for %s; it records one review.push_decided per language", ev.ResourceID)
		}
	}
	return decided
}

// The rungs a push moved are review decisions, and the audit trail records
// them as one entry per language for the push: who, which language, and how
// many targets moved by which decision. The marker says they arrived by push.
// The per-target record is the decision ledger.
//
// A push states a promotion twice, on the block and in the decision record,
// and the audit trail counts the change rather than the statements of it.
func TestPushReviewGovernance_AuditsAcceptedRungs(t *testing.T) {
	const item = "en.json"
	const locale = "fr"

	cases := []struct {
		name     string
		rung     model.TargetStatus
		state    string
		decision string
	}{
		{"approval", model.TargetStatusEstablished, venue.ReviewStateApproved, "approved"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}}
			bus := &recordingBus{}
			deps.EventBus = bus

			pid := "gov-audit-" + tc.name
			require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: pid, Name: "Audited", DefaultSourceLanguage: "en"}))

			push := governedPush{
				projectID: pid, actor: "u-reviewer", item: item,
				blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", tc.rung)},
				decisions: []venue.UnitDecision{{
					ItemName: item, Unit: "b1", Variant: locale,
					Status: string(tc.rung), ReviewState: tc.state,
					Updated: "2026-09-03T10:00:00Z",
				}},
			}
			require.NoError(t, push.run(t, deps, "job-audit-"+tc.name))

			decided := pushDecided(t, bus)
			require.Len(t, decided, 1, "one entry for the push's rungs in the language")
			ev := decided[0]
			assert.Equal(t, "u-reviewer", ev.Actor)
			assert.Equal(t, pid, ev.ProjectID)
			assert.Equal(t, "locale", ev.ResourceType)
			assert.Equal(t, locale, ev.ResourceID)
			assert.Equal(t, locale, ev.Data["locale"])
			assert.Equal(t, "1", ev.Data["decided"])
			assert.Equal(t, `{"`+tc.decision+`":1}`, ev.Data["decisions"],
				"one rung change, labelled as the review surfaces label the rung")
			assert.Equal(t, "push", ev.Data["via"])
			assert.NotEmpty(t, ev.Data["correlation_id"], "the entry names the push's change log rows")
		})
	}
}

// A push of many approved targets is one audit entry, not one per target.
func TestPushReviewGovernance_AuditsManyRungsAsOneEntry(t *testing.T) {
	const item = "en.json"
	const locale = "fr"
	const n = 300

	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}}
	bus := &recordingBus{}
	deps.EventBus = bus
	pid := "gov-audit-many"
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Audited", DefaultSourceLanguage: "en"}))

	push := governedPush{projectID: pid, actor: "u-reviewer", item: item}
	for i := range n {
		unit := fmt.Sprintf("b%03d", i)
		push.blocks = append(push.blocks, reviewedBlock(unit, "Hello "+unit, locale, "Bonjour "+unit, model.TargetStatusEstablished))
		push.decisions = append(push.decisions, venue.UnitDecision{
			ItemName: item, Unit: unit, Variant: locale,
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Updated: "2026-09-03T10:00:00Z",
		})
	}
	require.NoError(t, push.run(t, deps, "job-audit-many"))

	decided := pushDecided(t, bus)
	require.Len(t, decided, 1, "one audit entry for the whole push")
	assert.Equal(t, strconv.Itoa(n), decided[0].Data["decided"])
	assert.Equal(t, fmt.Sprintf(`{"approved":%d}`, n), decided[0].Data["decisions"])
	for i := range n {
		d, ok := heldDecision(t, deps, pid, fmt.Sprintf("b%03d", i), locale)
		require.True(t, ok, "the ledger holds each target's decision")
		require.Equal(t, venue.ReviewStateApproved, d.ReviewState)
	}
}

// A refused rung is nobody's decision, so it leaves no review entry. The
// workspace policy catching a decider on their own work is a different record,
// and it is filed once for the push with the count.
func TestPushReviewGovernance_AuditsNoRefusedRung(t *testing.T) {
	const item = "en.json"
	const locale = "fr"

	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}, mode: platauth.SoDBlock}
	bus := &recordingBus{}
	deps.EventBus = bus

	pid := "gov-audit-refused"
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Audited", DefaultSourceLanguage: "en"}))
	seedHandWritten(t, deps, pid, item, "u-author", locale, "Bonjour")

	push := governedPush{
		projectID: pid, actor: "u-author", item: item,
		blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
	}
	require.NoError(t, push.run(t, deps, "job-audit-refused"))

	reviews, violations := 0, 0
	for _, ev := range bus.published() {
		switch ev.Type {
		case platev.EventReviewDecided:
			reviews++
		case platev.EventType("sod.violation"):
			violations++
			assert.Equal(t, "u-author", ev.Data["actor"])
			assert.Equal(t, "push", ev.Data["via"])
			assert.Equal(t, "1", ev.Data["targets"])
		}
	}
	assert.Zero(t, reviews, "a refused rung moved nothing, so there is nothing to record as decided")
	assert.Equal(t, 1, violations, "one record for the push, with the count")
}

// An approval of a translation an agent wrote for the pusher, in a team under
// a blocking policy, is the pusher's self-review: it decides nothing, it is
// recorded, and the push files one audit record of it with the count.
func TestPushReviewGovernance_AuditsASelfReviewOfDirectedWork(t *testing.T) {
	const item = "en.json"
	const locale = "fr"

	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}, mode: platauth.SoDBlock}
	bus := &recordingBus{}
	deps.EventBus = bus

	pid := "gov-audit-self-review"
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Audited", DefaultSourceLanguage: "en"}))

	b := reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)
	push := governedPush{
		projectID: pid, actor: "u-director", item: item,
		blocks: []*model.Block{b},
		writes: []venue.EditionWrite{{
			ItemName: item, Unit: convergence.BlockKey(b), Variant: locale,
			Revision: model.EditionRevision(b, model.EditionKey{Locale: locale}),
			Writer:   venue.WriterAgent, Origin: "mcp",
		}},
	}
	require.NoError(t, push.run(t, deps, "job-audit-self-review"))

	selfReviews, violations := 0, 0
	for _, ev := range bus.published() {
		switch ev.Type {
		case platev.EventType("review.self_review"):
			selfReviews++
			assert.Equal(t, "u-director", ev.Data["actor"])
			assert.Equal(t, "push", ev.Data["via"])
			assert.Equal(t, "1", ev.Data["count"])
			assert.Equal(t, "0", ev.Data["decided"])
		case platev.EventType("sod.violation"):
			violations++
		}
	}
	assert.Equal(t, 1, selfReviews, "one record for the push, with the count")
	assert.Zero(t, violations, "a self-review is not a violation")
	_, decided := heldDecision(t, deps, pid, "b1", locale)
	assert.False(t, decided, "a self-review decides nothing")
}

// unreadableProject is the venue's store with a project row it cannot read, as
// a dropped connection leaves it: every other read and write reaches the
// store.
type unreadableProject struct{ *bstore.PostgresStore }

func (unreadableProject) GetProject(context.Context, string) (*store.Project, error) {
	return nil, errors.New("read project: connection reset by peer")
}

// A tool records no verdict. Its push lands the content at translated and
// records no approval, whether or not the deployment can resolve review
// permissions, and even when the member who issued its token may review.
func TestPushReviewGovernance_AToolRecordsNoVerdict(t *testing.T) {
	const item = "en.json"
	const locale = "fr"
	tests := []struct {
		name string
		auth review.Authority
	}{
		{"with a review authority that grants the issuer review", pushAuthority{review: map[string]bool{locale: true}}},
		{"without a review authority", nil},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			deps.ReviewAuthority = tt.auth
			pid := fmt.Sprintf("gov-tool-%d", i)
			require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
			push := governedPush{
				projectID: pid, actor: "u-reviewer", tool: "dogfood-sync", item: item,
				blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{{
					ItemName: item, Unit: "b1", Variant: locale,
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					DecidedBy: "u-reviewer", Updated: "2026-09-03T10:00:00Z",
				}},
			}
			require.NoError(t, push.run(t, deps, fmt.Sprintf("job-tool-%d", i)), "a refused verdict never fails the push")
			assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, locale),
				"the translation lands; the approval does not")
			if d, ok := heldDecision(t, deps, pid, "b1", locale); ok {
				assert.NotEqual(t, venue.ReviewStateApproved, d.ReviewState, "no approval is recorded for a tool")
			}
		})
	}
}
