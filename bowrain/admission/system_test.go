package admission_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// memLog is a log in memory that contextop records into, for building the
// operations a test admits.
type memLog struct{ ops []workspace.Op }

func (l *memLog) Record(_ context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		after := ""
		if n := len(l.ops); n > 0 {
			after = l.ops[n-1].ID
		}
		at = at.Add(1e9)
		op.ID = workspace.NewOpID(at, after)
		op.At = at
		op.Seq = int64(len(l.ops) + 1)
		l.ops = append(l.ops, op)
		out[i] = op
	}
	return out, nil
}

func (l *memLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	out := []workspace.Op{}
	for _, op := range l.ops {
		if op.Seq <= q.After || (q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) {
			continue
		}
		out = append(out, op)
	}
	return out, nil
}

// settleable records a suggestion and the merge that preferred it, which
// settling establishes, and returns the log and the settling.
func settleable(t *testing.T) (log *memLog, evidence []workspace.Op, settling workspace.Op) {
	t.Helper()
	log = &memLog{}
	ctx := t.Context()
	ledger := contextop.NewLedger(log, contextop.PersonDecides)
	observed, err := ledger.Append(ctx, contextop.Record{
		Project: key, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: "ada"}, Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "utilise", Replacement: "use"}},
	})
	require.NoError(t, err)
	_, err = ledger.Append(ctx, contextop.Record{
		Project: key, Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "settle-merged"}, Kind: contextop.KindSignal,
		Target: observed.ID, Signal: &contextop.Signal{Source: contextop.SignalMerge, Commit: "abc1234def", PR: 7, Preferred: 1},
	})
	require.NoError(t, err)
	evidence = append([]workspace.Op(nil), log.ops...)
	settled, err := ledger.Settle(ctx, contextop.Filter{})
	require.NoError(t, err)
	require.Len(t, settled, 1)
	return log, evidence, log.ops[len(log.ops)-1]
}

// The server writes on its own account only the closed set of system writes.
// Through admission that is a settling that follows from the log: it is
// admitted under the server's mark. Anything else the system principal
// appends is refused and nothing is written: a store write, a settling the
// log does not support, and a push.
func TestAdmit_TheSystemWritesOnlyASettlingThatFollowsFromTheLog(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			_, evidence, settling := settleable(t)
			_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: evidence})
			require.NoError(t, err)
			system := principal.SystemOf(proj.ID)
			before, err := s.ListContextObjects(t.Context(), proj.ID, workspace.RemoteLogDir)
			require.NoError(t, err)

			forged := settling
			forged.Payload = []byte(strings.Replace(string(settling.Payload), `"settle"`, `"someone"`, 1))
			for why, tc := range map[string]admission.Batch{
				"a store write":                        {Ops: []workspace.Op{termsOp(t, "c1")}},
				"a settling by another actor":          {Ops: []workspace.Op{forged}},
				"a settling of evidence the log lacks": {Ops: []workspace.Op{settlingOfNothing(t)}},
				"a push":                               {Ops: []workspace.Op{settling}, Pushed: true},
			} {
				t.Run(why, func(t *testing.T) {
					_, err := admit(t, s, system, proj, tc)
					require.ErrorIs(t, err, contextop.ErrRefused)
					names, err := s.ListContextObjects(t.Context(), proj.ID, workspace.RemoteLogDir)
					require.NoError(t, err)
					assert.Equal(t, before, names, "a refused system write stores nothing")
				})
			}

			judged, err := admit(t, s, system, proj, admission.Batch{Ops: []workspace.Op{settling}, Answer: true})
			require.NoError(t, err)
			got, _ := judged.Outcome(settling.ID)
			assert.Equal(t, contextop.Admitted, got)
			entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
			require.NoError(t, err)
			found := false
			for _, e := range entries {
				if e.Op.ID == settling.ID {
					found = true
					assert.Equal(t, platstore.ServerPusher(), e.PushedBy, "a settling carries the server's mark")
					assert.True(t, admission.SystemWrite(e), "a settling is a system write")
				}
			}
			assert.True(t, found)
			judgedIDs, err := admission.ReadJudged(t.Context(), s, proj.ID)
			require.NoError(t, err)
			assert.True(t, judgedIDs[settling.ID], "the settling is judged like every governed operation")
		})
	}
}

