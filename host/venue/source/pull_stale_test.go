package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// doneBlock is the block "done" of msgs/en.json as the server holds it: its
// source, its Norwegian translation, and the source the server's draft was
// made from ("" for a translation the server knows no source of).
func doneBlock(source, target, madeFrom string) apiclient.SyncBlock {
	b := &model.Block{ID: "row-done", Name: "done", Translatable: true, SourceLocale: "en"}
	b.SetSourceText(source)
	ed := model.Edition{Runs: []model.Run{model.TextR(target)}}
	if madeFrom != "" {
		ed.Derived = &model.Derivation{Rev: sourceRev(madeFrom)}
	}
	b.SetTargetEdition(model.EditionKey{Locale: "nb"}, ed)
	return apiclient.BlockToSyncBlock(b, "msgs/en.json")
}

// savedBlock is the other block of msgs/en.json, translated from the source
// the checkout holds.
func savedBlock() apiclient.SyncBlock {
	b := &model.Block{ID: "row-saved", Name: "saved", Translatable: true, SourceLocale: "en"}
	b.SetSourceText("Saved to {path}")
	b.SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{
		Runs: []model.Run{model.TextR("Lagret i {path}")}, Derived: &model.Derivation{Rev: sourceRev("Saved to {path}")},
	})
	return apiclient.BlockToSyncBlock(b, "msgs/en.json")
}

// approvedDone is the server's record of a person's approval of target for a
// source.
func approvedDone(target, source, at string) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName: "msgs/en.json", Unit: "done", Variant: "nb", Status: string(model.TargetStatusEstablished), ReviewState: "approved",
		Basis: sourceRev(source), Revision: model.RunsRevision(model.Variant("nb"), []model.Run{model.TextR(target)}),
		DecidedBy: "reviewer@example.test", Updated: at,
	}
}

// staleFeed serves one page per pull, each at the next position.
func staleFeed(pages ...apiclient.RichPullResponse) func(string) apiclient.RichPullResponse {
	next := 0
	return func(string) apiclient.RichPullResponse {
		if next == len(pages) {
			return apiclient.RichPullResponse{Cursor: int64(len(pages))}
		}
		next++
		page := pages[next-1]
		page.Cursor = int64(next)
		return page
	}
}

func pullNb(t *testing.T, p *gateProject) *venueconn.PullResult {
	t.Helper()
	res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
	require.NoError(t, err)
	assert.Empty(t, res.Unwritten)
	return res
}

