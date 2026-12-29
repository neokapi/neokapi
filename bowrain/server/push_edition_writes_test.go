package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// The server half of the edition writes a push carries beside its decisions:
// the real client against the real server, and the worker landing each push in
// PostgreSQL with the review authority a deployed worker resolves permissions
// and the workspace policy through. The client half (what a checkout reads
// from its block history and sends) is tested in host/venue/source.

// drainWithAuthority processes every queued push as a deployed worker does.
func drainWithAuthority(t *testing.T, srv *Server) {
	t.Helper()
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		jobID, ack, _, err := srv.JobQueue.Dequeue(ctx)
		cancel()
		if err != nil || jobID == "" {
			return
		}
		deps := &jobs.WorkerDeps{
			JobStore: srv.JobStore, ContentStore: srv.ContentStore, BlobStore: srv.BlobStore, Queue: srv.JobQueue,
			ReviewAuthority: auth.NewReviewAuthority(srv.AuthStore),
		}
		require.NoError(t, jobs.ProcessSyncPushJobForTest(t.Context(), deps, jobID))
		ack()
	}
}

// catalog is the source document a checkout pushes: one block per key.
func catalog(texts map[string]string) map[string][]*model.Block {
	var blocks []*model.Block
	for _, key := range []string{"greeting", "farewell", "title"} {
		text, ok := texts[key]
		if !ok {
			continue
		}
		b := &model.Block{ID: key, Name: key, Translatable: true}
		b.SetSourceText(text)
		blocks = append(blocks, b)
	}
	return map[string][]*model.Block{"locales/en.json": blocks}
}

var catalogItems = []apiclient.ItemMeta{{Name: "locales/en.json", Format: "json"}}

// produced is a run's write of the Norwegian translation of unit, made from
// source.
func produced(unit, source string) venue.EditionWrite {
	return venue.EditionWrite{
		ItemName: "locales/en.json", Unit: unit, Variant: "nb", Revision: "r:" + unit + "-nb",
		Basis: enSourceRevision(source), Writer: venue.WriterTool, Origin: "flow:pseudo",
	}
}

func nbTallyOf(t *testing.T, srv *Server, pid string) platstore.DecisionBasisTally {
	t.Helper()
	ds, ok := srv.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	tallies, err := ds.TallyDecisionBasis(t.Context(), pid, "main")
	require.NoError(t, err)
	var out platstore.DecisionBasisTally
	for _, tl := range tallies {
		if tl.Variant == "nb" {
			out.Stale += tl.Stale
			out.BasisUnknown += tl.BasisUnknown
			out.Owed += tl.Owed
		}
	}
	return out
}

func nbLedger(t *testing.T, srv *Server, pid string) map[string]venue.UnitDecision {
	t.Helper()
	ds, ok := srv.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	records, err := ds.ListUnitDecisions(t.Context(), pid, "main")
	require.NoError(t, err)
	out := map[string]venue.UnitDecision{}
	for _, d := range records {
		if d.Variant == "nb" {
			out[d.Unit] = d
		}
	}
	return out
}

// nbDerivations maps each unit of item to the derivation its Norwegian
// translation records, nil for a translation that records none. A unit with
// no Norwegian translation is absent.
func nbDerivations(t *testing.T, srv *Server, pid, item string) map[string]*model.Derivation {
	t.Helper()
	stored, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: item})
	require.NoError(t, err)
	out := map[string]*model.Derivation{}
	for _, row := range stored {
		e, ok := row.Block.Edition(model.EditionKey{Locale: "nb"})
		if !ok {
			continue
		}
		out[row.SourceID] = e.Derived
	}
	return out
}

