package admission_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
)

func pushAs(t *testing.T, s store, p admission.Project, ops ...workspace.Op) contextop.Judged {
	t.Helper()
	var out contextop.Judged
	require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = admission.Admit(ctx, tx, managerOf(p.ID), p, admission.Batch{Ops: ops, Pushed: true})
		return err
	}))
	return out
}

func changes(t *testing.T, s store, p admission.Project, ids ...string) []admission.Difference {
	t.Helper()
	var out []admission.Difference
	require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = admission.Changes(ctx, tx, p, ids)
		return err
	}))
	return out
}

func release(t *testing.T, s store, p admission.Project, ids []string, shown []admission.Difference) error {
	t.Helper()
	return s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		_, err := admission.Release(ctx, tx, p, person(p.ID, platauth.PermAll), ids, admission.ChangeDigest(shown))
		return err
	})
}

// A push whose governed operation waits lands the operations that do not
// depend on it, and names what waits. Sending the same push again changes
// nothing and is no error.
func TestReview_TheRestOfAPushLands(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			ps := scaled(t, s, 1, 0)
			p := ps[0]
			ban := scaleOp(t, p.Key, "c-ban", model.TermForbidden, "")
			plain := scaleOp(t, p.Key, "c-plain", model.TermApproved, "a word")
			j := pushAs(t, s, p, ban, plain)
			assert.Equal(t, []string{ban.ID}, j.IDs(contextop.Suggested), "the report names what waits")
			assert.Equal(t, []string{plain.ID}, j.IDs(contextop.Admitted))
			why, _ := j.Outcome(ban.ID)
			assert.Equal(t, contextop.Suggested, why)

			again := pushAs(t, s, p, ban, plain)
			assert.Empty(t, again.Ops, "nothing is judged anew")
			assert.ElementsMatch(t, []string{ban.ID, plain.ID}, again.Held)
			assert.Empty(t, again.Reinstated, "the waiting operation still waits")
			assert.NotEmpty(t, changes(t, s, p, ban.ID), "and still changes what it changed")
		})
	}
}

// A release compares what its own operations change. A rule approved
// elsewhere in the meantime leaves it as it was shown; a change to what it
// touches refuses it with what it changes now.
func TestReview_ReleaseComparesItsOwnDifference(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			p := scaled(t, s, 2, 0)
			a, b := p[0], p[1]
			mine := scaleOp(t, a.Key, "c-mine", model.TermForbidden, "")
			other := scaleOp(t, b.Key, "c-other", model.TermForbidden, "")
			pushAs(t, s, a, mine)
			pushAs(t, s, b, other)
			shown := changes(t, s, a, mine.ID)
			require.Len(t, shown, 2, "the forbidden word, and the approved one that the same write brings")

			require.NoError(t, release(t, s, b, []string{other.ID}, changes(t, s, b, other.ID)))
			require.NoError(t, release(t, s, a, []string{mine.ID}, shown), "an unrelated approval does not overtake it")

			// A second ban, shown, then overtaken by an edit of the same term
			// from the other project.
			next := scaleOp(t, a.Key, "c-shared", model.TermForbidden, "")
			pushAs(t, s, a, next)
			shownNext := changes(t, s, a, next.ID)
			pref := scaleOp(t, b.Key, "c-shared", model.TermPreferred, "")
			pushAs(t, s, b, pref)
			require.NoError(t, release(t, s, b, []string{pref.ID}, changes(t, s, b, pref.ID)))
			err := release(t, s, a, []string{next.ID}, shownNext)
			overtaken, ok := errors.AsType[*admission.Overtaken](err)
			require.True(t, ok, "%v", err)
			assert.NotEqual(t, shownNext, overtaken.Now)
			require.NoError(t, release(t, s, a, []string{next.ID}, overtaken.Now), "approved as it now reads")
		})
	}
}