// TestPull_HoldsATranslationTheServerMadeFromAnEarlierSource pins what a pull
// writes between an edit of a sentence and its new draft: the server still
// holds the translation of the sentence that stood there, and the pull leaves
// it out.
func TestPull_HoldsATranslationTheServerMadeFromAnEarlierSource(t *testing.T) {
	blocks := func(bs ...apiclient.SyncBlock) apiclient.RichPullResponse {
		return apiclient.RichPullResponse{Blocks: bs}
	}
	held := func(t *testing.T, res *venueconn.PullResult) {
		t.Helper()
		require.Len(t, res.Held, 1)
		assert.Equal(t, venueconn.UnwrittenEdition{
			File: "msgs/nb.json", Block: "done", Language: "nb", Rule: venueconn.HeldStale, Reason: res.Held[0].Reason,
		}, res.Held[0])
		assert.Contains(t, res.Held[0].Reason, `than "Done"`)
		require.NoError(t, venueconn.UnwrittenError(res.Unwritten, true), "a translation that lags behind is no error")
	}

	t.Run("a new file gets the source, and the next draft without --force", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(
			blocks(savedBlock(), doneBlock("Done", "Slett alt", "Delete all")),
			blocks(),
			blocks(doneBlock("Done", "Ferdig", "Done")),
		)
		held(t, pullNb(t, p))
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Done"}`, p.read(t, "msgs/nb.json"))

		held(t, pullNb(t, p))

		res := pullNb(t, p)
		assert.Empty(t, res.Held)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a file keeps the translation it holds, of the earlier source too", func(t *testing.T) {
		p := newGateProject(t)
		source := filepath.Join(p.root, "msgs", "en.json")
		require.NoError(t, os.WriteFile(source, []byte(`{"saved": "Saved to {path}", "done": "Delete all"}`+"\n"), 0o644))
		p.feed = staleFeed(
			blocks(savedBlock(), doneBlock("Delete all", "Slett alt", "Delete all")),
			blocks(doneBlock("Done", "Slett alle", "Delete all")),
		)
		assert.Empty(t, pullNb(t, p).Held)
		require.NoError(t, os.WriteFile(source, []byte(`{"saved": "Saved to {path}", "done": "Done"}`+"\n"), 0o644))

		held(t, pullNb(t, p))
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Slett alt"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a file that has the same words needs no report", func(t *testing.T) {
		for name, target := range map[string]string{"msgs/nb.json": "", "out/nb.yaml": "out/{lang}.yaml"} {
			t.Run(name, func(t *testing.T) {
				p := newGateProject(t)
				if target != "" {
					p = newGateProject(t, coreproj.Collection{Path: "msgs/en.json", Target: target})
					p.conn.project.Recipe.Collections = p.conn.project.Recipe.Collections[1:]
				}
				source := filepath.Join(p.root, "msgs", "en.json")
				require.NoError(t, os.WriteFile(source, []byte(`{"saved": "Saved to {path}", "done": "Delete all"}`+"\n"), 0o644))
				p.feed = staleFeed(
					blocks(savedBlock(), doneBlock("Delete all", "Slett alt", "Delete all")),
					blocks(doneBlock("Done", "Slett alt", "Delete all")),
					blocks(),
					blocks(doneBlock("Done", "Ferdig", "Done")),
				)
				assert.Empty(t, pullNb(t, p).Held)
				before := p.read(t, name)
				require.NoError(t, os.WriteFile(source, []byte(`{"saved": "Saved to {path}", "done": "Done"}`+"\n"), 0o644))

				for range 2 {
					assert.Empty(t, pullNb(t, p).Held)
					assert.Equal(t, before, p.read(t, name))
				}
				assert.Empty(t, pullNb(t, p).Held)
				assert.Contains(t, p.read(t, name), "Ferdig")
			})
		}
	})

	t.Run("a translation with no recorded source is written", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(blocks(savedBlock(), doneBlock("Done", "Slett alt", "")))
		assert.Empty(t, pullNb(t, p).Held)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Slett alt"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a person's new translation takes the place of a held one", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(
			blocks(savedBlock(), doneBlock("Done", "Slett alt", "Delete all")),
			blocks(doneBlock("Done", "Ferdig", "")),
		)
		held(t, pullNb(t, p))
		assert.Empty(t, pullNb(t, p).Held, "the record of the held translation says nothing about the new one")
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a release tag holds it back as well", func(t *testing.T) {
		p := newGateProject(t)
		p.tagged["v1"] = []apiclient.SyncBlock{savedBlock(), doneBlock("Done", "Slett alt", "Delete all")}
		res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, At: "v1"})
		require.NoError(t, err)
		held(t, res)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Done"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a release tag is not judged by what the project recorded since", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock()},
			Decisions: []venue.UnitDecision{approvedDone("Slett alt", "Delete all", "2026-12-20T10:00:00Z")}, DecisionsPosition: 1})
		p.tagged["v1"] = []apiclient.SyncBlock{savedBlock(), doneBlock("Done", "Slett alt", "")}
		pullNb(t, p)
		res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, At: "v1"})
		require.NoError(t, err)
		assert.Empty(t, res.Held)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Slett alt"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("the last known translations hold it back as well", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(blocks(savedBlock(), doneBlock("Done", "Slett alt", "Delete all")))
		held(t, pullNb(t, p))
		p.down.Store(true)
		res := pullNb(t, p)
		assert.Equal(t, venueconn.LevelLastKnown, res.Level)
		held(t, res)
	})

	t.Run("a file in another format gets the source", func(t *testing.T) {
		p := newGateProject(t, coreproj.Collection{Path: "msgs/en.json", Target: "out/{lang}.yaml"})
		p.conn.project.Recipe.Collections = p.conn.project.Recipe.Collections[1:]
		p.feed = staleFeed(blocks(savedBlock(), doneBlock("Done", "Slett alt", "Delete all")))
		res := pullNb(t, p)
		require.Len(t, res.Held, 1)
		assert.Equal(t, venueconn.HeldStale, res.Held[0].Rule)
		assert.YAMLEq(t, "saved: Lagret i {path}\ndone: Done\n", p.read(t, "out/nb.yaml"))
	})
}