// settlingOfNothing is a settling over a log that holds a suggestion and its
// evidence the project's log does not.
func settlingOfNothing(t *testing.T) workspace.Op {
	t.Helper()
	_, _, settling := settleable(t)
	return settling
}

// The server's mark grants only the closed set of system writes: a verdict
// that names what it judged, a project's first operation and a settling. No
// other operation under the mark, and no operation under the server's writer
// without the mark, is a system write.
func TestSystemWrite_IsTheClosedSet(t *testing.T) {
	seg := func(writer string) string { return workspace.SegmentName(writer, "000000000000000000000001") }
	verdict, err := workspace.GateVerdict(key, at, []string{"000000000000000000000002"})
	require.NoError(t, err)
	empty := workspace.Op{Kind: workspace.OpGateVerdict, Payload: []byte(`{}`)}
	for _, tc := range []struct {
		name string
		e    admission.Entry
		want bool
	}{
		{"a verdict under the mark", admission.Entry{Op: verdict, Writer: admission.Writer, Segment: seg(admission.Writer), PushedBy: platstore.ServerPusher()}, true},
		{"a verdict naming nothing", admission.Entry{Op: empty, Writer: admission.Writer, PushedBy: platstore.ServerPusher()}, false},
		{"a project's first operation", admission.Entry{Op: workspace.Op{Kind: workspace.OpCreateProject}, Writer: admission.Writer, PushedBy: platstore.ServerPusher()}, true},
		{"a settling", admission.Entry{Op: workspace.Op{Kind: "context.establish"}, Writer: admission.Writer, PushedBy: platstore.ServerPusher()}, true},
		{"a terms write under the mark", admission.Entry{Op: workspace.Op{Kind: "terms.write"}, Writer: admission.Writer, PushedBy: platstore.ServerPusher()}, false},
		{"a scan filing under the mark", admission.Entry{Op: scanFilingOp(t, "p1", "c-scan", model.TermProposed), Writer: admission.Writer, PushedBy: platstore.ServerPusher()}, true},
		{"a scan filing a member stored", admission.Entry{Op: scanFilingOp(t, "p1", "c-scan", model.TermProposed), Writer: admission.Writer, PushedBy: platstore.Member("ada")}, false},
		{"a voice write under the mark", admission.Entry{Op: workspace.Op{Kind: "voice.write"}, Writer: admission.Writer, PushedBy: platstore.ServerPusher()}, false},
		{"a verdict without the mark", admission.Entry{Op: verdict, Writer: admission.Writer}, false},
		{"a verdict a member stored", admission.Entry{Op: verdict, Writer: admission.Writer, PushedBy: platstore.Member("ada")}, false},
		{"a verdict under another writer", admission.Entry{Op: verdict, Writer: "w1", PushedBy: platstore.ServerPusher()}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, admission.SystemWrite(tc.e))
		})
	}
}

// scanFilingOp is a terms write the context scan makes: one candidate, its
// term proposed and the scan named as proposer.
func scanFilingOp(t *testing.T, projectID, conceptID string, status model.TermStatus) workspace.Op {
	t.Helper()
	return conceptOp(t, termtypes.Concept{
		ID:         conceptID,
		ProjectID:  projectID,
		Terms:      []termtypes.Term{{Text: "slipway", Locale: "en", Status: status}},
		Properties: map[string]string{termcandidate.PropProposedBy: termcandidate.ScanIdentity},
	})
}

