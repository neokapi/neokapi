package jobs

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// movedProject is a project whose pushes declare their whole tree. en.json has
// "hello" with an approved French translation, and "bye" with one nobody has
// reviewed.
type movedProject struct {
	deps *WorkerDeps
	jobs int
}

const (
	movedPID  = "moved-project"
	beforeMov = "en.json"
	afterMov  = "moved.json"
)

// treePush is one push of a declared tree. files is what the checkout holds,
// and send names the files whose blocks travel with the push.
type treePush struct {
	actor     string
	mayReview bool
	mode      platauth.SoDMode
	files     map[string][]*model.Block
	send      []string
	decisions []venue.UnitDecision
	writes    []venue.EditionWrite
}

func (p *movedProject) push(t *testing.T, tp treePush) venue.PushGovernance {
	t.Helper()
	p.deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": tp.mayReview}, mode: tp.mode}
	held := map[string][]*pb.SyncBlock{}
	for path, blocks := range tp.files {
		for _, b := range blocks {
			held[path] = append(held[path], venue.BlockToProto(b, path))
		}
	}
	var sent []*pb.SyncBlock
	for _, path := range tp.send {
		sent = append(sent, held[path]...)
	}
	manifest := declaring([]string{"**"}, treeOf(held))
	manifest["actor_id"], manifest["actor_review"] = tp.actor, PushReviewReach{Review: true}
	manifest["decisions"], manifest["writes"] = tp.decisions, tp.writes
	p.jobs++
	job := uploadPush(t, p.deps, "job-"+strconv.Itoa(p.jobs), movedPID, sent, manifest)
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), p.deps, job.ID))
	return jobGovernance(t, p.deps, job.PushID)
}

func hello(text string, status model.TargetStatus) *model.Block {
	return reviewedBlock("hello", "Hello", "fr", text, status)
}

func bye() *model.Block {
	return reviewedBlock("bye", "Bye", "fr", "Au revoir", model.TargetStatusTranslated)
}

// helloRecord is the decision record of a translation of "hello".
func helloRecord(item, text string, status model.TargetStatus, at string) venue.UnitDecision {
	d := venue.UnitDecision{ItemName: item, Unit: "hello", Variant: "fr", Status: string(status),
		Revision: frRevision(text), Basis: srcRevision("Hello"), Updated: at}
	if status == model.TargetStatusEstablished {
		d.ReviewState, d.DecidedBy = venue.ReviewStateApproved, "u-reviewer"
	}
	return d
}

const (
	approvedAt = "2026-12-01T10:00:00Z"
	laterAt    = "2026-12-02T10:00:00Z"
)

func newMovedProject(t *testing.T) *movedProject {
	t.Helper()
	p := &movedProject{deps: newTestWorkerDeps(t)}
	require.NoError(t, p.deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: movedPID, Name: "Moved", DefaultSourceLanguage: "en"}))
	p.push(t, treePush{
		actor: "u-reviewer", mayReview: true, send: []string{beforeMov},
		files:     map[string][]*model.Block{beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()}},
		decisions: []venue.UnitDecision{helloRecord(beforeMov, "Bonjour", model.TargetStatusEstablished, approvedAt)},
	})
	require.Equal(t, model.TargetStatusEstablished, p.status(t, beforeMov, "hello"))
	return p
}

// status is the status the venue holds for the French translation of a unit.
func (p *movedProject) status(t *testing.T, item, unit string) model.TargetStatus {
	t.Helper()
	rows, err := p.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: movedPID, Stream: "main", ItemName: item})
	require.NoError(t, err)
	for _, r := range rows {
		if r.SourceID == unit {
			target, _ := r.Block.Edition(model.Variant("fr"))
			return model.TargetStatus(target.Status)
		}
	}
	return ""
}

// recorded is the status the ledger holds for "hello" of item.
func (p *movedProject) recorded(t *testing.T, item string) model.TargetStatus {
	t.Helper()
	held, err := p.deps.ContentStore.(store.DecisionStore).ListUnitDecisions(t.Context(), movedPID, "main")
	require.NoError(t, err)
	for _, d := range held {
		if d.ItemName == item && d.Unit == "hello" && d.Variant == "fr" {
			return model.TargetStatus(d.Status)
		}
	}
	return ""
}

