package source

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
)

// A checkout's records name a block by the key its reader gives it, and a push
// resolves every block to the key the venue files it under (Block.Key),
// minting one for content a venue has never seen. These tests drive a real
// checkout (a flow, the change service, and the connector's push and pull)
// against a venue holding nothing, and read the keys on the wire. What the
// server joins on those keys is tested in bowrain/server.

const keyedItem = "locales/en.json"

func keyedCheckout(t *testing.T, srv *refServer) *Connector {
	t.Helper()
	return checkoutOf(t, srv, "en-US", map[string]string{
		keyedItem: `{"greeting": "Hello there", "farewell": "Goodbye now"}` + "\n",
	}, coreproj.Collection{Name: "site", Path: keyedItem, Target: "locales/{lang}.json"})
}

// A checkout translates its catalog and approves one translation before the
// project's first push. The push sends the approval under the key it filed the
// block by, and under no other key.
func TestPush_SendsACheckoutDecisionUnderTheKeyItFiledTheBlockBy(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := keyedCheckout(t, srv)
	up(t, conn)
	record := approveFrench(t, conn, keyedItem, "greeting")

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)

	filed := filedAs(t, conn, keyedItem, "greeting")
	require.NotEqual(t, "greeting", filed, "a venue holding nothing mints the block a key of its own")
	var units []string
	for _, d := range srv.decisions {
		if d.Variant == "fr" && d.ReviewState != "" {
			units = append(units, d.ItemName+"|"+d.Unit)
		}
	}
	assert.Equal(t, []string{keyedItem + "|" + filed}, units,
		"the approval goes under the key the venue files the block by")

	d := sentFor(t, srv, conn, keyedItem, "greeting")
	assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
	assert.Equal(t, record.Revision, d.Revision)

	for _, w := range srv.writes {
		assert.NotEqual(t, "greeting", w.Unit, "an edition write names its unit by the venue's key too")
		assert.NotEqual(t, "farewell", w.Unit, "an edition write names its unit by the venue's key too")
	}
}

// A decision the venue holds comes back under the key the venue files its unit
// by, and the pull records it under the key the checkout's reader gives the
// block that resolves to that unit, so the change service reads it on the
// block it judges.
func TestPull_FilesAVenueDecisionUnderTheCheckoutsKey(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := keyedCheckout(t, srv)
	filed := filedAs(t, conn, keyedItem, "greeting")
	require.NotEqual(t, "greeting", filed, "a venue holding nothing mints the block a key of its own")
	srv.pulled = []venue.UnitDecision{{
		ItemName: keyedItem, Unit: filed, Variant: "fr",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		DecidedBy: "reviewer@example.test", Updated: "2026-10-06T10:00:00Z",
	}}

	res, err := conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, res.DecisionsStaged)

	st, err := conn.workingStore(t.Context())
	require.NoError(t, err)
	units, err := st.All(t.Context())
	require.NoError(t, err)
	var keys []string
	for _, u := range units {
		if u.Variant.Locale == "fr" && u.Decision.ReviewState != "" {
			keys = append(keys, u.Unit)
		}
	}
	assert.Equal(t, []string{"greeting"}, keys,
		"the checkout holds the approval under its reader's key alone")
}

// The venue keeps the decision on a text its document no longer has. Where the
// document still has a text with the same words, under a unit of its own, a pull
// leaves that decision out: it would answer for the text that is there, on which
// the venue says nothing was decided. A checkout that still has the text itself
// records the decision, under the venue's key.
func TestPull_LeavesOutADecisionOnAnEqualTextThatIsGone(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	checkout := func() *Connector {
		return checkoutOf(t, srv, "en-US", map[string]string{"docs/guide.md": "Moor the boat.\n\nWear a vest.\n"},
			coreproj.Collection{Name: "docs", Path: "docs/*.md", Target: "fr/*.md"})
	}
	item := venueItem(t, checkout())
	srv.tree = venue.Tree{item.Path: item}
	conn := checkout()
	srv.pulled = []venue.UnitDecision{
		guideApproval("u-gone", "Wear a vest."), guideApproval("u-elsewhere", "Sign the list."),
		guideApproval(item.Keys[0], "Moor the boat."),
	}

	_, err := conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"p", "u-elsewhere"}, decidedUnits(t, conn))
}

// venueItem is the one document of c as the venue's tree lists it.
func venueItem(t *testing.T, c *Connector) venue.TreeItem {
	t.Helper()
	scan, err := c.scanLocal(t.Context(), nil)
	require.NoError(t, err)
	document := host.ResolveIdentity(scan.blocks, host.Priors{})[0]
	item := venue.TreeItem{Path: document.Path, ID: document.Scope, Ordered: true}
	for _, b := range document.Blocks {
		id := reconcile.Identify(document.Scope, b.Block)
		item.Keys, item.Content, item.Context = append(item.Keys, b.Unit), append(item.Content, id.ContentHash), append(item.Context, id.ContextHash)
	}
	return item
}