// A translation a run on a checkout produced reaches the server through the
// push with the basis the run recorded on its edition, and the server grades
// it stale once its source moves, as it grades a draft of its own.
func TestSyncPush_GradesALocalRunsTranslationsAgainstTheirSource(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
	ctx := context.Background()

	// kapi up wrote both translations on the checkout; the push carries them
	// and how they were written.
	blocks := catalog(map[string]string{"greeting": "Hello world", "farewell": "Goodbye now"})
	nb := model.EditionKey{Locale: "nb"}
	var writes []venue.EditionWrite
	for _, b := range blocks["locales/en.json"] {
		b.SetTargetText("nb", "nb:"+b.ID)
		w := produced(b.ID, b.SourceText())
		w.Revision = model.EditionRevision(b, nb)
		writes = append(writes, w)
	}
	_, err := client.Push(ctx, blocks, catalogItems, nil, nil, apiclient.CarryEditionWrites(writes))
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	derived := nbDerivations(t, srv, pid, "locales/en.json")
	require.Len(t, derived, 2, "the venue holds each translation the run produced")
	for unit, d := range derived {
		require.NotNil(t, d, "%s: the translation records the source it was made from", unit)
	}
	assert.Equal(t, enSourceRevision("Hello world"), derived["greeting"].Rev)
	assert.Empty(t, nbLedger(t, srv, pid), "the run decided nothing, and the ledger holds decisions")
	assert.Zero(t, nbTallyOf(t, srv, pid).Stale)

	// The source of one moves on the server.
	_, err = client.Push(ctx, catalog(map[string]string{"farewell": "Goodbye for now"}), catalogItems, nil, nil)
	require.NoError(t, err)
	drainWithAuthority(t, srv)
	assert.Equal(t, 1, nbTallyOf(t, srv, pid).Stale,
		"the translation the local run made of the old wording reads stale")
}