func requireOneRefusal(t *testing.T, report venue.PushGovernance, kind string) {
	t.Helper()
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, kind, report.Refusals[0].Kind)
}

// A push that moves a file and changes an approved translation in it is judged
// against the approval the file moves with.
func TestAMovedFileIsJudgedByTheApprovalsItMovesWith(t *testing.T) {
	for name, tc := range map[string]struct {
		hello     *model.Block
		send      bool
		decisions []venue.UnitDecision
		kind      string
		refused   model.TargetStatus
		accepted  model.TargetStatus
	}{
		"a lower translation": {
			hello: hello("Bonjour", model.TargetStatusTranslated), send: true,
			kind: venue.VerdictDemotion, refused: model.TargetStatusEstablished, accepted: model.TargetStatusTranslated,
		},
		"a lower decision record": {
			hello:     hello("Bonjour", model.TargetStatusTranslated),
			decisions: []venue.UnitDecision{helloRecord(afterMov, "Bonjour", model.TargetStatusTranslated, laterAt)},
			kind:      venue.VerdictDemotion, refused: model.TargetStatusEstablished, accepted: model.TargetStatusTranslated,
		},
		"a lower translation and its record": {
			hello: hello("Bonjour", model.TargetStatusTranslated), send: true,
			decisions: []venue.UnitDecision{helloRecord(afterMov, "Bonjour", model.TargetStatusTranslated, laterAt)},
			kind:      venue.VerdictDemotion, refused: model.TargetStatusEstablished, accepted: model.TargetStatusTranslated,
		},
		"new wording sent as approved": {
			hello: hello("Salut", model.TargetStatusEstablished), send: true,
			kind: venue.VerdictApproval, refused: model.TargetStatusTranslated, accepted: model.TargetStatusEstablished,
		},
	} {
		for _, mayReview := range []bool{false, true} {
			t.Run(name+", may review "+strconv.FormatBool(mayReview), func(t *testing.T) {
				p := newMovedProject(t)
				tp := treePush{actor: "u-pusher", mayReview: mayReview, decisions: tc.decisions,
					files: map[string][]*model.Block{afterMov: {tc.hello, bye()}}}
				if tc.send {
					tp.send = []string{afterMov}
				}
				report := p.push(t, tp)
				if mayReview {
					assert.Empty(t, report.Refusals)
					assert.Equal(t, tc.accepted, p.status(t, afterMov, "hello"))
					return
				}
				requireOneRefusal(t, report, tc.kind)
				assert.Equal(t, 1, report.Refusals[0].Count)
				assert.Equal(t, tc.refused, p.status(t, afterMov, "hello"))
				if tc.kind == venue.VerdictDemotion {
					assert.Equal(t, model.TargetStatusEstablished, p.recorded(t, afterMov))
				}
			})
		}
	}
}

// A decision record alone withdraws an approval whose block the venue no
// longer holds only with review permission.
func TestAWithdrawalOnAUnitWithoutABlockNeedsReviewPermission(t *testing.T) {
	other := []*model.Block{reviewedBlock("x", "Other", "fr", "Autre", model.TargetStatusTranslated)}
	for name, files := range map[string]map[string][]*model.Block{
		"its paragraph was removed": {beforeMov: {bye()}, "other.json": other},
		"its file was deleted":      {"other.json": other},
	} {
		for _, mayReview := range []bool{false, true} {
			t.Run(name+", may review "+strconv.FormatBool(mayReview), func(t *testing.T) {
				p := newMovedProject(t)
				p.push(t, treePush{actor: "u-pusher", files: files, send: []string{"other.json"}})
				require.Empty(t, p.status(t, beforeMov, "hello"))
				require.Equal(t, model.TargetStatusEstablished, p.recorded(t, beforeMov))

				report := p.push(t, treePush{actor: "u-pusher", mayReview: mayReview, files: files,
					decisions: []venue.UnitDecision{helloRecord(beforeMov, "Bonjour", model.TargetStatusTranslated, laterAt)}})
				if mayReview {
					assert.Empty(t, report.Refusals)
					assert.Equal(t, model.TargetStatusTranslated, p.recorded(t, beforeMov))
					return
				}
				requireOneRefusal(t, report, venue.VerdictDemotion)
				assert.Equal(t, model.TargetStatusEstablished, p.recorded(t, beforeMov))
			})
		}
	}
}

