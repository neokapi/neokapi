package contextop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// storedLog is a log at rest: the operations it holds, in id order.
type storedLog []workspace.Op

func (storedLog) Record(context.Context, ...workspace.Op) ([]workspace.Op, error) {
	return nil, errors.New("this log is read only")
}

func (l storedLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	var out []workspace.Op
	for _, op := range l {
		if len(op.Kind) >= len(q.KindPrefix) && op.Kind[:len(q.KindPrefix)] == q.KindPrefix {
			out = append(out, op)
		}
	}
	return out, nil
}

// rehearsed draws the operations of one project, each a second after the one
// before it.
type rehearsed struct {
	tb testing.TB
	at time.Time
}

func (r *rehearsed) op(kind string, body map[string]any) workspace.Op {
	r.tb.Helper()
	r.at = r.at.Add(time.Second)
	if body["actor"] == nil {
		body["actor"] = map[string]string{"kind": "person", "name": "ada"}
	}
	payload, err := json.Marshal(body)
	require.NoError(r.tb, err)
	return workspace.Op{ID: workspace.NewOpID(r.at, ""), At: r.at, Project: "prj", Kind: kind, Payload: payload}
}

func (r *rehearsed) rule(word, use string) workspace.Op {
	return r.op(contextop.OpKindPrefix+string(contextop.KindObserve), map[string]any{"subject": map[string]any{
		"kind": "term", "term": profile.TermRule{Term: word, Replacement: use},
	}})
}

func (r *rehearsed) act(kind contextop.Kind, target string) workspace.Op {
	return r.op(contextop.OpKindPrefix+string(kind), map[string]any{"target": target})
}

func (r *rehearsed) reset(before string) workspace.Op {
	return r.op(workspace.OpContextReset, map[string]any{"before": before})
}

// A rehearsal answers for an operation with the suggestion the fold comes to
// from it, for every choice of what takes effect, and leaves the log as it
// is.
func TestRehearsal(t *testing.T) {
	r := &rehearsed{tb: t, at: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	rule, write := r.rule("boat", "vessel"), r.op("terms.write", map[string]any{})
	keep := r.act(contextop.KindKeep, rule.ID)
	drop := r.act(contextop.KindDrop, rule.ID)
	again := r.act(contextop.KindDrop, drop.ID)
	reset := r.reset(rule.ID)
	undo := r.reset(reset.ID)
	verdict, err := workspace.GateVerdict("prj", r.at, []string{keep.ID})
	require.NoError(t, err)

	reh, err := contextop.NewLedger(storedLog{rule, write, keep, verdict}, nil).
		Rehearse(t.Context(), []workspace.Op{drop, again, reset, undo, keep})
	require.NoError(t, err)
	ids := []string{rule.ID, keep.ID, write.ID, "unknown"}
	with := func(inForce ...string) map[string]contextop.Reply {
		choice := map[string]bool{drop.ID: false, again.ID: false, reset.ID: false, undo.ID: false}
		for _, id := range inForce {
			choice[id] = true
		}
		return reh.Replies(choice, ids)
	}
	open := contextop.Reply{Reached: true, Open: true}
	stored := contextop.Reply{Reached: true}
	for name, tc := range map[string]struct {
		inForce    []string
		rule, keep contextop.Reply
		write      contextop.Reply
	}{
		"nothing":                  {nil, open, open, stored},
		"a drop":                   {[]string{drop.ID}, contextop.Reply{Reached: true, By: []string{drop.ID}}, contextop.Reply{Reached: true, By: []string{drop.ID}}, stored},
		"a drop of a held drop":    {[]string{again.ID}, contextop.Reply{Reached: true, By: []string{again.ID}}, contextop.Reply{Reached: true, By: []string{again.ID}}, stored},
		"a reset":                  {[]string{reset.ID}, contextop.Reply{}, contextop.Reply{}, contextop.Reply{}},
		"a reset, and its undoing": {[]string{reset.ID, undo.ID}, open, open, stored},
		"the keep":                 {[]string{keep.ID}, contextop.Reply{Reached: true, By: []string{keep.ID}}, contextop.Reply{Reached: true, By: []string{keep.ID}}, stored},
	} {
		got := with(tc.inForce...)
		assert.Equal(t, tc.rule, got[rule.ID], "%s: the rule", name)
		assert.Equal(t, tc.keep, got[keep.ID], "%s: the keep", name)
		assert.Equal(t, tc.write, got[write.ID], "%s: the write", name)
		assert.Zero(t, got["unknown"], "%s: an unknown operation", name)
	}
	assert.Equal(t, open, with()[rule.ID], "a rehearsal keeps nothing of the one before it")
}

// BenchmarkRehearsal measures one append judged against a log of ten thousand
// operations, whose rules are kept, dropped and open in equal parts: reading
// and decoding the log, and each fold.
func BenchmarkRehearsal(b *testing.B) {
	r := &rehearsed{tb: b, at: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var log storedLog
	var rules []string
	for i := range 5000 {
		rule := r.rule(fmt.Sprintf("word%d", i), fmt.Sprintf("use%d", i))
		act := []contextop.Kind{contextop.KindKeep, contextop.KindDrop, contextop.KindSignal}[i%3]
		log = append(log, rule, r.act(act, rule.ID))
		rules = append(rules, rule.ID)
	}
	drop := r.act(contextop.KindDrop, rules[0])
	ledger := contextop.NewLedger(log, nil)
	b.Run("read", func(b *testing.B) {
		for b.Loop() {
			_, err := ledger.Rehearse(b.Context(), []workspace.Op{drop})
			require.NoError(b, err)
		}
	})
	reh, err := ledger.Rehearse(b.Context(), []workspace.Op{drop})
	require.NoError(b, err)
	b.Run("fold", func(b *testing.B) {
		for b.Loop() {
			reh.Replies(map[string]bool{drop.ID: true}, rules[:200])
		}
	})
}
