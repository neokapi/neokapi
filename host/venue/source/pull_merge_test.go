package source

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// storeDraft puts a draft of the text "done" into the block store, as a run
// before the pull did.
func (p *gateProject) storeDraft(t *testing.T, text string) {
	t.Helper()
	svc, err := p.conn.app.ChangeService(t.Context(), host.ChangeServiceOptions{Project: p.conn.project.RecipePath(), SourceLocale: "en"})
	require.NoError(t, err)
	var key string
	_, err = svc.ReadEach(t.Context(), change.ReadRequest{Doc: "msgs/en.json"}, func(b *model.Block, _ change.BlockRead) error {
		if b.Name == "done" {
			key = blockstore.StoreKey("msgs/en.json", b.ID, b.SourceText())
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, key)
	payload, err := json.Marshal(blockstore.TargetOverlay{Text: text, Status: string(model.TargetStatusDraft), Source: blockstore.SourceStamp("Done")})
	require.NoError(t, err)
	db, err := p.conn.app.ProjectDB(t.Context(), p.root)
	require.NoError(t, err)
	sess, err := db.BlocksAutocommit().Begin(t.Context())
	require.NoError(t, err)
	require.NoError(t, sess.PutOverlay(blockstore.Overlay{Kind: blockstore.TargetOverlayKind("nb"), BlockHash: key, Payload: payload}))
	require.NoError(t, sess.Commit())
}

// merge runs `kapi merge` and returns its report.
func (p *gateProject) merge(t *testing.T) output.MergeStoreOutput {
	t.Helper()
	cmd := host.NewEnvCommand(t.Context(), "merge")
	host.AddProjectFlag(cmd)
	cmd.Flags().String("output-format", "json", "")
	cmd.Flags().Bool("no-memory-update", false, "")
	require.NoError(t, cmd.Flags().Set("project", p.conn.project.RecipePath()))
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	require.NoError(t, p.conn.app.MergeFromProjectStore(cmd), stderr.String())
	var out output.MergeStoreOutput
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &out), stdout.String())
	return out
}

// A stored draft does not replace a translation that a pull brought when a person
// or an agent wrote it on the server, or somebody approved it there. A draft that
// a run made on the server is replaced, as one made here is, and so is one whose
// maker the server does not state.
func TestMerge_LeavesAPulledTranslationThatWasWrittenOrApproved(t *testing.T) {
	const (
		pulledFile  = `{"saved": "Lagret i {path}", "done": "Fullført"}`
		draftedFile = `{"saved": "Lagret i {path}", "done": "Gjort"}`
	)
	approved := []venue.UnitDecision{approvedDone("Fullført", "Done", time.Now().UTC().Format(time.RFC3339))}
	for name, tc := range map[string]struct {
		origin    model.Origin
		decisions []venue.UnitDecision
		want      string
		left      int
	}{
		"a person wrote it, and it is approved": {model.Origin{Kind: model.OriginHuman}, approved, pulledFile, 1},
		"a run made it, and it is approved":     {model.Origin{Kind: model.OriginAI}, approved, pulledFile, 1},
		"a person wrote it":                     {model.Origin{Kind: model.OriginHuman}, nil, pulledFile, 1},
		"an agent wrote it":                     {model.Origin{Kind: model.OriginAgent, Engine: "claude"}, nil, pulledFile, 1},
		"the server does not state who made it": {model.Origin{}, nil, draftedFile, 0},
		"a run made it":                         {model.Origin{Kind: model.OriginAI}, nil, draftedFile, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := newGateProject(t)
			p.storeDraft(t, "Gjort")
			p.feed = staleFeed(apiclient.RichPullResponse{
				Blocks:    []apiclient.SyncBlock{savedBlock(), madeBy(tc.origin, "Fullført")},
				Decisions: tc.decisions, DecisionsPosition: 1,
			})
			assert.Empty(t, pullNb(t, p).Held)
			require.JSONEq(t, pulledFile, p.read(t, "msgs/nb.json"))

			out := p.merge(t)
			assert.JSONEq(t, tc.want, p.read(t, "msgs/nb.json"))
			assert.Equal(t, tc.left, out.LeftAsWritten)
			assert.Zero(t, out.ReplacedEdits, "no edit was replaced")
		})
	}
}