// guideApproval is the venue's approval of the French translation of text.
func guideApproval(unit, text string) venue.UnitDecision {
	b := &model.Block{Translatable: true, SourceLocale: "en-US"}
	b.SetSourceText(text)
	return venue.UnitDecision{
		ItemName: "docs/guide.md", Unit: unit, Variant: "fr", Basis: venue.SourceRevision(b, "en-US"), Revision: "r1",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		DecidedBy: "reviewer@example.test", DecidedAt: "2026-10-06T10:00:00Z", Updated: "2026-10-06T10:00:00Z",
		VerdictAt: "2026-10-06T10:00:01.000000Z",
	}
}

// decidedUnits lists the units whose French translation a decision of the
// checkout approves or rejects.
func decidedUnits(t *testing.T, c *Connector) []string {
	t.Helper()
	st, err := c.workingStore(t.Context())
	require.NoError(t, err)
	units, err := st.All(t.Context())
	require.NoError(t, err)
	var keys []string
	for _, u := range units {
		if u.Variant.Locale == "fr" && u.Decision.ReviewState != "" {
			keys = append(keys, u.Unit)
		}
	}
	return keys
}

// A checkout that does not know the document its record was made in can have the
// decision on one text filed under another with the same words. A pull says
// which text the venue has it on, and the copy is left out of the checkout. The
// ledger keeps it for a checkout that has it on that text.
func TestPull_LeavesOutACopyOfADecisionOnAnotherText(t *testing.T) {
	const earlier = "2026-10-05T10:00:00Z"
	for name, tc := range map[string]struct {
		local string // the time of the checkout's own approval of the first text
		venue []int  // the texts the venue has the approval on
		gone  bool   // the venue has it on a text the document no longer has
		want  []string
	}{
		"the venue has it on the last text":          {local: "2026-10-06T10:00:00Z", venue: []int{2}, want: []string{"p#3"}},
		"the venue has it on both":                   {local: "2026-10-06T10:00:00Z", venue: []int{0, 2}, want: []string{"p", "p#3"}},
		"the checkout approved the first on its own": {local: earlier, venue: []int{2}, want: []string{"p", "p#3"}},
		"the text it was made on is gone":            {local: "2026-10-06T10:00:00Z", gone: true},
		"another text's is gone":                     {local: earlier, gone: true, want: []string{"p"}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
			checkout := func() *Connector {
				return checkoutOf(t, srv, "en-US", map[string]string{"docs/guide.md": "Open\n\nMoor the boat.\n\nOpen\n"},
					coreproj.Collection{Name: "docs", Path: "docs/*.md", Target: "fr/*.md"})
			}
			item := venueItem(t, checkout())
			srv.tree = venue.Tree{item.Path: item}
			for _, n := range tc.venue {
				srv.pulled = append(srv.pulled, guideApproval(item.Keys[n], "Open"))
			}
			if tc.gone {
				srv.pulled = append(srv.pulled, guideApproval("u-gone", "Open"))
			}
			conn := checkout()
			docs, err := conn.app.DocumentIndex(t.Context(), conn.project.Root)
			require.NoError(t, err)
			st, err := conn.workingStore(t.Context())
			require.NoError(t, err)
			d := guideApproval("p", "Open")
			own := state.UnitState{
				Scope: docs.Key(d.ItemName), Unit: d.Unit, Variant: model.Variant("fr"), Status: model.TargetStatus(d.Status),
				Basis: d.Basis, Revision: d.Revision, Decision: state.Decision{ReviewState: d.ReviewState, At: tc.local}, Updated: tc.local,
			}
			require.NoError(t, st.RecordEntry(t.Context(), own, "", state.OriginLocal))

			_, err = conn.Pull(context.Background(), venueconn.PullOptions{})
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.want, decidedUnits(t, conn))
			entries, err := st.EntriesInScope(t.Context(), own.Scope)
			require.NoError(t, err)
			assert.False(t, slices.ContainsFunc(entries, func(e state.Entry) bool { return e.Revoked }), "no decision is revoked")
		})
	}
}

