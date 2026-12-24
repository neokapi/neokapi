package contextop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/contextop"
)

// The walk ends at the operation that carries the subject, however many
// operations are between, and ends without one when the chain leaves the log
// or loops.
func TestBearer(t *testing.T) {
	type op struct {
		kind   contextop.Kind
		target string
	}
	log := map[string]op{
		"rule":     {contextop.KindObserve, ""},
		"edited":   {contextop.KindEdit, "rule"},
		"keep":     {contextop.KindKeep, "rule"},
		"drop":     {contextop.KindDrop, "keep"},
		"withdraw": {contextop.KindWithdraw, "drop"},
		"bare":     {contextop.KindKeep, ""},
		"away":     {contextop.KindDrop, "elsewhere"},
		"self":     {contextop.KindDrop, "self"},
		"in":       {contextop.KindDrop, "loop1"},
		"loop1":    {contextop.KindDrop, "loop2"},
		"loop2":    {contextop.KindDrop, "loop3"},
		"loop3":    {contextop.KindDrop, "loop1"},
	}
	at := func(id string) (contextop.Kind, string, bool) {
		o, held := log[id]
		return o.kind, o.target, held
	}
	for id, want := range map[string]string{
		"rule": "rule", "edited": "edited", "keep": "rule", "drop": "rule", "withdraw": "rule",
	} {
		got, ok := contextop.Bearer(id, at)
		assert.True(t, ok, id)
		assert.Equal(t, want, got, id)
	}
	for id, last := range map[string]string{"bare": "bare", "away": "elsewhere", "unknown": "unknown"} {
		got, ok := contextop.Bearer(id, at)
		assert.False(t, ok, id)
		assert.Equal(t, last, got, "%s ends at the last operation it names", id)
	}
	for _, id := range []string{"self", "in", "loop1", "loop2", "loop3"} {
		_, ok := contextop.Bearer(id, at)
		assert.False(t, ok, "%s loops", id)
	}
}
