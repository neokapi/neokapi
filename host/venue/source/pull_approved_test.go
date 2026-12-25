package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// writeFile gives the file name of the project the text body.
func (p *gateProject) writeFile(t *testing.T, name, body string) {
	t.Helper()
	path := filepath.Join(p.root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

// approve approves the Norwegian translation the file holds of the block "done"
// of msgs/en.json, as somebody at this checkout does.
func (p *gateProject) approve(t *testing.T) {
	t.Helper()
	approve(t, p.conn, "msgs/en.json", "done", "nb")
}

// approve records that ada approved the translation of one text of doc.
func approve(t *testing.T, c *Connector, doc, name string, language model.LocaleID) {
	t.Helper()
	key := model.EditionKey{Locale: language}
	svc, err := c.app.ChangeService(t.Context(), host.ChangeServiceOptions{Project: c.project.RecipePath(), SourceLocale: "en"})
	require.NoError(t, err)
	op := change.Op{Kind: change.KindDecide, Body: &change.Decide{Outcome: change.OutcomeEstablish}}
	_, err = svc.ReadEach(t.Context(), change.ReadRequest{Doc: doc, Editions: []model.EditionKey{key}}, func(b *model.Block, r change.BlockRead) error {
		if b.Name == name {
			op.At, op.IfMatch = r.Ref, r.Editions[string(language)].Rev
			op.At.Edition = key
		}
		return nil
	})
	require.NoError(t, err)
	res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{op}}, change.Actor{Kind: change.ActorPerson, Name: "ada"})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
}

// madeBy is the block "done" with a translation the server holds from origin.
func madeBy(origin model.Origin, target string) apiclient.SyncBlock {
	b := &model.Block{ID: "row-done", Name: "done", Translatable: true, SourceLocale: "en"}
	b.SetSourceText("Done")
	b.SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{
		Runs: []model.Run{model.TextR(target)}, Origin: origin, Derived: &model.Derivation{Rev: sourceRev("Done")},
	})
	return apiclient.BlockToSyncBlock(b, "msgs/en.json")
}