// A plain move by someone who may not review keeps the approvals and has
// nothing to refuse, whether or not the push sends the content again.
func TestAPlainMoveKeepsItsApprovals(t *testing.T) {
	for _, send := range [][]string{nil, {afterMov}} {
		p := newMovedProject(t)
		report := p.push(t, treePush{actor: "u-pusher", send: send,
			files:     map[string][]*model.Block{afterMov: {hello("Bonjour", model.TargetStatusEstablished), bye()}},
			decisions: []venue.UnitDecision{helloRecord(afterMov, "Bonjour", model.TargetStatusEstablished, approvedAt)}})
		assert.True(t, report.Empty(), "%+v", report)
		assert.Equal(t, model.TargetStatusEstablished, p.status(t, afterMov, "hello"))
		assert.Equal(t, model.TargetStatusEstablished, p.recorded(t, afterMov))
		assert.Empty(t, p.status(t, beforeMov, "hello"))
	}
}

// evening is the second file's paragraph, under the key the first one's has.
func evening(status model.TargetStatus) *model.Block {
	return reviewedBlock("hello", "Good evening", "fr", "Bonsoir", status)
}

func eveningRecord(item string) venue.UnitDecision {
	d := helloRecord(item, "Bonsoir", model.TargetStatusEstablished, laterAt)
	d.Basis = srcRevision("Good evening")
	return d
}

// swapped is a checkout in which en.json and b.json changed places, each
// translation sent as approved.
func swapped(actor string) treePush {
	return treePush{actor: actor, send: []string{beforeMov, "b.json"},
		files: map[string][]*model.Block{
			beforeMov: {evening(model.TargetStatusEstablished)},
			"b.json":  {hello("Bonjour", model.TargetStatusEstablished), bye()},
		},
		decisions: []venue.UnitDecision{eveningRecord(beforeMov), helloRecord("b.json", "Bonjour", model.TargetStatusEstablished, laterAt)}}
}

// Two files that swap paths are two edited files, each judged at its path. An
// approval does not cross to the other file without review permission.
func TestFilesThatSwapPathsAreJudgedAtTheirPaths(t *testing.T) {
	for _, mayReview := range []bool{false, true} {
		p := newMovedProject(t)
		p.push(t, treePush{actor: "u-pusher", send: []string{"b.json"}, files: map[string][]*model.Block{
			beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
			"b.json":  {evening(model.TargetStatusTranslated)},
		}})
		swap := swapped("u-pusher")
		swap.mayReview = mayReview
		report := p.push(t, swap)
		want := model.TargetStatusEstablished
		if mayReview {
			assert.Empty(t, report.Refusals)
		} else {
			want = model.TargetStatusTranslated
			requireOneRefusal(t, report, venue.VerdictApproval)
		}
		assert.Equal(t, want, p.status(t, beforeMov, "hello"))
		assert.Equal(t, want, p.status(t, "b.json", "hello"))
	}
}

// The writer of a translation cannot approve it by swapping its file with
// another one, whoever wrote the other one's.
func TestASwapDoesNotLetAWriterApproveTheirOwnWork(t *testing.T) {
	write := func(item, text, source string) venue.EditionWrite {
		return venue.EditionWrite{ItemName: item, Unit: "hello", Variant: "fr", Revision: frRevision(text),
			Basis: srcRevision(source), Writer: venue.WriterPerson, Origin: "apply"}
	}
	p := newMovedProject(t)
	held := map[string][]*model.Block{
		beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
		"b.json":  {evening(model.TargetStatusTranslated)},
	}
	p.push(t, treePush{actor: "u-writer", mayReview: true, mode: platauth.SoDBlock, send: []string{"b.json"},
		files: held, writes: []venue.EditionWrite{write("b.json", "Bonsoir", "Good evening")}})

	swap := swapped("u-writer")
	swap.mayReview, swap.mode = true, platauth.SoDBlock
	swap.writes = []venue.EditionWrite{write(beforeMov, "Bonsoir", "Good evening")}
	p.push(t, swap)
	assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))
}