// conceptOp is a terms write putting one concept.
func conceptOp(t *testing.T, cp termtypes.Concept) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	op, err := projector.TermsWrite(key, at, projector.Origin{By: "scan"}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{cp},
	})
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	return op
}

// The system files the context scan's candidates on its own account, and
// nothing else: a terms write putting a term that is not proposed is refused.
// The filing it admits is a system write every reader counts.
func TestAdmit_TheSystemFilesOnlyScanCandidates(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			system := principal.SystemOf(proj.ID)

			_, err := admit(t, s, system, proj, admission.Batch{Ops: []workspace.Op{scanFilingOp(t, proj.ID, "c-kept", model.TermApproved)}})
			require.ErrorIs(t, err, contextop.ErrRefused)

			filing := scanFilingOp(t, proj.ID, "c-candidate", model.TermProposed)
			judged, err := admit(t, s, system, proj, admission.Batch{Ops: []workspace.Op{filing}, Answer: true})
			require.NoError(t, err)
			got, _ := judged.Outcome(filing.ID)
			assert.Equal(t, contextop.Admitted, got, "no person decides the server's own filing")
			entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
			require.NoError(t, err)
			found := false
			for _, e := range entries {
				if e.Op.ID == filing.ID {
					found = true
					assert.True(t, admission.SystemWrite(e))
				}
			}
			assert.True(t, found)
		})
	}
}

// The system's principal for a project files only in that project's log, only
// candidates limited to that one project, and only concepts the scan alone
// wrote. A concept a member wrote is refused even when it carries the scan's
// proposer property and only proposed terms, so the scan cannot take it over.
func TestAdmit_TheSystemFilesOnlyItsOwnCandidatesInItsProject(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			system := principal.SystemOf(proj.ID)
			refused := func(p principal.Principal, op workspace.Op, why string) {
				t.Helper()
				_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}, Answer: true})
				require.ErrorIs(t, err, contextop.ErrRefused, why)
			}

			refused(principal.SystemOf("another-project"), scanFilingOp(t, proj.ID, "c-a", model.TermProposed),
				"the principal of another project writes nothing here")
			refused(system, scanFilingOp(t, "another-project", "c-b", model.TermProposed),
				"a candidate limited to another project is not this project's filing")
			wide := conceptOp(t, termtypes.Concept{
				ID: "c-c", ProjectID: proj.ID,
				Terms: []termtypes.Term{{Text: "slipway", Locale: "en", Status: model.TermProposed}},
				Properties: map[string]string{
					termcandidate.PropProposedBy: termcandidate.ScanIdentity,
					termcandidate.PropProject:    proj.ID + ",another-project",
				},
			})
			refused(system, wide, "a candidate reaching two projects is no scan filing")
			refused(system, conceptOp(t, termtypes.Concept{
				ID:         "c-d",
				Terms:      []termtypes.Term{{Text: "slipway", Locale: "en", Status: model.TermProposed}},
				Properties: map[string]string{termcandidate.PropProposedBy: termcandidate.ScanIdentity},
			}), "a candidate of the whole workspace is no scan filing")

			// A member writes a concept that looks like a candidate.
			forged := scanFilingOp(t, proj.ID, "c-member", model.TermProposed)
			_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{forged}, Answer: true})
			require.NoError(t, err)
			refused(system, scanFilingOp(t, proj.ID, "c-member", model.TermProposed),
				"the scan never writes over a concept a member wrote")

			// The scan's own candidate it may file and refresh.
			_, err = admit(t, s, system, proj, admission.Batch{Ops: []workspace.Op{scanFilingOp(t, proj.ID, "c-scan", model.TermProposed)}, Answer: true})
			require.NoError(t, err)
			_, err = admit(t, s, system, proj, admission.Batch{Ops: []workspace.Op{scanFilingOp(t, proj.ID, "c-scan", model.TermProposed)}, Answer: true})
			require.NoError(t, err, "a refresh of a candidate the scan alone wrote")
		})
	}
}