// A server that has a draft of a text keeps it when a push brings the approval
// of another wording. The file keeps the approved one until somebody decides on
// the draft, or the source changes.
func TestPull_KeepsAnApprovedTranslationOverADraft(t *testing.T) {
	const (
		approvedFile = `{"saved": "Lagret i {path}", "done": "Fullført"}`
		draftedFile  = `{"saved": "Lagret i {path}", "done": "Gjort"}`
	)
	draft := madeBy(model.Origin{Kind: model.OriginAI, Engine: "demo"}, "Gjort")
	earlier := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	page := func(d []venue.UnitDecision, bs ...apiclient.SyncBlock) apiclient.RichPullResponse {
		return apiclient.RichPullResponse{Blocks: bs, Decisions: d, DecisionsPosition: 1}
	}
	// checkout is a project whose file holds a translation typed by hand,
	// which somebody approved.
	checkout := func(t *testing.T, pages ...apiclient.RichPullResponse) *gateProject {
		t.Helper()
		p := newGateProject(t)
		p.writeFile(t, "msgs/nb.json", approvedFile+"\n")
		p.approve(t)
		p.feed = staleFeed(pages...)
		return p
	}
	kept := func(t *testing.T, p *gateProject, res *venueconn.PullResult) {
		t.Helper()
		require.Len(t, res.Held, 1)
		assert.Equal(t, venueconn.UnwrittenEdition{
			File: "msgs/nb.json", Block: "done", Language: "nb", Rule: venueconn.HeldApproved,
			Reason: `the file holds "Fullført", which somebody approved, and the server has "Gjort", which a machine made`,
		}, res.Held[0])
		assert.JSONEq(t, approvedFile, p.read(t, "msgs/nb.json"))
	}

	t.Run("on every pull, one from the start too", func(t *testing.T) {
		p := checkout(t, page(nil, savedBlock(), draft), page(nil), page(nil, savedBlock(), draft))
		kept(t, p, pullNb(t, p))
		kept(t, p, pullNb(t, p))
		res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, Force: true})
		require.NoError(t, err)
		kept(t, p, res)

		sent, err := p.conn.projectDecisions(t.Context())
		require.NoError(t, err)
		require.Len(t, sent, 1)
		assert.Equal(t, model.RunsRevision(model.Variant("nb"), []model.Run{model.TextR("Fullført")}), sent[0].Revision, "the push still sends the approval")
	})

	t.Run("until somebody approves the draft", func(t *testing.T) {
		p := checkout(t, page(nil, savedBlock(), draft), page([]venue.UnitDecision{approvedDone("Gjort", "Done", later)}))
		kept(t, p, pullNb(t, p))
		assert.Empty(t, pullNb(t, p).Held)
		assert.JSONEq(t, draftedFile, p.read(t, "msgs/nb.json"))
	})

	t.Run("though somebody approved the draft before it", func(t *testing.T) {
		p := checkout(t, page([]venue.UnitDecision{approvedDone("Gjort", "Done", earlier)}, savedBlock(), draft))
		kept(t, p, pullNb(t, p))
	})

	t.Run("in a checkout that has the approval from the server", func(t *testing.T) {
		p := newGateProject(t)
		p.writeFile(t, "msgs/nb.json", approvedFile+"\n")
		p.feed = staleFeed(page([]venue.UnitDecision{approvedDone("Fullført", "Done", earlier)}, savedBlock(), draft))
		kept(t, p, pullNb(t, p))
	})

	written := func(t *testing.T, p *gateProject, want string) {
		t.Helper()
		assert.Empty(t, pullNb(t, p).Held)
		assert.JSONEq(t, want, p.read(t, "msgs/nb.json"))
	}

	t.Run("not one of an earlier source", func(t *testing.T) {
		p := newGateProject(t)
		p.writeFile(t, "msgs/en.json", `{"saved": "Saved to {path}", "done": "Finished"}`+"\n")
		p.writeFile(t, "msgs/nb.json", approvedFile+"\n")
		p.approve(t)
		p.writeFile(t, "msgs/en.json", `{"saved": "Saved to {path}", "done": "Done"}`+"\n")
		p.feed = staleFeed(page(nil, savedBlock(), draft))
		written(t, p, draftedFile)
	})

	t.Run("not one the file no longer holds", func(t *testing.T) {
		p := checkout(t, page(nil, savedBlock(), draft))
		p.writeFile(t, "msgs/nb.json", `{"saved": "Lagret i {path}", "done": "Avsluttet"}`+"\n")
		written(t, p, draftedFile)
	})

	t.Run("with nothing to report when the draft has the same words", func(t *testing.T) {
		p := checkout(t, page(nil, savedBlock(), madeBy(model.Origin{Kind: model.OriginAI}, "Fullført")))
		written(t, p, approvedFile)
	})

	t.Run("not over a release", func(t *testing.T) {
		p := checkout(t)
		p.tagged["v1"] = []apiclient.SyncBlock{savedBlock(), draft}
		res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, At: "v1"})
		require.NoError(t, err)
		assert.Empty(t, res.Held)
		assert.JSONEq(t, draftedFile, p.read(t, "msgs/nb.json"))
	})

	// A run made it, or somebody wrote it, or nothing says who did.
	for name, tc := range map[string]struct {
		origin model.Origin
		keeps  bool
	}{
		"a translation engine":  {model.Origin{Kind: model.OriginMT}, true},
		"the content memory":    {model.Origin{Kind: model.OriginMemory, Tool: "recycle"}, true},
		"a tool without a kind": {model.Origin{Tool: "pseudo-translate"}, true},
		"a person":              {model.Origin{Kind: model.OriginHuman}, false},
		"an agent":              {model.Origin{Kind: model.OriginAgent}, false},
		"nobody known":          {model.Origin{}, false},
	} {
		t.Run("made by "+name, func(t *testing.T) {
			p := checkout(t, page(nil, savedBlock(), madeBy(tc.origin, "Gjort")))
			if tc.keeps {
				kept(t, p, pullNb(t, p))
				return
			}
			written(t, p, draftedFile)
		})
	}
}