// Who wrote a translation by hand moves with its file, so a policy that
// refuses approving one's own work holds across the move. The colleague pushed
// the translation first, so the block history names them, and the record of the
// write is what names the writer.
func TestAMoveKeepsWhoWroteATranslation(t *testing.T) {
	const writer, colleague = "u-writer", "u-colleague"
	written := func(item string) []venue.EditionWrite {
		return []venue.EditionWrite{{ItemName: item, Unit: "hello", Variant: "fr", Revision: frRevision("Salut"),
			Basis: srcRevision("Hello"), Writer: venue.WriterPerson, Origin: "apply"}}
	}
	holding := func(path string, status model.TargetStatus) map[string][]*model.Block {
		return map[string][]*model.Block{path: {hello("Salut", status), bye()}}
	}
	for name, tc := range map[string]struct {
		// mover moves the file in a push before the approval, or nobody does
		// and the approval's push moves it.
		mover, approver string
		// resent says every push carries the record of the write again, as a
		// checkout that holds it does.
		resent  bool
		refused bool
	}{
		"the writer approves in the push that moves it":                     {approver: writer, refused: true},
		"the writer approves after moving it":                               {mover: writer, approver: writer, refused: true},
		"the writer approves after a colleague moved it":                    {mover: colleague, approver: writer, refused: true},
		"the writer approves after a colleague moved it, the record resent": {mover: colleague, approver: writer, resent: true, refused: true},
		"a colleague approves in the push that moves it":                    {approver: colleague},
		"a colleague approves after the writer moved it":                    {mover: writer, approver: colleague},
		"a colleague approves in the push that moves it, the record resent": {approver: colleague, resent: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMovedProject(t)
			push := func(actor, path string, status model.TargetStatus, tp treePush) venue.PushGovernance {
				tp.actor, tp.mayReview, tp.mode, tp.files = actor, true, platauth.SoDBlock, holding(path, status)
				if tc.resent && tp.writes == nil {
					tp.writes = written(path)
				}
				return p.push(t, tp)
			}
			push(colleague, beforeMov, model.TargetStatusTranslated, treePush{send: []string{beforeMov}, writes: []venue.EditionWrite{}})
			push(writer, beforeMov, model.TargetStatusTranslated, treePush{writes: written(beforeMov)})
			require.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))
			if tc.mover != "" {
				push(tc.mover, afterMov, model.TargetStatusTranslated, treePush{})
			}
			report := push(tc.approver, afterMov, model.TargetStatusEstablished, treePush{
				decisions: []venue.UnitDecision{helloRecord(afterMov, "Salut", model.TargetStatusEstablished, laterAt)}})
			if !tc.refused {
				assert.Empty(t, report.Refusals)
				assert.Equal(t, model.TargetStatusEstablished, p.status(t, afterMov, "hello"))
				return
			}
			requireOneRefusal(t, report, venue.VerdictApproval)
			assert.Equal(t, model.TargetStatusTranslated, p.status(t, afterMov, "hello"))
		})
	}
}

// A moving file's records are read at the path it moves from, and the records
// at a path another file moves from go with that file.
func TestAfterMovesFilesEachRecordAtItsNewPath(t *testing.T) {
	type record struct{ at, of string }
	records := []record{{"b", "second"}, {"a", "first"}, {"c", "left behind"}, {"d", "untouched"}}
	var got []record
	for path, r := range afterMoves(records, func(r record) string { return r.at }, map[string]string{"b": "a", "c": "b"}) {
		got = append(got, record{path, r.of})
	}
	assert.Equal(t, []record{{"c", "second"}, {"b", "first"}, {"c", "left behind"}, {"d", "untouched"}}, got)
}

// unreadableBlocks is a content store whose block reads fail.
type unreadableBlocks struct{ store.ContentStore }

func (unreadableBlocks) GetBlocks(context.Context, store.BlockQuery) ([]*venue.StoredBlock, error) {
	return nil, errors.New("connection reset")
}

