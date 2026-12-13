package storeutil

import (
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Every put names who made it, and only the server's own put carries the
// server's mark, in the server's own segments and judgements, and a segment
// carrying it holds only the closed set of system writes.
func TestCheckPusher(t *testing.T) {
	const id = "000000000000000000000001"
	server := workspace.SegmentName(platstore.ServerWriter, id)
	client := workspace.SegmentName("w1", id)
	judgement := JudgementObjectName(id)
	member := platstore.Member("ann")
	claim := platstore.Pusher{Claim: "p-1"}
	segment := func(kind string) []byte {
		data, err := workspace.EncodeSegment([]workspace.Op{{ID: id, Project: "k", Kind: kind, At: time.Unix(0, 0)}})
		require.NoError(t, err)
		return data
	}
	verdict := segment(workspace.OpGateVerdict)
	filing := func(status model.TermStatus, projects ...string) []byte {
		op, err := projector.TermsWrite("k", time.Unix(0, 0), projector.Origin{By: "scan"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{
			ID:    "c1",
			Terms: []termtypes.Term{{Text: "slipway", Locale: "en", Status: status}},
			Properties: map[string]string{
				platstore.ProposedByProperty: platstore.ScanIdentity,
				platstore.ProjectsProperty:   strings.Join(projects, ","),
			},
		}}})
		require.NoError(t, err)
		op.ID = id
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		return data
	}

	for _, tc := range []struct {
		name   string
		object string
		data   []byte
		pusher platstore.Pusher
		want   error
	}{
		{"nobody, under the server's name", server, verdict, platstore.Pusher{}, platstore.ErrUnattributedObject},
		{"nobody, under a client's name", client, nil, platstore.Pusher{}, platstore.ErrUnattributedObject},
		{"the server, in its own segment", server, verdict, platstore.ServerPusher(), nil},
		{"the server, in its judgements", judgement, nil, platstore.ServerPusher(), nil},
		{"the server, under a client's name", client, nil, platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server's mark beside a member", server, verdict, platstore.Pusher{UserID: "ann", Server: true}, platstore.ErrServerObject},
		{"a member, in the server's judgements", judgement, nil, member, platstore.ErrServerObject},
		{"a claim, in the server's judgements", judgement, nil, claim, platstore.ErrServerObject},
		{"a member, under the server's name, recorded by the server", server, verdict, member, nil},
		{"a member, under a client's name", client, nil, member, nil},
		{"a claim, under a client's name", client, nil, claim, nil},
		{"the server, opening a project's log", server, segment(workspace.OpCreateProject), platstore.ServerPusher(), nil},
		{"the server, settling", server, segment("context.establish"), platstore.ServerPusher(), nil},
		{"the server, writing terms on its own account", server, segment("terms.write"), platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server, filing the scan's candidates", server, filing(model.TermProposed, "p-1"), platstore.ServerPusher(), nil},
		{"the server, filing a term that is not proposed", server, filing(model.TermApproved, "p-1"), platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server, filing a candidate of the whole workspace", server, filing(model.TermProposed), platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server, filing a candidate of two projects", server, filing(model.TermProposed, "p-1", "p-2"), platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server, writing a voice profile on its own account", server, segment("voice.write"), platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server, with a segment that does not read", server, []byte("not json\n"), platstore.ServerPusher(), platstore.ErrServerObject},
		{"the server, with an empty segment", server, nil, platstore.ServerPusher(), platstore.ErrServerObject},
		{"a member's terms write, under the server's name", server, segment("terms.write"), member, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPusher(tc.object, tc.data, tc.pusher)
			if tc.want == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tc.want)
		})
	}
}
