package admission_test

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// One answer recorded in two projects' logs stands or falls together: when
// its author may not make the part one project's log holds, the part the
// other holds stands as a suggestion too. Parts that are not one answer are
// judged apart. On both stores.
func TestAdmitAnswer_StandsOrFallsTogetherAcrossProjects(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			own, other := sharedWorkspace(t, s)
			// Ada manages terms in her own project and translates in the other.
			ada := person(own.ID, manage)
			ada.Elsewhere = map[string]principal.Standing{other: {Permissions: platauth.PermViewContent | platauth.PermTranslate}}
			put := func(k workspace.ProjectKey, conceptID string) workspace.Op {
				at = at.Add(time.Second)
				op, err := projector.TermsWrite(k, at, projector.Origin{By: "test"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: conceptID}}})
				require.NoError(t, err)
				op.ID = workspace.NewOpID(at, "")
				return op
			}
			run := func(answer bool, suffix string) []contextop.Judged {
				parts := []admission.Part{
					{Project: own, Batch: admission.Batch{Ops: []workspace.Op{put(key, "c-a-"+suffix)}, Answer: answer}},
					{Project: admission.Project{ID: other, Key: otherKey}, Batch: admission.Batch{Ops: []workspace.Op{put(otherKey, "c-b-"+suffix)}, Answer: answer}},
				}
				var judged []contextop.Judged
				require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
					var err error
					judged, err = admission.AdmitAnswer(ctx, tx, ada, parts)
					return err
				}))
				require.Len(t, judged, 2)
				return judged
			}

			together := run(true, "answer")
			assert.Empty(t, together[0].IDs(contextop.Admitted), "the part in her own project waits with the rest of the answer")
			assert.Len(t, together[0].IDs(contextop.Suggested), 1)
			assert.Len(t, together[1].IDs(contextop.Suggested), 1)
			for _, e := range gated(t, s, own).Admitted {
				assert.NotEqual(t, projector.KindTerms, e.Op.Kind, "no part of the answer takes effect")
			}

			apart := run(false, "apart")
			assert.Len(t, apart[0].IDs(contextop.Admitted), 1, "judged apart, her own project's part takes effect")
			assert.Len(t, apart[1].IDs(contextop.Suggested), 1)
		})
	}
}

// An append with several answers, as an import of terms is, judges each of them
// alone: the one its author may not make waits in every project's log, and the
// other takes effect. On both stores.
func TestAdmitAnswer_SeveralAnswersInOneAppend(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			own, other := sharedWorkspace(t, s)
			// Ada manages terms in her own project and translates in the other.
			ada := person(own.ID, manage)
			ada.Elsewhere = map[string]principal.Standing{other: {Permissions: platauth.PermViewContent | platauth.PermTranslate}}
			put := func(k workspace.ProjectKey, conceptID, after string) workspace.Op {
				at = at.Add(time.Second)
				op, err := projector.TermsWrite(k, at, projector.Origin{By: "test"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: conceptID}}})
				require.NoError(t, err)
				op.ID = workspace.NewOpID(at, after)
				return op
			}
			hers := put(key, "c-hers", "")
			both, there := put(key, "c-both", hers.ID), put(otherKey, "c-both", "")
			parts := []admission.Part{
				{Project: own, Batch: admission.Batch{Ops: []workspace.Op{hers, both}, Answer: true, Answers: map[string]string{hers.ID: "hers", both.ID: "both"}}},
				{Project: admission.Project{ID: other, Key: otherKey}, Batch: admission.Batch{Ops: []workspace.Op{there}, Answer: true, Answers: map[string]string{there.ID: "both"}}},
			}
			var judged []contextop.Judged
			require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				var err error
				judged, err = admission.AdmitAnswer(ctx, tx, ada, parts)
				return err
			}))
			require.Len(t, judged, 2)
			assert.Equal(t, []string{hers.ID}, judged[0].IDs(contextop.Admitted))
			assert.Equal(t, []string{both.ID}, judged[0].IDs(contextop.Suggested), "its part in the other project waits, so this one does")
			assert.Equal(t, []string{there.ID}, judged[1].IDs(contextop.Suggested))
			admitted := ids(gated(t, s, own).Admitted)
			assert.Contains(t, admitted, hers.ID)
			assert.NotContains(t, admitted, both.ID)
		})
	}
}