// A push whose prior content cannot be read is an error. Reading nothing would
// let a withdrawal through as content nobody had approved.
func TestAReadThatFailsFailsThePush(t *testing.T) {
	p := newMovedProject(t)
	deps := *p.deps
	deps.ContentStore = unreadableBlocks{deps.ContentStore}
	lower := hello("Bonjour", model.TargetStatusTranslated)
	for name, staged := range map[string][]stagedGroup{
		"of a file":    {{ItemName: beforeMov, Blocks: []*model.Block{lower}}},
		"of loose ids": {{Blocks: []*model.Block{lower}}},
	} {
		_, err := newPushGovernor(t.Context(), &deps, movedPID, "main", "", "en", "u-pusher", &PushReviewReach{}, staged, nil, nil, nil)
		require.ErrorContains(t, err, "connection reset", name)
	}
}

// The recorded author of a translation answers for the wording they wrote and
// for no other. A push that changes a colleague's wording and approves it is
// approving the pusher's own work, whether or not it says who wrote it.
func TestARecordedAuthorAnswersOnlyForTheirOwnWording(t *testing.T) {
	const pusher, colleague = "u-pusher", "u-colleague"
	for name, tc := range map[string]struct {
		author, text string
		refused      bool
	}{
		"a colleague's wording, changed":     {colleague, "Coucou", true},
		"a colleague's wording, as written":  {colleague, "Salut", false},
		"the pusher's own wording, as is":    {pusher, "Salut", true},
		"the pusher's own wording, replaced": {pusher, "Coucou", true},
	} {
		for _, path := range []string{beforeMov, afterMov} {
			for _, recordOnly := range []bool{false, true} {
				t.Run(name+", at "+path+", record only "+strconv.FormatBool(recordOnly), func(t *testing.T) {
					p := newMovedProject(t)
					p.push(t, treePush{actor: tc.author, mayReview: true, mode: platauth.SoDBlock, send: []string{beforeMov},
						files: map[string][]*model.Block{beforeMov: {hello("Salut", model.TargetStatusTranslated), bye()}},
						writes: []venue.EditionWrite{{ItemName: beforeMov, Unit: "hello", Variant: "fr", Revision: frRevision("Salut"),
							Basis: srcRevision("Hello"), Writer: venue.WriterPerson, Origin: "apply"}}})

					tp := treePush{actor: pusher, mayReview: true, mode: platauth.SoDBlock,
						files:     map[string][]*model.Block{path: {hello(tc.text, model.TargetStatusEstablished), bye()}},
						decisions: []venue.UnitDecision{helloRecord(path, tc.text, model.TargetStatusEstablished, laterAt)}}
					if !recordOnly {
						tp.send = []string{path}
					}
					report := p.push(t, tp)
					if tc.refused {
						requireOneRefusal(t, report, venue.VerdictApproval)
						assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
						assert.Equal(t, model.TargetStatusTranslated, p.status(t, path, "hello"))
						d, _ := heldDecision(t, p.deps, movedPID, "hello", "fr")
						assert.NotEqual(t, frRevision(tc.text), d.Revision, "the ledger keeps the approval of the earlier wording")
						return
					}
					assert.Empty(t, report.Refusals)
					assert.Equal(t, model.TargetStatusEstablished, p.status(t, path, "hello"))
				})
			}
		}
	}
}

