package projector_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The head of a project's governance is the newest governance write no
// verdict demotes, and a checkout's stores hold nothing of it.
func TestGovernanceHeadIsTheNewestWriteNoVerdictDemotes(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	record := recorder(t, ws)

	head, err := p.Governance(ctx)
	require.NoError(t, err)
	assert.Nil(t, head, "a log with no governance write has no head")

	doc := json.RawMessage(`{"version":1,"recipe":{"name":"a"}}`)
	first := record(projector.GovernanceWrite(key, time.Now(), projector.Origin{By: "push"},
		projector.Governance{Document: doc, Settings: map[string]string{"converge_policy": "manual"}}))
	second := record(projector.GovernanceWrite(key, time.Now(), projector.Origin{By: "push"},
		projector.Governance{Document: doc, Base: first.ID}))

	head, err = p.Governance(ctx)
	require.NoError(t, err)
	require.NotNil(t, head)
	assert.Equal(t, second.ID, head.ID)
	assert.Equal(t, first.ID, head.Base)
	require.NoError(t, p.CatchUp(ctx), "a checkout applies a governance write to nothing")

	record(workspace.GateVerdict(key, time.Now(), []string{second.ID}))
	head, err = p.Governance(ctx)
	require.NoError(t, err)
	require.NotNil(t, head)
	assert.Equal(t, first.ID, head.ID, "a demoted write is no head")
	assert.Equal(t, map[string]string{"converge_policy": "manual"}, head.Settings)

	got, err := projector.GovernanceOf(ctx, ws, first)
	require.NoError(t, err)
	assert.Equal(t, head.Governance.Digest(), got.Digest())
}

// A governance write's digest names what it holds, whatever it was written
// over, and an empty settings map holds nothing.
func TestGovernanceDigest(t *testing.T) {
	doc := json.RawMessage(`{"version":1}`)
	a := projector.Governance{Document: doc, Base: "x"}
	b := projector.Governance{Document: doc, Settings: map[string]string{}}
	assert.Equal(t, a.Digest(), b.Digest())
	c := projector.Governance{Document: doc, Settings: map[string]string{"converge_policy": "manual"}}
	assert.NotEqual(t, a.Digest(), c.Digest())
}

// GovernanceObjects carries a write as a segment, with its steps in a blob
// once they pass BlobThreshold, and the venue reads the same write back.
func TestGovernanceObjects(t *testing.T) {
	_, ws, _ := open(t)
	ctx := t.Context()
	at := time.Now()
	for _, tc := range []struct {
		name  string
		doc   string
		blobs int
	}{
		{"a small write", `{"version":1}`, 0},
		{"a large write", `{"version":1,"recipe":{"name":"` + strings.Repeat("x", projector.BlobThreshold) + `"}}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := projector.Governance{Document: json.RawMessage(tc.doc), Settings: map[string]string{"translate_after": "written"}, Base: "b1"}
			id := workspace.NewOpID(at, "")
			op, objs, err := projector.GovernanceObjects(key, "w1", id, at, projector.Origin{By: "push"}, g)
			require.NoError(t, err)
			require.Len(t, objs, tc.blobs+1)
			segment := objs[len(objs)-1]
			assert.Equal(t, workspace.SegmentName("w1", id), segment.Name)
			ops, err := workspace.DecodeSegment(segment.Data, key)
			require.NoError(t, err)
			require.Len(t, ops, 1)
			assert.Equal(t, id, ops[0].ID)
			assert.Equal(t, workspace.BlobRefs(op), workspace.BlobRefs(ops[0]))
			for _, blob := range objs[:tc.blobs] {
				address, err := ws.PutBlob(ctx, blob.Data)
				require.NoError(t, err)
				assert.Equal(t, workspace.BlobObjectName(address), blob.Name)
			}
			got, err := projector.GovernanceOf(ctx, ws, ops[0])
			require.NoError(t, err)
			assert.Equal(t, g, got)
		})
	}
}