// TestPull_WritesATranslationApprovedAgainAfterItsSourceChanged pins that an
// approval for the source as it is now settles a translation made from an
// earlier one: a person read "Done." and kept the translation of "Done", in
// this pull or in one before it.
func TestPull_WritesATranslationApprovedAgainAfterItsSourceChanged(t *testing.T) {
	const at = "2026-12-20T10:00:00Z"
	inTheFile := func(t *testing.T, p *gateProject) {
		t.Helper()
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	}
	open := func(t *testing.T) *gateProject {
		p := newGateProject(t)
		require.NoError(t, os.WriteFile(filepath.Join(p.root, "msgs", "en.json"), []byte(`{"saved": "Saved to {path}", "done": "Done."}`+"\n"), 0o644))
		return p
	}
	block := doneBlock("Done.", "Ferdig", "Done")

	t.Run("the approval comes with it", func(t *testing.T) {
		p := open(t)
		p.feed = staleFeed(apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), block},
			Decisions: []venue.UnitDecision{approvedDone("Ferdig", "Done.", at)}, DecisionsPosition: 1})
		assert.Empty(t, pullNb(t, p).Held)
		inTheFile(t, p)
	})

	t.Run("the approval comes after it", func(t *testing.T) {
		p := open(t)
		p.feed = staleFeed(
			apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), block}},
			apiclient.RichPullResponse{Decisions: []venue.UnitDecision{approvedDone("Ferdig", "Done.", at)}, DecisionsPosition: 2},
		)
		require.Len(t, pullNb(t, p).Held, 1)
		assert.Empty(t, pullNb(t, p).Held)
		inTheFile(t, p)
	})

	t.Run("an earlier pull brought the approval", func(t *testing.T) {
		p := open(t)
		p.feed = staleFeed(
			apiclient.RichPullResponse{Decisions: []venue.UnitDecision{approvedDone("Ferdig", "Done.", at)}, DecisionsPosition: 1},
			apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), block}, DecisionsPosition: 1},
		)
		pullNb(t, p)
		assert.Empty(t, pullNb(t, p).Held)
		inTheFile(t, p)
	})

	t.Run("the server marks it established and the pull knows no approval", func(t *testing.T) {
		p := open(t)
		established := &model.Block{ID: "row-done", Name: "done", Translatable: true, SourceLocale: "en"}
		established.SetSourceText("Done.")
		established.SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{
			Runs: []model.Run{model.TextR("Ferdig")}, Status: model.Status(model.TargetStatusEstablished),
			Derived: &model.Derivation{Rev: sourceRev("Done")},
		})
		p.feed = staleFeed(apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), apiclient.BlockToSyncBlock(established, "msgs/en.json")}})
		assert.Empty(t, pullNb(t, p).Held)
		inTheFile(t, p)
	})

	t.Run("an approval of the earlier source settles nothing", func(t *testing.T) {
		p := open(t)
		p.feed = staleFeed(apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), block},
			Decisions: []venue.UnitDecision{approvedDone("Ferdig", "Done", at)}, DecisionsPosition: 1})
		require.Len(t, pullNb(t, p).Held, 1)
	})

	t.Run("a rejection for the source as it is now settles nothing", func(t *testing.T) {
		p := open(t)
		rejected := approvedDone("Ferdig", "Done.", at)
		rejected.ReviewState, rejected.Status = "rejected", string(model.TargetStatusDraft)
		p.feed = staleFeed(apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), block},
			Decisions: []venue.UnitDecision{rejected}, DecisionsPosition: 1})
		require.Len(t, pullNb(t, p).Held, 1)
	})

	// A translation somebody imported records no source of its own. Its
	// approval names one, in this pull or in one before it.
	t.Run("only an earlier approval names the source", func(t *testing.T) {
		p := open(t)
		imported := doneBlock("Done.", "Ferdig", "")
		p.feed = staleFeed(
			apiclient.RichPullResponse{Decisions: []venue.UnitDecision{approvedDone("Ferdig", "Done", at)}, DecisionsPosition: 1},
			apiclient.RichPullResponse{Blocks: []apiclient.SyncBlock{savedBlock(), imported}, DecisionsPosition: 1},
		)
		pullNb(t, p)
		require.Len(t, pullNb(t, p).Held, 1)
	})
}