// An approval recorded after a push was judged and before it applies is
// judged too: the push is judged again, and a record that lowers the approval
// needs review permission.
func TestAnApprovalRecordedWhileAPushIsJudgedHolds(t *testing.T) {
	german := venue.UnitDecision{ItemName: beforeMov, Unit: "bye", Variant: "de",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Revision: "r1:other", Basis: srcRevision("Bye"), Updated: laterAt}
	for name, also := range map[string][]venue.UnitDecision{
		"no gate was open":                       nil,
		"the gate was open for another language": {german},
	} {
		for _, path := range []string{beforeMov, afterMov} {
			for _, mayReview := range []bool{false, true} {
				t.Run(name+", at "+path+", may review "+strconv.FormatBool(mayReview), func(t *testing.T) {
					p := &movedProject{deps: newTestWorkerDeps(t)}
					require.NoError(t, p.deps.ContentStore.CreateProject(t.Context(),
						&store.Project{ID: movedPID, Name: "Moved", DefaultSourceLanguage: "en"}))
					files := func(path string) map[string][]*model.Block {
						return map[string][]*model.Block{path: {hello("Bonjour", model.TargetStatusTranslated), bye()}}
					}
					p.push(t, treePush{actor: "u-pusher", files: files(beforeMov), send: []string{beforeMov}})

					transitions := 0
					p.deps.PushTransition = func(ctx context.Context, fn func(PushStores) error) error {
						if transitions++; transitions == 1 {
							_, err := p.deps.ContentStore.(store.DecisionStore).UpsertUnitDecisions(ctx, movedPID, "main",
								[]venue.UnitDecision{helloRecord(beforeMov, "Bonjour", model.TargetStatusEstablished, approvedAt)})
							require.NoError(t, err)
						}
						return p.deps.ContentStore.(store.PushApplyStore).ApplyPush(ctx, func(tx store.PushApplier) error {
							return fn(PushStores{Content: tx})
						})
					}
					report := p.push(t, treePush{actor: "u-pusher", mayReview: mayReview, files: files(path),
						decisions: append([]venue.UnitDecision{helloRecord(path, "Bonjour", model.TargetStatusTranslated, laterAt)}, also...)})

					want := model.TargetStatusTranslated
					if !mayReview {
						want = model.TargetStatusEstablished
						kinds := map[string]int{}
						for _, r := range report.Refusals {
							kinds[r.Kind+" "+r.Locale] = r.Count
						}
						assert.Equal(t, 1, kinds[venue.VerdictDemotion+" fr"], "%+v", report.Refusals)
					}
					assert.Equal(t, want, p.recorded(t, path))
					assert.Equal(t, want, p.status(t, path, "hello"))
					if also == nil {
						assert.Equal(t, 2, transitions, "the push is judged again once")
					}
				})
			}
		}
	}
}

// A push whose decisions move at every judgement fails and changes nothing.
func TestAPushStopsWhenTheDecisionsKeepMoving(t *testing.T) {
	// A gate that never opened has no answer for a withdrawal of an approval
	// the ledger holds by the time the transaction reads it.
	held := helloRecord(beforeMov, "Bonjour", model.TargetStatusEstablished, approvedAt)
	lower := helloRecord(beforeMov, "Bonjour", model.TargetStatusTranslated, laterAt)
	g := &pushGovernor{}
	g.clearRows()
	g.ledger = map[unitVariantRef]venue.UnitDecision{{item: held.ItemName, unit: held.Unit, variant: held.Variant}: held}
	require.ErrorIs(t, g.prepared(nil, []venue.UnitDecision{lower}, nil), errJudgeAgain)
	g.ledger = map[unitVariantRef]venue.UnitDecision{}
	require.NoError(t, g.prepared(nil, []venue.UnitDecision{lower}, nil))

	p := newMovedProject(t)
	transitions := 0
	p.deps.PushTransition = func(context.Context, func(PushStores) error) error {
		transitions++
		return errJudgeAgain
	}
	p.deps.ReviewAuthority = pushAuthority{}
	tree := map[string][]*pb.SyncBlock{beforeMov: {venue.BlockToProto(bye(), beforeMov)}}
	job := uploadPush(t, p.deps, "job-moving", movedPID, nil, declaring([]string{"**"}, treeOf(tree)))
	require.ErrorIs(t, ProcessSyncPushJobForTest(t.Context(), p.deps, job.ID), errJudgeAgain)
	assert.Equal(t, pushJudgements, transitions)
	assert.Equal(t, model.TargetStatusEstablished, p.status(t, beforeMov, "hello"))
}

