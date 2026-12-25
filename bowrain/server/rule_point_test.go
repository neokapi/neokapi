package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A push that moves a rule to one brand lifts it everywhere else, and one that
// moves it back puts it in force there. Both wait for a review. Where a word in
// use applies is an ordinary edit.
func TestKapiPush_ARuleThatMovesWaits(t *testing.T) {
	env, f := writerEnv(t)
	everywhere := func(*termtypes.Concept) {}
	oneBrand := func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "acme"}) }
	oneVoice := func(c *termtypes.Concept) { c.ScopeToProfile("harbour") }
	word := func(id string, status model.TermStatus) termtypes.Concept {
		return termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: "mx " + id, Locale: "en", Status: status}}}
	}
	kept := word("c-kept", model.TermApproved)
	kept.DoNotTranslate = true
	push := func(held map[string]termtypes.Concept, next termtypes.Concept) workspace.Op {
		t.Helper()
		change, err := projector.TermsChange{PutConcepts: []termtypes.Concept{next}}.Over(held)
		require.NoError(t, err)
		op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "import"}, change))
		env.pushAsOwner(t, f, f.A, op)
		return op
	}
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	stands := func(id string) termtypes.Concept {
		t.Helper()
		require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
		c, held, err := tb.GetConcept(t.Context(), id)
		require.NoError(t, err)
		require.True(t, held)
		return c
	}
	waits := func() (ids []string) {
		t.Helper()
		require.NoError(t, env.cs.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
			ids, err = admission.Waiting(ctx, tx, admission.Project{ID: f.A, Key: f.KeyA})
			return err
		}))
		return ids
	}
	at := func(c termtypes.Concept) []any { return []any{c.Profile(), c.Coordinates()} }

	for _, tt := range []struct {
		name     string
		concept  termtypes.Concept
		from, to func(*termtypes.Concept)
		waits    bool
	}{
		{"a word to avoid, to one brand", word("c-avoid", model.TermForbidden), everywhere, oneBrand, true},
		{"a word to avoid, to all content", word("c-avoid-all", model.TermForbidden), oneBrand, everywhere, true},
		{"a word to write, to one voice", word("c-write", model.TermPreferred), everywhere, oneVoice, true},
		{"a name that is kept, to one brand", kept, everywhere, oneBrand, true},
		{"a word in use, to one brand", word("c-use", model.TermApproved), everywhere, oneBrand, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			was, next := tt.concept, tt.concept
			tt.from(&was)
			tt.to(&next)
			push(nil, was)
			approveWaiting(t, env.s, f.A)
			require.Equal(t, at(was), at(stands(was.ID)))

			op := push(map[string]termtypes.Concept{was.ID: was}, next)
			if !tt.waits {
				assert.Equal(t, at(next), at(stands(was.ID)))
				assert.Empty(t, waits())
				return
			}
			assert.Equal(t, at(was), at(stands(was.ID)), "the rule holds where it did")
			assert.Equal(t, []string{op.ID}, waits())
			approveWaiting(t, env.s, f.A)
			assert.Equal(t, at(next), at(stands(was.ID)))
		})
	}
}