// TestPull_HoldsATranslationAReviewerRejected pins that a pull writes no
// wording whose latest decision is a rejection, and the next wording again.
func TestPull_HoldsATranslationAReviewerRejected(t *testing.T) {
	const at, later = "2026-12-20T10:00:00Z", "2026-12-21T10:00:00Z"
	verdict := func(state, target, when string) venue.UnitDecision {
		d := approvedDone(target, "Done", when)
		d.ReviewState = state
		if state != venue.ReviewStateApproved {
			d.Status = string(model.TargetStatusDraft)
		}
		return d
	}
	page := func(d []venue.UnitDecision, bs ...apiclient.SyncBlock) apiclient.RichPullResponse {
		return apiclient.RichPullResponse{Blocks: bs, Decisions: d, DecisionsPosition: 1}
	}
	drafted := doneBlock("Done", "Gjort", "Done")
	rejection := []venue.UnitDecision{verdict(venue.ReviewStateRejected, "Gjort", at)}
	held := func(t *testing.T, res *venueconn.PullResult) {
		t.Helper()
		require.Len(t, res.Held, 1)
		assert.Equal(t, venueconn.HeldRejected, res.Held[0].Rule)
		assert.Equal(t, `a reviewer rejected "Gjort" as the translation of "Done", and the server has no newer translation`, res.Held[0].Reason)
	}
	const withSource, withDraft = `{"saved": "Lagret i {path}", "done": "Done"}`, `{"saved": "Lagret i {path}", "done": "Gjort"}`

	t.Run("a new file gets the source, and the next wording after it", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(page(rejection, savedBlock(), drafted), page(nil, doneBlock("Done", "Ferdig", "Done")))
		held(t, pullNb(t, p))
		assert.JSONEq(t, withSource, p.read(t, "msgs/nb.json"))
		assert.Empty(t, pullNb(t, p).Held)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("an earlier pull brought the rejection", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(page(rejection, savedBlock()), page(nil, drafted))
		pullNb(t, p)
		held(t, pullNb(t, p))
		assert.JSONEq(t, withSource, p.read(t, "msgs/nb.json"))
	})

	t.Run("a file that held the wording keeps it", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(page(nil, savedBlock(), drafted), page(rejection, drafted))
		assert.Empty(t, pullNb(t, p).Held)
		held(t, pullNb(t, p))
		assert.JSONEq(t, withDraft, p.read(t, "msgs/nb.json"))
	})

	t.Run("a rejection names no wording until another is written", func(t *testing.T) {
		p := newGateProject(t)
		bare := rejection[0]
		bare.Revision, bare.Basis = "", ""
		p.feed = staleFeed(page([]venue.UnitDecision{bare}, savedBlock(), drafted), page(nil, drafted),
			page(rejection, doneBlock("Done", "Ferdig", "Done")))
		for range 2 {
			res := pullNb(t, p)
			require.Len(t, res.Held, 1)
			assert.Equal(t, venueconn.HeldRejected, res.Held[0].Rule)
			assert.Equal(t, `a reviewer rejected a translation of "Done", and the server has no record of whether it was "Gjort"`, res.Held[0].Reason)
			assert.JSONEq(t, withSource, p.read(t, "msgs/nb.json"))
		}
		// The record says which text it is filed on, and a push does not.
		st, err := p.conn.workingStore(t.Context())
		require.NoError(t, err)
		records, err := st.All(t.Context())
		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, state.SourceHash("Done"), records[0].ContentHash)
		sent, err := p.conn.projectDecisions(t.Context())
		require.NoError(t, err)
		require.Len(t, sent, 1)
		assert.Empty(t, sent[0].Basis)
		assert.Empty(t, sent[0].Revision)

		assert.Empty(t, pullNb(t, p).Held)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	for name, state := range map[string]string{"approved after it": venue.ReviewStateApproved, "taken back": ""} {
		t.Run(name, func(t *testing.T) {
			p := newGateProject(t)
			p.feed = staleFeed(page(rejection, savedBlock(), drafted), page([]venue.UnitDecision{verdict(state, "Gjort", later)}))
			held(t, pullNb(t, p))
			assert.Empty(t, pullNb(t, p).Held)
			assert.JSONEq(t, withDraft, p.read(t, "msgs/nb.json"))
		})
	}

	t.Run("a release keeps the translations it was made with", func(t *testing.T) {
		p := newGateProject(t)
		p.feed = staleFeed(page(rejection, savedBlock()))
		p.tagged["v1"] = []apiclient.SyncBlock{savedBlock(), drafted}
		pullNb(t, p)
		res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, At: "v1"})
		require.NoError(t, err)
		assert.Empty(t, res.Held)
		assert.JSONEq(t, withDraft, p.read(t, "msgs/nb.json"))
	})
}