// Three files that each take the next one's path are edits at the paths they
// keep, not a chain of moves, so no rename meets a path that still has content
// and nobody's record moves to another file's text.
func TestAChainOfPathsIsJudgedAtEachPath(t *testing.T) {
	const writer = "u-writer"
	p := newMovedProject(t)
	block := func(text, french string, status model.TargetStatus) *model.Block {
		return reviewedBlock("hello", text, "fr", french, status)
	}
	texts := [][2]string{{"First", "Premier"}, {"Second", "Deuxieme"}, {"Third", "Troisieme"}}
	paths := []string{"a.json", "b.json", "c.json", "d.json"}
	var writes []venue.EditionWrite
	before, after := map[string][]*model.Block{}, map[string][]*model.Block{}
	var approvals []venue.UnitDecision
	for i, text := range texts {
		before[paths[i]] = []*model.Block{block(text[0], text[1], model.TargetStatusTranslated)}
		after[paths[i+1]] = []*model.Block{block(text[0], text[1], model.TargetStatusEstablished)}
		writes = append(writes, venue.EditionWrite{ItemName: paths[i], Unit: "hello", Variant: "fr", Revision: frRevision(text[1]),
			Basis: srcRevision(text[0]), Writer: venue.WriterPerson, Origin: "apply"})
		d := helloRecord(paths[i+1], text[1], model.TargetStatusEstablished, laterAt)
		d.Basis = srcRevision(text[0])
		approvals = append(approvals, d)
	}
	p.push(t, treePush{actor: writer, mayReview: true, mode: platauth.SoDBlock, send: paths[:3], files: before, writes: writes})
	report := p.push(t, treePush{actor: writer, mayReview: true, mode: platauth.SoDBlock, send: paths[1:], files: after, decisions: approvals})
	requireOneRefusal(t, report, venue.VerdictApproval)
	for _, path := range paths[1:] {
		assert.Equal(t, model.TargetStatusTranslated, p.status(t, path, "hello"), path)
	}
}

// A push that names one translation twice is judged by the record it writes.
// The author of one wording never answers for another, in either order.
func TestTwoRecordsOfOneTranslationAreJudgedByTheOneThatStands(t *testing.T) {
	const pusher, colleague = "u-pusher", "u-colleague"
	write := func(text string) []venue.EditionWrite {
		return []venue.EditionWrite{{ItemName: beforeMov, Unit: "hello", Variant: "fr", Revision: frRevision(text),
			Basis: srcRevision("Hello"), Writer: venue.WriterPerson, Origin: "apply"}}
	}
	earlier, later := "2026-12-02T10:00:00Z", "2026-12-02T11:00:00Z"
	// The venue holds the pusher's "Salut". The record of who wrote by hand
	// names the colleague, for "Coucou".
	for name, tc := range map[string]struct {
		texts, at [2]string
		written   string
	}{
		"the colleague's wording first":                      {[2]string{"Coucou", "Salut"}, [2]string{laterAt, laterAt}, "Salut"},
		"the colleague's wording last":                       {[2]string{"Salut", "Coucou"}, [2]string{laterAt, laterAt}, "Coucou"},
		"the colleague's wording first, with a later time":   {[2]string{"Coucou", "Salut"}, [2]string{later, earlier}, "Coucou"},
		"the colleague's wording last, with an earlier time": {[2]string{"Salut", "Coucou"}, [2]string{later, earlier}, "Salut"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMovedProject(t)
			files := map[string][]*model.Block{beforeMov: {hello("Salut", model.TargetStatusTranslated), bye()}}
			p.push(t, treePush{actor: pusher, mayReview: true, mode: platauth.SoDBlock, send: []string{beforeMov}, files: files, writes: write("Salut")})
			p.push(t, treePush{actor: colleague, mayReview: true, mode: platauth.SoDBlock, files: files, writes: write("Coucou")})

			report := p.push(t, treePush{actor: pusher, mayReview: true, mode: platauth.SoDBlock, files: files,
				decisions: []venue.UnitDecision{
					helloRecord(beforeMov, tc.texts[0], model.TargetStatusEstablished, tc.at[0]),
					helloRecord(beforeMov, tc.texts[1], model.TargetStatusEstablished, tc.at[1]),
				}})
			assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"), "the pusher's own wording is not approved")
			d, _ := heldDecision(t, p.deps, movedPID, "hello", "fr")
			if tc.written == "Salut" {
				requireOneRefusal(t, report, venue.VerdictApproval)
				assert.Equal(t, 1, report.Refusals[0].Count)
				assert.NotEqual(t, frRevision("Salut"), d.Revision)
				return
			}
			assert.Empty(t, report.Refusals, "the colleague's wording is not the pusher's work")
			assert.Equal(t, frRevision("Coucou"), d.Revision)
		})
	}
}

