package admission_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/governlog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// settingsPush is what a push of a kapi.yaml with this name carries: the
// governance write over base, recorded at, as the objects `kapi push` sends,
// beside a segment holding the operations of others.
func settingsPush(t *testing.T, writer, name, base string, recorded time.Time, others ...workspace.Op) (workspace.Op, admission.Batch) {
	t.Helper()
	doc, err := json.Marshal(map[string]any{"version": 1, "recipe": map[string]any{"version": "v1", "name": name}})
	require.NoError(t, err)
	op, objs, err := projector.GovernanceObjects(key, writer, workspace.NewOpID(recorded, ""), recorded,
		projector.Origin{By: "push"}, projector.Governance{Document: doc, Base: base})
	require.NoError(t, err)
	b := admission.Batch{Pushed: true, Ops: []workspace.Op{op}}
	for _, obj := range objs {
		b.Objects = append(b.Objects, platstore.ContextObject{Name: obj.Name, Data: obj.Data})
	}
	if len(others) > 0 {
		data, err := workspace.EncodeSegment(others)
		require.NoError(t, err)
		b.Ops = append(b.Ops, others...)
		b.Objects = append(b.Objects, platstore.ContextObject{Name: workspace.SegmentName(writer, others[0].ID), Data: data})
	}
	return op, b
}

// Two checkouts of one commit push the same kapi.yaml, each written over the
// head it read. Whichever the server admits second is applied, with the rest
// of its push, and the project's settings can be changed after it from either
// checkout. A kapi.yaml that says something else is still refused.
func TestAdmit_TheSameSettingsTwiceAreNoConflict(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			headOf := func(t *testing.T, s store, proj admission.Project) string {
				t.Helper()
				head, err := governlog.Head(t.Context(), s, proj.ID, proj.Key)
				require.NoError(t, err)
				require.NotNil(t, head)
				return head.ID
			}
			// A kapi.yaml of this name is small enough to travel in its
			// operation, and one of the long name travels in a blob.
			for size, long := range map[string]string{"small": "shop", "large": strings.Repeat("shop", projector.BlobThreshold/2)} {
				t.Run(size+", read later than the one that landed first", func(t *testing.T) {
					s := open(t)
					proj := project(t, s)
					owner := person(proj.ID, manage)
					first, b := settingsPush(t, "wone", long, "", at.Add(time.Minute))
					_, err := admit(t, s, owner, proj, b)
					require.NoError(t, err)

					term := termsOp(t, "c-second")
					second, b := settingsPush(t, "wtwo", long, "", at.Add(2*time.Minute), term)
					j, err := admit(t, s, owner, proj, b)
					require.NoError(t, err)
					assert.ElementsMatch(t, []string{second.ID, term.ID}, j.IDs(contextop.Admitted))
					assert.Equal(t, second.ID, headOf(t, s, proj))

					_, b = settingsPush(t, "wone", "shop and more", second.ID, at.Add(3*time.Minute))
					_, err = admit(t, s, owner, proj, b)
					require.NoError(t, err, "the next change goes over it")
					assert.NotEqual(t, first.ID, headOf(t, s, proj))
				})

				t.Run(size+", read earlier than the one that landed first", func(t *testing.T) {
					s := open(t)
					proj := project(t, s)
					owner := person(proj.ID, manage)
					first, b := settingsPush(t, "wone", long, "", at.Add(2*time.Minute))
					_, err := admit(t, s, owner, proj, b)
					require.NoError(t, err)

					term := termsOp(t, "c-second")
					second, b := settingsPush(t, "wtwo", long, "", at.Add(time.Minute), term)
					j, err := admit(t, s, owner, proj, b)
					require.NoError(t, err)
					assert.Equal(t, []string{term.ID}, j.IDs(contextop.Admitted), "the rest of the push lands")
					assert.Contains(t, j.Held, second.ID)
					assert.Equal(t, first.ID, headOf(t, s, proj))
					rd := gated(t, s, proj)
					assert.NotContains(t, ids(rd.Admitted), second.ID, "a write that says nothing new is left out of the log")
					_, err = s.GetContextObject(t.Context(), proj.ID, workspace.SegmentName("wtwo", second.ID))
					require.ErrorIs(t, err, platstore.ErrNoContextObject)

					_, b = settingsPush(t, "wtwo", "shop and more", max(first.ID, second.ID), at.Add(3*time.Minute))
					_, err = admit(t, s, owner, proj, b)
					require.NoError(t, err, "the next change of the checkout whose write was left out goes over the head")
				})
			}

			t.Run("other settings are a conflict", func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				owner := person(proj.ID, manage)
				first, b := settingsPush(t, "wone", "shop", "", at.Add(time.Minute))
				_, err := admit(t, s, owner, proj, b)
				require.NoError(t, err)
				term := termsOp(t, "c-second")
				_, b = settingsPush(t, "wtwo", "another shop", "", at.Add(2*time.Minute), term)
				_, err = admit(t, s, owner, proj, b)
				var ae *contextop.AdmitError
				require.ErrorAs(t, err, &ae)
				assert.Equal(t, contextop.RefusedStale, ae.Reason)
				assert.Equal(t, first.ID, ae.Head)
				assert.Equal(t, "the settings in kapi.yaml were changed on the server after this checkout read them. "+
					"Bring that change into your kapi.yaml, then push again", ae.Error())
				assert.Equal(t, first.ID, headOf(t, s, proj))
				assert.NotContains(t, ids(gated(t, s, proj).Admitted), term.ID, "and nothing of the push lands")
			})

			t.Run("the head of someone who may not manage the project is no head", func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				_, b := settingsPush(t, "wone", "shop", "", at.Add(time.Minute))
				j, err := admit(t, s, person(proj.ID, platauth.PermViewContent|platauth.PermTranslate), proj, b)
				require.NoError(t, err)
				require.Len(t, j.IDs(contextop.Suggested), 1)
				second, b := settingsPush(t, "wtwo", "shop", "", at.Add(2*time.Minute))
				j, err = admit(t, s, person(proj.ID, manage), proj, b)
				require.NoError(t, err)
				assert.Equal(t, []string{second.ID}, j.IDs(contextop.Admitted), "a suggestion settles nothing")
			})
		})
	}
}