// Where the venue has a decision of its own on the text a copy was filed under,
// a pull takes that one, whichever is the later. Two approvals of equal texts
// that a checkout filed the other way round are both approvals still.
func TestPull_TakesTheTextsOwnDecisionOverACopy(t *testing.T) {
	const first, second = "2026-10-05T10:00:00Z", "2026-10-06T10:00:00Z"
	at := func(unit, reviewState, when string) venue.UnitDecision {
		d := guideApproval(unit, "Open")
		d.DecidedAt, d.Updated = when, when
		if reviewState == venue.ReviewStateRejected {
			d.Status, d.ReviewState = string(model.TargetStatusTranslated), reviewState
		}
		return d
	}
	unsourced := func(d venue.UnitDecision) venue.UnitDecision { d.Basis = ""; return d }
	const approved, rejected = venue.ReviewStateApproved, venue.ReviewStateRejected
	for name, tc := range map[string]struct {
		local  []venue.UnitDecision
		pulled func(p, p3 string) []venue.UnitDecision
		want   map[string]string
	}{
		"an earlier rejection, a later approval of the other text": {
			local: []venue.UnitDecision{at("p", approved, second)},
			pulled: func(p, p3 string) []venue.UnitDecision {
				return []venue.UnitDecision{at(p, rejected, first), at(p3, approved, second)}
			},
			want: map[string]string{"p": rejected + first, "p#3": approved + second},
		},
		"a rejection that names no source": {
			local: []venue.UnitDecision{at("p", approved, second)},
			pulled: func(p, p3 string) []venue.UnitDecision {
				return []venue.UnitDecision{unsourced(at(p, rejected, first)), at(p3, approved, second)}
			},
			want: map[string]string{"p": rejected + first, "p#3": approved + second},
		},
		"an approval and a rejection, swapped": {
			local: []venue.UnitDecision{at("p", rejected, second), at("p#3", approved, first)},
			pulled: func(p, p3 string) []venue.UnitDecision {
				return []venue.UnitDecision{at(p, approved, first), at(p3, rejected, second)}
			},
			want: map[string]string{"p": approved + first, "p#3": rejected + second},
		},
		"two approvals, swapped": {
			local: []venue.UnitDecision{at("p", approved, second), at("p#3", approved, first)},
			pulled: func(p, p3 string) []venue.UnitDecision {
				return []venue.UnitDecision{at(p, approved, first), at(p3, approved, second)}
			},
			want: map[string]string{"p": approved + first, "p#3": approved + second},
		},
		"a later decision made here": {
			local: []venue.UnitDecision{at("p", approved, "2026-10-07T10:00:00Z")},
			pulled: func(p, p3 string) []venue.UnitDecision {
				return []venue.UnitDecision{at(p, rejected, first), at(p3, approved, second)}
			},
			want: map[string]string{"p": approved + "2026-10-07T10:00:00Z", "p#3": approved + second},
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
			checkout := func() *Connector {
				return checkoutOf(t, srv, "en-US", map[string]string{"docs/guide.md": "Open\n\nMoor the boat.\n\nOpen\n"},
					coreproj.Collection{Name: "docs", Path: "docs/*.md", Target: "fr/*.md"})
			}
			item := venueItem(t, checkout())
			srv.tree = venue.Tree{item.Path: item}
			srv.pulled = tc.pulled(item.Keys[0], item.Keys[2])
			conn := checkout()
			_, _, err := conn.recordPulled(t.Context(), tc.local)
			require.NoError(t, err)

			_, err = conn.Pull(context.Background(), venueconn.PullOptions{})
			require.NoError(t, err)
			st, err := conn.workingStore(t.Context())
			require.NoError(t, err)
			units, err := st.All(t.Context())
			require.NoError(t, err)
			says := map[string]string{}
			for _, u := range units {
				if u.Decision.ReviewState != "" {
					says[u.Unit] = u.Decision.ReviewState + u.Decision.At
				}
			}
			assert.Equal(t, tc.want, says)
		})
	}
}

// A fresh clone that pulls before anything else has the project's decisions in
// its committed shards, under the names the texts had. The pull reads them
// before it records its own, so the next push finds each decision once.
func TestPull_ReadsTheCommittedDecisionsFirst(t *testing.T) {
	const page = "docs/guide.md"
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	checkout := func(files map[string]string) *Connector {
		return checkoutOf(t, srv, "en-US", files, coreproj.Collection{Name: "docs", Path: "docs/*.md", Target: "fr/*.md"})
	}
	decided := func(first, second string) []venue.UnitDecision {
		rejection, approval := guideApproval(first, "Open"), guideApproval(second, "Open")
		rejection.Status, rejection.ReviewState = string(model.TargetStatusTranslated), venue.ReviewStateRejected
		rejection.DecidedAt, rejection.Updated = "2026-10-05T10:00:00Z", "2026-10-05T10:00:00Z"
		return []venue.UnitDecision{rejection, approval}
	}
	before := checkout(map[string]string{page: "Moor the boat.\n\nOpen\n\nOpen\n"})
	_, _, err := before.recordPulled(t.Context(), decided("p#2", "p#3"))
	require.NoError(t, err)
	st, err := before.workingStore(t.Context())
	require.NoError(t, err)
	require.NoError(t, st.PersistRecords(t.Context()))
	files := map[string]string{page: "Wear a vest.\n\nMoor the boat.\n\nOpen\n\nOpen\n"}
	shards, err := filepath.Glob(filepath.Join(before.project.Root, ".kapi", "state", "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, shards, 1)
	shard, err := os.ReadFile(shards[0])
	require.NoError(t, err)
	files[".kapi/state/"+filepath.Base(shards[0])] = string(shard)
	item := venueItem(t, checkout(files))
	srv.tree = venue.Tree{item.Path: item}
	srv.pulled = decided(item.Keys[2], item.Keys[3])
	clone := checkout(files)

	_, err = clone.Pull(t.Context(), venueconn.PullOptions{})
	require.NoError(t, err)

	sent, err := clone.projectDecisions(t.Context())
	require.NoError(t, err)
	says := map[string]string{}
	for _, d := range sent {
		says[d.Unit] = d.ReviewState
	}
	assert.Equal(t, map[string]string{"p#3": venue.ReviewStateRejected, "p#4": venue.ReviewStateApproved}, says)
}
