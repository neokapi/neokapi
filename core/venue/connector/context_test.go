package connector

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteContext(t *testing.T) {
	tests := []struct {
		name string
		in   *ContextExchange
		want string
	}{
		{"none", nil, ""},
		{"nothing new and nothing to send", &ContextExchange{}, ""},
		{"read and sent", &ContextExchange{Read: 1, Sent: 2}, "Read 1 operation of the project's context\nSent 2 operations of the project's context\n"},
		{"skipped", &ContextExchange{Skipped: "no workspace"}, "Project context not exchanged: no workspace\n"},
		{"not read", &ContextExchange{NotRead: "offline"}, "Project context not read: offline\nkapi uses the context this machine read last.\n"},
		{"not sent", &ContextExchange{SendError: "offline"}, "Project context not sent: offline\nIt stays on this machine, and the next kapi push or kapi up sends it.\n"},
		{"an answer left to a reviewer", &ContextExchange{Sent: 1, LeftToReview: []string{`"use", not "boat"`}},
			"Sent 1 operation of the project's context\n" +
				"Your decision on 1 rule is saved as a suggestion: \"use\", not \"boat\". Somebody else's change to it already waits for review, and a reviewer decides.\n"},
		{"several answers left to a reviewer", &ContextExchange{LeftToReview: []string{`"use", not "boat"`, "ship"}},
			"Your decisions on 2 rules are saved as suggestions: \"use\", not \"boat\"; ship. Somebody else's changes to them already wait for review, and a reviewer decides.\n"},
		{"a term outside the sender's region", &ContextExchange{Sent: 1, OutsideRegion: []string{"boat"}},
			"Sent 1 operation of the project's context\n" +
				"1 term is outside the region you manage: boat. The change that contains it is saved as a suggestion, and a reviewer decides. Terms you change apart from it take effect.\n"},
		{"terms outside it, named by two parts of a push", &ContextExchange{OutsideRegion: []string{"ship", "bo\x1b[31mat", "ship"}},
			"2 terms are outside the region you manage: bo [31mat; ship. The changes that contain them are saved as suggestions, and a reviewer decides. Terms you change apart from them take effect.\n"},
		{"what nobody else could approve", &ContextExchange{Sent: 2, InEffect: []string{"ship", "bo\x1b[31mat", "ship"}},
			"Sent 2 operations of the project's context\n" +
				"In effect: bo [31mat; ship. You own the workspace and nobody else can approve this, so it doesn't wait for a review.\n"},
		{"a change that waits for approval", &ContextExchange{Read: 1, Waiting: []WaitingChange{{Kind: ConflictTerm, Name: "bo\x1b[31mat", Change: ChangeAdded}}},
			"Read 1 operation of the project's context\n" +
				"1 change to the project's rules waits for approval:\n" +
				"  bo [31mat: new. Until then it is a suggestion, and kapi check doesn't fail on it.\n"},
		{"changes of every kind that wait", &ContextExchange{Waiting: []WaitingChange{
			{Kind: ConflictTerm, Name: "boat", Change: ChangeChanged}, {Kind: ConflictTerm, Name: "ship", Change: ChangeRemoved},
			{Kind: ConflictVoice, Name: "House", Change: ChangeAdded}, {Kind: ConflictVoice, Name: "Harbour", Change: ChangeChanged},
		}},
			"4 changes to the project's rules wait for approval:\n" +
				"  boat: changed. Until then the old wording applies.\n" +
				"  ship: removed. Until then it still applies.\n" +
				"  the voice House: new. Until then it doesn't apply.\n" +
				"  the voice Harbour: changed. Until then the old version applies.\n"},
		{"the venue's text is made plain", &ContextExchange{NotRead: "a\x1b[31mb"}, "Project context not read: a [31mb\nkapi uses the context this machine read last.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b bytes.Buffer
			WriteContext(&b, tt.in)
			assert.Equal(t, tt.want, b.String())
		})
	}
}

// TestWriteWaitingNamesTheFirstOnes: the text report stays a summary, and the
// JSON holds every change.
func TestWriteWaitingNamesTheFirstOnes(t *testing.T) {
	var b bytes.Buffer
	WriteWaiting(&b, slices.Repeat([]WaitingChange{{Kind: ConflictTerm, Name: "boat", Change: ChangeAdded}}, waitingTextLimit+2))
	assert.Equal(t, waitingTextLimit, strings.Count(b.String(), "  boat: "))
	assert.Contains(t, b.String(), "  and 2 more, which --json lists\n")
}

// TestContextExchangeJSONTellsAFailedSendFromNothingToSend: a reader of the
// JSON cannot read a failed send as an empty one.
func TestContextExchangeJSONTellsAFailedSendFromNothingToSend(t *testing.T) {
	empty, err := json.Marshal(ContextExchange{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"read":0,"sent":0}`, string(empty))
	failed, err := json.Marshal(ContextExchange{SendError: "offline"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"read":0,"sent":0,"send_error":"offline"}`, string(failed))
}