// Separation of duties holds a reviewer to the translations they wrote, by
// whichever surface they wrote them, and to the ones they brought in. A push
// says, beside the approvals it carries, which translations the pusher wrote
// by hand. A revision the venue never held is the pusher's to answer for
// whatever the push declares, so under a workspace policy that blocks it an
// approval of a translation the pusher's own run produced is not accepted
// either: what a push says about how a translation was written is the
// client's declaration.
func TestSyncPush_RefusesAnApprovalOfTheTranslationThePusherWrote(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	require.NoError(t, srv.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
	ctx := context.Background()

	blocks := catalog(map[string]string{"greeting": "Hello world", "farewell": "Goodbye now", "title": "Welcome"})
	// The venue knows the title by a key of its own, and a push names it by
	// that key in its decisions and its writes alike.
	blocks["locales/en.json"][2].Key = "u-title"
	_, err := client.Push(ctx, blocks, catalogItems, nil, nil)
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	approval := func(unit, source, target string) venue.UnitDecision {
		return venue.UnitDecision{
			ItemName: "locales/en.json", Unit: unit, Variant: "nb",
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Revision: textRevision("nb", target), Basis: enSourceRevision(source),
			Updated: time.Now().UTC().Format(time.RFC3339),
		}
	}
	byHand := func(unit, origin string) venue.EditionWrite {
		return venue.EditionWrite{ItemName: "locales/en.json", Unit: unit, Variant: "nb", Revision: "r:" + unit,
			Writer: venue.WriterPerson, Origin: origin}
	}
	resp, err := client.Push(ctx, map[string][]*model.Block{}, nil, nil, []venue.UnitDecision{
		approval("greeting", "Hello world", "Hei, verden"),
		approval("farewell", "Goodbye now", "Ha det"),
		approval("u-title", "Welcome", "Velkommen"),
	}, apiclient.CarryEditionWrites([]venue.EditionWrite{
		byHand("greeting", "apply"), produced("farewell", "Goodbye now"), byHand("u-title", "desktop"),
	}))
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	status, err := client.PushStatus(ctx, resp.PushID)
	require.NoError(t, err)
	require.NotNil(t, status.Governance, "the server reports the approvals it did not accept")
	refused := map[string]string{}
	for _, u := range status.Governance.Units {
		refused[u.Unit] = u.Reason
	}
	assert.Equal(t, venue.RefusedSeparationOfDuties, refused["greeting"], "the pusher wrote it in kapi apply")
	assert.Equal(t, venue.RefusedSeparationOfDuties, refused["u-title"], "the pusher wrote it in Kapi Desktop")
	assert.Equal(t, venue.RefusedSeparationOfDuties, refused["farewell"],
		"the pusher's run produced it, and the venue never held it, so the pusher answers for it")

	records := nbLedger(t, srv, pid)
	assert.Empty(t, records["greeting"].ReviewState)
	assert.Empty(t, records["u-title"].ReviewState)
	assert.Empty(t, records["farewell"].ReviewState)
}

// bilingualXLIFF is a bilingual document whose translations carry inline codes:
// paired formatting and a placeholder, which a push carries as runs.
const bilingualXLIFF = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
<file original="messages" source-language="en" target-language="nb" datatype="plaintext"><body>
<trans-unit id="welcome"><source>Welcome to <g id="1">the shop</g>, <x id="2"/>!</source><target>Velkommen til <g id="1">butikken</g>, <x id="2"/>!</target></trans-unit>
<trans-unit id="close"><source>Close</source><target>Lukk</target></trans-unit>
</body></file>
</xliff>
`

// readBilingual reads bilingualXLIFF through the format's reader, as a
// checkout's read does.
func readBilingual(t *testing.T) []*model.Block {
	t.Helper()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	path := filepath.Join(t.TempDir(), "messages.xlf")
	require.NoError(t, os.WriteFile(path, []byte(bilingualXLIFF), 0o644))
	reader, err := reg.NewReader("xliff")
	require.NoError(t, err)
	defer reader.Close()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, reader.Open(t.Context(), &model.RawDocument{URI: path, FormatID: "xliff", Reader: f}))
	var blocks []*model.Block
	for pr := range reader.Read(t.Context()) {
		require.NoError(t, pr.Error)
		if b, ok := pr.Part.Resource.(*model.Block); ok && pr.Part.Type == model.PartBlock && b.HasTarget("nb") {
			blocks = append(blocks, b)
		}
	}
	require.Len(t, blocks, 2)
	return blocks
}

// A person corrects a translation in Bowrain, and may approve it. Then its
// original changes, in Bowrain or in the project's file, which can have the same
// words in the translation without a writer. The correction stays the person's: it is
// stale, it waits in Review, and no run owes it a new draft. A translation that
// the file brings in other words has no known writer.
func TestSyncPush_KeepsWhoCorrectedATranslationInBowrain(t *testing.T) {
	nb := model.EditionKey{Locale: "nb"}
	tests := []struct {
		name string
		// inBowrain is the new original that somebody writes in Bowrain.
		inBowrain string
		// pushes are the originals and translations of the greeting that the
		// project's file has, one push each.
		pushes [][2]string
		// text and kind are the translation at the end and its writer.
		text, kind string
		stale      int
	}{
		{name: "the same words", pushes: [][2]string{{"Hello", "Hallo"}}, text: "Hallo", kind: model.OriginHuman},
		{name: "the original changed in Bowrain", inBowrain: "Hello there", text: "Hallo", kind: model.OriginHuman, stale: 1},
		{name: "the original changed", pushes: [][2]string{{"Hello there", ""}}, text: "Hallo", kind: model.OriginHuman, stale: 1},
		{name: "the original changed beside the same words", pushes: [][2]string{{"Hello there", "Hallo"}}, text: "Hallo", kind: model.OriginHuman, stale: 1},
		{name: "the original changed later", pushes: [][2]string{{"Hello", "Hallo"}, {"Hello there", "Hallo"}}, text: "Hallo", kind: model.OriginHuman, stale: 1},
		{name: "other words", pushes: [][2]string{{"Hello", "Heisann"}}, text: "Heisann"},
	}
	for _, tc := range tests {
		for _, approved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, approved %t", tc.name, approved), func(t *testing.T) {
				srv, token := newTestServer(t)
				pid := createProject(t, srv, token)
				ts := httptest.NewServer(srv.GetEcho())
				defer ts.Close()
				client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
				push := func(source, nbText string) {
					t.Helper()
					blocks := catalog(map[string]string{"greeting": source})
					if nbText != "" {
						blocks["locales/en.json"][0].SetTargetText("nb", nbText)
					}
					_, err := client.Push(t.Context(), blocks, catalogItems, nil, nil)
					require.NoError(t, err)
					drainWithAuthority(t, srv)
				}
				held := func() *venue.StoredBlock {
					t.Helper()
					rows, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "locales/en.json"})
					require.NoError(t, err)
					require.Len(t, rows, 1)
					return rows[0]
				}
				send := func(op change.Op) {
					t.Helper()
					status, res := postChanges(t, srv, token, pid, op)
					require.Equal(t, http.StatusOK, status, "%+v", res.Ops)
				}

				push("Hello", "Hei")
				translation := at("locales/en.json", held().ID, "nb")
				send(setText(translation, model.EditionRevision(held().Block, nb), "Hallo"))
				if approved {
					send(decide(translation, model.EditionRevision(held().Block, nb), change.OutcomeEstablish))
				}
				e, _ := held().Block.Edition(nb)
				require.Equal(t, model.OriginHuman, e.Origin.Kind)

				if tc.inBowrain != "" {
					send(setText(at("locales/en.json", held().ID, ""), held().SourceRevision, tc.inBowrain))
				}
				for _, p := range tc.pushes {
					push(p[0], p[1])
				}

				e, _ = held().Block.Edition(nb)
				assert.Equal(t, tc.text, held().Block.TargetText("nb"))
				assert.Equal(t, tc.kind, e.Origin.Kind)
				tally := nbTallyOf(t, srv, pid)
				assert.Equal(t, tc.stale, tally.Stale, "stale")
				assert.Zero(t, tally.Owed, "owed a draft")
				if tc.stale > 0 {
					deck, ok := srv.ContentStore.(platstore.ReviewDeckStore)
					require.True(t, ok)
					waiting, err := deck.UnclassifiedReview(t.Context(), platstore.ReviewDeckQuery{ProjectID: pid, Stream: "main", Locale: "nb"}, 10)
					require.NoError(t, err)
					assert.Len(t, waiting, 1, "the translation waits in Review")
				}
			})
		}
	}
}

// A bilingual document carries its translations in the push, and the venue
// holds them. A checkout's block history names each translation by the
// revision of the runs its read found, and the venue compares that with the
// revision of the runs it stored from the push: inline codes included, the
// two agree, so the venue takes the write as the record of the translation it
// holds rather than as one about another translation.
func TestSyncPush_TakesTheWriteOfABilingualTranslationItHolds(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
	ctx := context.Background()

	blocks := readBilingual(t)
	_, err := client.Push(ctx, map[string][]*model.Block{"messages.xlf": blocks},
		[]apiclient.ItemMeta{{Name: "messages.xlf", Format: "xliff"}}, nil, nil)
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	stored, err := srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "messages.xlf"})
	require.NoError(t, err)
	unitOf := map[string]string{}
	for _, row := range stored {
		unitOf[row.Block.Name] = row.SourceID
	}
	nb := model.EditionKey{Locale: "nb"}
	var writes []venue.EditionWrite
	for _, b := range blocks {
		require.NotEmpty(t, unitOf[b.Name], "the venue holds %s", b.Name)
		writes = append(writes, venue.EditionWrite{
			ItemName: "messages.xlf", Unit: unitOf[b.Name], Variant: "nb",
			Revision: model.EditionRevision(b, nb), Basis: venue.SourceRevision(b, "en"),
			Writer: venue.WriterTool, Origin: "flow:up",
		})
	}
	_, err = client.Push(ctx, map[string][]*model.Block{}, nil, nil, nil, apiclient.CarryEditionWrites(writes))
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	derived := nbDerivations(t, srv, pid, "messages.xlf")
	for _, b := range blocks {
		d := derived[unitOf[b.Name]]
		require.NotNil(t, d, "%s: the venue took the write as the record of the translation it holds", b.Name)
		assert.Equal(t, venue.SourceRevision(b, "en"), d.Rev)
	}
}

// The usual order is to write a translation by hand, push, and approve it
// later: the client sends a write once the venue has applied it, so the push
// that carries the approval carries no write. The venue keeps who wrote the
// translation from the earlier push, and the approval is still the author's
// own.
func TestSyncPush_RefusesAnApprovalOfAHandWrittenTranslationInALaterPush(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	require.NoError(t, srv.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
	ctx := context.Background()

	_, err := client.Push(ctx, catalog(map[string]string{"greeting": "Hello world"}), catalogItems, nil, nil)
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	_, err = client.Push(ctx, map[string][]*model.Block{}, nil, nil, nil, apiclient.CarryEditionWrites([]venue.EditionWrite{
		{ItemName: "locales/en.json", Unit: "greeting", Variant: "nb", Revision: "r:0123456789abcdef", Writer: venue.WriterPerson, Origin: "apply"},
	}))
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	resp, err := client.Push(ctx, map[string][]*model.Block{}, nil, nil, []venue.UnitDecision{{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "nb",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Revision: textRevision("nb", "Hei, verden"), Basis: enSourceRevision("Hello world"),
		Updated: time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
	}})
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	status, err := client.PushStatus(ctx, resp.PushID)
	require.NoError(t, err)
	require.NotNil(t, status.Governance, "the server reports the approval it did not accept")
	refused := map[string]string{}
	for _, u := range status.Governance.Units {
		refused[u.Unit] = u.Reason
	}
	assert.Equal(t, venue.RefusedSeparationOfDuties, refused["greeting"], "the pusher wrote it by hand one push earlier")
	assert.Empty(t, nbLedger(t, srv, pid)["greeting"].ReviewState)
}

// addPeerReviewer makes the workspace a team: a second member who may review.
func addPeerReviewer(t *testing.T, srv *Server) {
	t.Helper()
	require.NoError(t, srv.AuthStore.CreateUser(t.Context(), &platauth.User{ID: "u-peer", Email: "peer@example.com", Name: "Peer"}))
	require.NoError(t, srv.AuthStore.AddMember(t.Context(), "test-ws", "u-peer", platauth.RoleAdmin))
}

// A translation revision a member's push brings in with no record of its
// writer is that member's own to answer for: under a blocking policy their
// approval of it is refused, and another member's decides it. One a run on
// their checkout produced is work they directed: alone, their approval
// decides it; in a team it is a self-review, and a peer's approval decides it.
func TestSyncPush_ANewRevisionIsThePushersToAnswerFor(t *testing.T) {
	toolWrite := []venue.EditionWrite{{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "nb", Revision: textRevision("nb", "Hei, verden"),
		Writer: venue.WriterTool, Origin: "flow:up",
	}}
	tests := []struct {
		name     string
		writes   []venue.EditionWrite
		team     bool
		code     int
		contains string
	}{
		{"a tool's write, alone", toolWrite, false, http.StatusOK, ""},
		{"a tool's write, in a team", toolWrite, true, 0, `"code":"self_reviewed"`},
		{"no record of its writer, alone", nil, false, 0, sodRefusal},
		{"no record of its writer, in a team", nil, true, 0, sodRefusal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, token := newTestServer(t)
			pid := createProject(t, srv, token)
			ts := httptest.NewServer(srv.GetEcho())
			defer ts.Close()
			require.NoError(t, srv.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			if tt.team {
				addPeerReviewer(t, srv)
			}
			client := apiclient.NewProjectBearerClient(ts.URL, pid, token)

			blocks := catalog(map[string]string{"greeting": "Hello world"})
			blocks["locales/en.json"][0].SetTargetText("nb", "Hei, verden")
			var opts []apiclient.PushOption
			if tt.writes != nil {
				opts = append(opts, apiclient.CarryEditionWrites(tt.writes))
			}
			_, err := client.Push(t.Context(), blocks, catalogItems, nil, nil, opts...)
			require.NoError(t, err)
			drainWithAuthority(t, srv)

			stored, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "locales/en.json"})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			bid := stored[0].ID
			authors, err := srv.ContentStore.(platstore.TargetAuthorStore).
				LastTargetAuthors(t.Context(), pid, "main", []string{bid}, []string{"nb"})
			require.NoError(t, err)
			require.Equal(t, "test-user", authors[platstore.TargetRef{BlockID: bid, Locale: "nb"}],
				"the pusher answers for the revision their push brought in")

			body := `{"target_locale":"nb","reviewed":true,"item_name":"locales/en.json"}`
			rec := callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "test-user")
			if tt.contains == "" {
				require.Equal(t, tt.code, rec.Code, rec.Body.String())
				assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, srv, pid, bid, "nb"))
			} else {
				assert.Contains(t, rec.Body.String(), tt.contains)
				assert.NotEqual(t, model.TargetStatusEstablished, targetStatus(t, srv, pid, bid, "nb"))
				rec = callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "u-peer")
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
		})
	}
}

// The push and the web app give the same answer for the same translation an
// agent wrote for the pusher, under a blocking policy. Alone, the pusher's
// approval decides it on either surface. In a team, either surface records
// it as the pusher's self-review and decides nothing; a peer's approval
// decides it. A translation the pusher wrote by hand is refused on both.
func TestSyncPush_DirectedWorkGetsTheSameAnswerOnEverySurface(t *testing.T) {
	type surface int
	const (
		viaPush surface = iota
		viaWeb
	)
	tests := []struct {
		name   string
		writer string
		team   bool
		via    surface
		// decided is whether the pusher's approval decides the translation,
		// and selfReview whether it is recorded as their self-review.
		decided, selfReview bool
	}{
		{"agent, alone, push", venue.WriterAgent, false, viaPush, true, false},
		{"agent, alone, web", venue.WriterAgent, false, viaWeb, true, false},
		{"agent, team, push", venue.WriterAgent, true, viaPush, false, true},
		{"agent, team, web", venue.WriterAgent, true, viaWeb, false, true},
		{"by hand, team, push", venue.WriterPerson, true, viaPush, false, false},
		{"by hand, team, web", venue.WriterPerson, true, viaWeb, false, false},
		{"by hand, alone, push", venue.WriterPerson, false, viaPush, false, false},
		{"by hand, alone, web", venue.WriterPerson, false, viaWeb, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, token := newTestServer(t)
			pid := createProject(t, srv, token)
			ts := httptest.NewServer(srv.GetEcho())
			defer ts.Close()
			require.NoError(t, srv.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			if tt.team {
				addPeerReviewer(t, srv)
			}
			client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
			ctx := context.Background()

			blocks := catalog(map[string]string{"greeting": "Hello world"})
			blocks["locales/en.json"][0].SetTargetText("nb", "Hei, verden")
			_, err := client.Push(ctx, blocks, catalogItems, nil, nil, apiclient.CarryEditionWrites([]venue.EditionWrite{{
				ItemName: "locales/en.json", Unit: "greeting", Variant: "nb", Revision: textRevision("nb", "Hei, verden"),
				Writer: tt.writer, Origin: "mcp",
			}}))
			require.NoError(t, err)
			drainWithAuthority(t, srv)
			stored, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "locales/en.json"})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			bid := stored[0].ID

			switch tt.via {
			case viaPush:
				resp, err := client.Push(ctx, map[string][]*model.Block{}, nil, nil, []venue.UnitDecision{{
					ItemName: "locales/en.json", Unit: "greeting", Variant: "nb",
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					Revision: textRevision("nb", "Hei, verden"), Basis: enSourceRevision("Hello world"),
					Updated: time.Now().UTC().Format(time.RFC3339),
				}})
				require.NoError(t, err)
				drainWithAuthority(t, srv)
				status, err := client.PushStatus(ctx, resp.PushID)
				require.NoError(t, err)
				refused := map[string]string{}
				if status.Governance != nil {
					for _, u := range status.Governance.Units {
						refused[u.Unit] = u.Reason
					}
				}
				switch {
				case tt.decided:
					assert.Empty(t, refused["greeting"])
				case tt.selfReview:
					assert.Equal(t, venue.RefusedSelfReview, refused["greeting"])
				default:
					assert.Equal(t, venue.RefusedSeparationOfDuties, refused["greeting"])
				}
			case viaWeb:
				body := `{"target_locale":"nb","reviewed":true,"item_name":"locales/en.json"}`
				rec := callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "test-user")
				switch {
				case tt.decided:
					assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				case tt.selfReview:
					assert.Contains(t, rec.Body.String(), `"code":"self_reviewed"`, rec.Body.String())
				default:
					assert.Contains(t, rec.Body.String(), sodRefusal, rec.Body.String())
				}
			}

			if tt.decided {
				assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, srv, pid, bid, "nb"))
			} else {
				assert.NotEqual(t, model.TargetStatusEstablished, targetStatus(t, srv, pid, bid, "nb"), "the approval decides nothing")
			}
			reviews, err := srv.ContentStore.(platstore.TargetAuthorStore).SelfReviews(t.Context(), pid, "main", []string{bid}, []string{"nb"})
			require.NoError(t, err)
			if tt.selfReview {
				require.Contains(t, reviews, platstore.TargetRef{BlockID: bid, Locale: "nb"}, "the self-review is recorded")
				sr := reviews[platstore.TargetRef{BlockID: bid, Locale: "nb"}]
				assert.Equal(t, "test-user", sr.By)
				assert.Equal(t, "Hei, verden", sr.Text)

				body := `{"target_locale":"nb","reviewed":true,"item_name":"locales/en.json"}`
				rec := callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "u-peer")
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, srv, pid, bid, "nb"), "the peer's approval decides")
			} else {
				assert.Empty(t, reviews)
			}
		})
	}
}
