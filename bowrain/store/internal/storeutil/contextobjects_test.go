package storeutil

import (
	"testing"

	"github.com/stretchr/testify/assert"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// Every put names who made it, and only the server's own put carries the
// server's mark, in the server's own segments and judgements.
func TestCheckPusher(t *testing.T) {
	const id = "000000000000000000000001"
	server := workspace.SegmentName(platstore.ServerWriter, id)
	client := workspace.SegmentName("w1", id)
	judgement := JudgementObjectName(id)
	member := platstore.Member("ann")
	claim := platstore.Pusher{Claim: "p-1"}

	for _, tc := range []struct {
		name   string
		object string
		pusher platstore.Pusher
		want   error
	}{
		{"nobody, under the server's name", server, platstore.Pusher{}, platstore.ErrUnattributedObject},
		{"nobody, under a client's name", client, platstore.Pusher{}, platstore.ErrUnattributedObject},
		{"the server, in its own segment", server, platstore.ServerPusher(), nil},
		{"the server, in its judgements", judgement, platstore.ServerPusher(), nil},
		{"the server, under a client's name", client, platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server's mark beside a member", server, platstore.Pusher{UserID: "ann", Server: true}, platstore.ErrServerObject},
		{"a member, in the server's judgements", judgement, member, platstore.ErrServerObject},
		{"a claim, in the server's judgements", judgement, claim, platstore.ErrServerObject},
		{"a member, under the server's name, recorded by the server", server, member, nil},
		{"a member, under a client's name", client, member, nil},
		{"a claim, under a client's name", client, claim, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPusher(tc.object, tc.pusher)
			if tc.want == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tc.want)
		})
	}
}