// A translation approved after a push was judged and before it applies is
// judged too, for a push that carries no decision record: the push is judged
// again by the rows its transaction reads, and lowering the approval needs
// review permission.
func TestATranslationApprovedWhileAPushIsJudgedHolds(t *testing.T) {
	for _, mayReview := range []bool{false, true} {
		t.Run("may review "+strconv.FormatBool(mayReview), func(t *testing.T) {
			p := &movedProject{deps: newTestWorkerDeps(t)}
			require.NoError(t, p.deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: movedPID, Name: "Moved", DefaultSourceLanguage: "en"}))
			files := map[string][]*model.Block{beforeMov: {hello("Bonjour", model.TargetStatusTranslated), bye()}}
			p.push(t, treePush{actor: "u-pusher", files: files, send: []string{beforeMov}})

			transitions := 0
			p.deps.PushTransition = func(ctx context.Context, fn func(PushStores) error) error {
				if transitions++; transitions == 1 {
					approveHello(t, p.deps)
				}
				return p.deps.ContentStore.(store.PushApplyStore).ApplyPush(ctx, func(tx store.PushApplier) error {
					return fn(PushStores{Content: tx})
				})
			}
			// The checkout still holds the translation as it was pushed, and
			// sends it again with the other file's change.
			files = map[string][]*model.Block{beforeMov: {hello("Bonjour", model.TargetStatusTranslated),
				reviewedBlock("bye", "Bye", "fr", "Salut", model.TargetStatusTranslated)}}
			report := p.push(t, treePush{actor: "u-pusher", mayReview: mayReview, files: files, send: []string{beforeMov}})

			assert.Equal(t, 2, transitions, "the push is judged again once")
			if mayReview {
				assert.Empty(t, report.Refusals)
				assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))
				return
			}
			requireOneRefusal(t, report, venue.VerdictDemotion)
			assert.Equal(t, model.TargetStatusEstablished, p.status(t, beforeMov, "hello"))
		})
	}
}

// approveHello raises the French translation of "hello" to established, as a
// reviewer's save in the editor does.
func approveHello(t *testing.T, deps *WorkerDeps) {
	t.Helper()
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: movedPID, Stream: "main", ItemName: beforeMov})
	require.NoError(t, err)
	for _, r := range rows {
		if r.SourceID != "hello" {
			continue
		}
		_, err := deps.ContentStore.UpdateBlock(t.Context(), movedPID, "main", r.Block.ID, func(cur *venue.StoredBlock) error {
			target, _ := cur.Block.Edition(model.Variant("fr"))
			target.Status = model.Status(model.TargetStatusEstablished)
			cur.Block.SetEdition(model.Variant("fr"), target)
			return nil
		})
		require.NoError(t, err)
		return
	}
	t.Fatal("no row for hello")
}

// A refused approval that a push states on the block and in its decision record
// is one refusal: the report counts it once and names its unit once.
func TestARefusedApprovalOnTheBlockAndInTheRecordCountsOnce(t *testing.T) {
	const pusher = "u-pusher"
	p := newMovedProject(t)
	p.push(t, treePush{actor: pusher, mayReview: true, mode: platauth.SoDBlock, send: []string{beforeMov},
		files: map[string][]*model.Block{beforeMov: {hello("Salut", model.TargetStatusTranslated), bye()}},
		writes: []venue.EditionWrite{{ItemName: beforeMov, Unit: "hello", Variant: "fr", Revision: frRevision("Salut"),
			Basis: srcRevision("Hello"), Writer: venue.WriterPerson, Origin: "apply"}}})

	report := p.push(t, treePush{actor: pusher, mayReview: true, mode: platauth.SoDBlock, send: []string{beforeMov},
		files:     map[string][]*model.Block{beforeMov: {hello("Salut", model.TargetStatusEstablished), bye()}},
		decisions: []venue.UnitDecision{helloRecord(beforeMov, "Salut", model.TargetStatusEstablished, laterAt)}})

	requireOneRefusal(t, report, venue.VerdictApproval)
	assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
	assert.Equal(t, 1, report.Refusals[0].Count)
	require.Len(t, report.Units, 1)
	assert.Equal(t, "hello", report.Units[0].Unit)
	assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))
}
