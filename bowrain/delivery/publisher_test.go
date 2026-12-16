package delivery

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/venue/bundle"
)

func translated(b *model.Block, locale string, runs []model.Run, status model.Status, origin string) {
	b.SetTargetEdition(model.Variant(model.LocaleID(locale)), model.Edition{
		Runs: runs, Status: status, Origin: model.Origin{Kind: origin, Engine: "pseudo-ai"},
	})
}

func block(id, text string) *model.Block {
	b := &model.Block{ID: id, Name: id, Translatable: true}
	b.SetSourceText(text)
	return b
}

// dump writes what the sink holds into a directory in the bundle layout, so
// the reader opens it as a build would.
func dump(t *testing.T, sink *MemorySink) string {
	t.Helper()
	dir := t.TempDir()
	for key, body := range sink.Objects {
		path := filepath.Join(dir, filepath.FromSlash(key))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, body, 0o644))
	}
	return dir
}

// TestPublisher_PublishesUnderEachBar pins a publication end to end against
// the real store: each language is published under its bar, held
// translations are counted and left out, objects and manifests are written
// immutable and the pointer moving, and only the pointer is invalidated. A
// publication of unchanged content has the same manifest digest and writes
// nothing; a changed translation moves the pointer, which names the previous
// manifest.
func TestPublisher_PublishesUnderEachBar(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	proj := &platstore.Project{WorkspaceID: "acme", Name: "Docs", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb", "qpa"}, DashboardVisibility: "public"}
	require.NoError(t, cs.CreateProject(ctx, proj))

	hello, bye, saved := block("hello", "Hello"), block("bye", "Goodbye"), block("saved", "")
	saved.SetSourceRuns([]model.Run{model.TextR("Saved to "), model.PhR(model.PlaceholderRun{ID: "1", Type: "var", Data: "{path}", Equiv: "{path}"})})
	translated(hello, "qpa", []model.Run{model.TextR("[Ĥéļļö]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
	translated(bye, "qpa", []model.Run{model.TextR("[Ĝööðƀýé]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
	// A check run recorded a failing finding on this one.
	translated(saved, "qpa", []model.Run{model.TextR("[Šåṽéð]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
	saved.Overlays = append(saved.Overlays, model.Overlay{Type: model.OverlayCheck, Edition: model.Variant("qpa"), Spans: []model.Span{{
		Props: map[string]string{"category": "placeholders", "fails": "true", "message": "the translation drops {path}"},
	}}})
	translated(hello, "nb", []model.Run{model.TextR("Hei")}, model.Status(model.TargetStatusTranslated), model.OriginHuman)
	translated(bye, "nb", []model.Run{model.TextR("Ha det")}, model.Status(model.TargetStatusDraft), model.OriginAI)
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "docs/a.md", []*model.Block{hello, bye, saved}))

	bars := bstore.NewDeliveryBarStore(db.DB)
	require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, "u1", "the docs build reads it"))
	sink := &MemorySink{}
	p := &Publisher{Content: cs, Bars: bars, Sink: sink, Workspaces: publicWorkspace(), RecordsPerObject: 1, now: func() time.Time { return time.Unix(100, 0) }}
	req := Request{Project: proj.ID, Stream: "main"}

	res, err := p.Publish(ctx, req)
	require.NoError(t, err)
	require.Len(t, res.Locales, 2)
	nb, qpa := res.Locales[0], res.Locales[1]
	assert.Equal(t, 1, nb.Admitted, "nb's default bar admits translated and above")
	assert.Equal(t, map[string]int{"review": 1}, nb.HeldBy)
	assert.Equal(t, 2, qpa.Admitted, "qpa's default bar admits every origin and review state")
	assert.Equal(t, map[string]int{"checks": 1}, qpa.HeldBy, "the translation with a failing finding is held")
	assert.Equal(t, 3, res.ObjectsWritten, "one record to a set here")

	root := bundle.ProjectPrefix("acme", proj.ID)
	assert.Equal(t, root+"streams/main/latest.json", res.Pointer)
	assert.Equal(t, "application/json; "+bundle.CacheMoving, sink.Headers[res.Pointer])
	assert.Equal(t, "application/json; "+bundle.CacheImmutable, sink.Headers[root+bundle.ManifestKey(res.Manifest)])
	for key, h := range sink.Headers {
		if strings.Contains(key, "/objects/") {
			assert.Equal(t, "application/gzip; "+bundle.CacheImmutable, h)
		}
	}
	assert.Equal(t, [][]string{{"/" + res.Pointer}}, sink.Invalidations)

	// A build reads it back as a bundle.
	var rd bundle.Reader
	b, err := rd.Open(context.Background(), filepath.Join(dump(t, sink), filepath.FromSlash(res.Pointer)))
	require.NoError(t, err)
	got := map[string]string{}
	require.NoError(t, b.Records(ctx, nil, func(locale string, rec bundle.Record) error {
		got[locale+":"+rec.Name] = rec.Target[0].Runs[0].Text.Text + " (" + rec.Provenance.Origin + ", " + rec.Provenance.Review + ")"
		return nil
	}))
	assert.Equal(t, map[string]string{
		"nb:hello":  "Hei (human, translated)",
		"qpa:hello": "[Ĥéļļö] (ai, draft)",
		"qpa:bye":   "[Ĝööðƀýé] (ai, draft)",
	}, got)

	again, err := p.Publish(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, res.Manifest, again.Manifest, "unchanged content has the same manifest digest")
	assert.True(t, again.Unchanged)
	assert.Zero(t, again.ObjectsWritten)
	assert.Len(t, sink.Invalidations, 1, "an unchanged publication moves nothing")

	t.Run("a bar a member sets is the one in force", func(t *testing.T) {
		require.NoError(t, bars.Set(ctx, proj.ID, "nb", bundle.Bar{}, "u1", "drafts too"))
		moved, err := p.Publish(ctx, req)
		require.NoError(t, err)
		assert.NotEqual(t, res.Manifest, moved.Manifest)
		assert.Equal(t, res.Manifest, moved.Previous)
		assert.Equal(t, 2, moved.Locales[0].Admitted)
		assert.False(t, moved.Locales[0].Bar.Default)
		assert.Equal(t, 1, moved.ObjectsWritten, "only the new record set is written")
	})
}

// TestPublisher_PublishesOnlyAnOptedInPublicProject pins the guard in front
// of the public bucket: a project publishes only when a member opted it in and
// its visibility is public, both read when the publication is built. Either
// one missing writes nothing at all. The workspace's visibility plays no part,
// but a deleted workspace publishes nothing.
func TestPublisher_PublishesOnlyAnOptedInPublicProject(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	bars := bstore.NewDeliveryBarStore(db.DB)

	tests := []struct {
		name       string
		visibility string
		optIn      []bool // each opt-in a member set, oldest first
		// workspace is the visibility of the project's team workspace;
		// empty is public, and "deleted" is a workspace that is gone.
		workspace platauth.DashboardVisibility
		publishes bool
	}{
		{name: "a public project of an unlisted workspace", visibility: "public", optIn: []bool{true}, workspace: platauth.DashboardUnlisted, publishes: true},
		{name: "a public project of a private workspace", visibility: "public", optIn: []bool{true}, workspace: platauth.DashboardPrivate, publishes: true},
		{name: "a public project of a deleted workspace", visibility: "public", optIn: []bool{true}, workspace: "deleted"},
		{name: "a private project of a private workspace that opted in", visibility: "private", optIn: []bool{true}, workspace: platauth.DashboardPrivate},
		{name: "a private project that opted in", visibility: "private", optIn: []bool{true}},
		{name: "an unlisted project that opted in", visibility: "unlisted", optIn: []bool{true}},
		{name: "a public project that never opted in", visibility: "public"},
		{name: "a public project that opted out again", visibility: "public", optIn: []bool{true, false}},
		{name: "a public project that opted in", visibility: "public", optIn: []bool{true}, publishes: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaces := publicWorkspace()
			switch tt.workspace {
			case "":
			case "deleted":
				delete(workspaces, "acme")
			default:
				workspaces["acme"] = tt.workspace
			}
			proj := &platstore.Project{WorkspaceID: "acme", Name: tt.name, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"qpa"}, DashboardVisibility: tt.visibility}
			require.NoError(t, cs.CreateProject(ctx, proj))
			b := block("hello", "Hello")
			translated(b, "qpa", []model.Run{model.TextR("[Ĥéļļö]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
			require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "docs/a.md", []*model.Block{b}))
			for _, on := range tt.optIn {
				require.NoError(t, bars.SetOptIn(ctx, proj.ID, on, "u1", ""))
			}

			sink := &MemorySink{}
			p := &Publisher{Content: cs, Bars: bars, Sink: sink, Workspaces: workspaces}
			res, err := p.Publish(ctx, Request{Project: proj.ID, Stream: "main"})
			if !tt.publishes {
				require.ErrorIs(t, err, ErrNotPublishable)
				assert.Nil(t, res)
				assert.Empty(t, sink.Objects, "nothing reaches the public bucket")
				assert.Empty(t, sink.Invalidations)

				// The worker takes it as a quiet no-op, not a failure.
				c := &Consumer{Publisher: p}
				got, err := c.Run(ctx, platev.Event{Type: platev.EventContentPublishRequested, ProjectID: proj.ID, Data: map[string]string{"stream": "main"}})
				require.NoError(t, err)
				assert.Nil(t, got)
				assert.Empty(t, sink.Objects)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, res.Locales[0].Admitted)
			assert.Contains(t, sink.Objects, res.Pointer)

			// A project made private after it opted in publishes nothing
			// more: the guard is read again at each publication.
			proj.DashboardVisibility = "private"
			require.NoError(t, cs.UpdateProject(ctx, proj))
			before := len(sink.Objects)
			_, err = p.Publish(ctx, Request{Project: proj.ID, Stream: "main"})
			require.ErrorIs(t, err, ErrNotPublishable)
			assert.Len(t, sink.Objects, before)
		})
	}
}

// TestPublisher_PublishesNoIdentity pins that a public bundle names no person:
// a reviewer's decision, a human edit that carries its author, the member who
// set a bar and the member who opted the project in are all recorded on the
// venue, and none of their ids or emails reaches any object the sink holds.
func TestPublisher_PublishesNoIdentity(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	proj := &platstore.Project{WorkspaceID: "acme", Name: "Docs", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}, DashboardVisibility: "public"}
	require.NoError(t, cs.CreateProject(ctx, proj))

	const (
		email    = "zelda.reviewer+bundle@example.test"
		memberID = "uMbr7x9Q"
	)
	b := block("hello", "Hello")
	b.SetTargetEdition(model.Variant(model.LocaleID("nb")), model.Edition{
		Runs:   []model.Run{model.TextR("Hei")},
		Status: model.Status(model.TargetStatusTranslated),
		Origin: model.Origin{Kind: model.OriginHuman, Reference: email, Timestamp: "2026-12-15T00:00:00Z", Profile: memberID},
	})
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "docs/a.md", []*model.Block{b}))
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: "docs/a.md", Limit: 10})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	_, err = cs.UpsertUnitDecisions(ctx, proj.ID, "main", []venue.UnitDecision{{
		ItemName: "docs/a.md", Unit: cmpOr(stored[0].Block.Key, stored[0].Block.Name), Variant: "nb",
		Basis: stored[0].SourceRevision, ReviewState: "approved", DecidedBy: email, Note: "checked by " + memberID,
	}})
	require.NoError(t, err)

	bars := bstore.NewDeliveryBarStore(db.DB)
	require.NoError(t, bars.Set(ctx, proj.ID, "nb", bundle.Bar{NoFailingChecks: true}, memberID, "set by "+email))
	require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, memberID, "opted in by "+email))

	sink := &MemorySink{}
	p := &Publisher{Content: cs, Bars: bars, Sink: sink, Workspaces: publicWorkspace()}
	res, err := p.Publish(ctx, Request{Project: proj.ID, Stream: "main"})
	require.NoError(t, err)
	require.Equal(t, 1, res.Locales[0].Admitted)

	// The decision is published as a state, without who made it.
	var rd bundle.Reader
	bnd, err := rd.Open(ctx, filepath.Join(dump(t, sink), filepath.FromSlash(res.Pointer)))
	require.NoError(t, err)
	require.NoError(t, bnd.Records(ctx, nil, func(_ string, rec bundle.Record) error {
		require.NotNil(t, rec.Provenance.Decision)
		assert.Equal(t, "approved", rec.Provenance.Decision.State)
		assert.True(t, rec.Provenance.Decision.Current)
		assert.Equal(t, bundle.OriginHuman, rec.Provenance.Origin)
		return nil
	}))

	require.NotEmpty(t, sink.Objects)
	for key, body := range sink.Objects {
		text := body
		if strings.Contains(key, "/objects/") {
			zr, err := gzip.NewReader(bytes.NewReader(body))
			require.NoError(t, err)
			text, err = io.ReadAll(zr)
			require.NoError(t, err)
		}
		for _, id := range []string{email, memberID, "zelda"} {
			assert.NotContains(t, string(text), id, "%s names a person", key)
		}
	}
}

// TestPublisher_RevokesWhenAProjectStopsPublishing pins revocation: a project
// that opted out, stopped being public, or was archived or deleted has its
// pointers, then manifests, then record sets deleted and its prefix
// invalidated; another project's bundles stay; a second run deletes nothing;
// and a project that publishes again by the time the revocation runs keeps
// its bundles. A deleted project's delivery settings go with it. A deleted
// workspace takes every project's bundles with it. A publication the worker
// refuses clears the prefix as well, for a revocation that was lost.
func TestPublisher_RevokesWhenAProjectStopsPublishing(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	bars := bstore.NewDeliveryBarStore(db.DB)
	workspaces := publicWorkspace()
	publisher := func(sink *MemorySink) *Publisher {
		return &Publisher{Content: cs, Bars: bars, Sink: sink, Workspaces: workspaces}
	}

	newPublished := func(t *testing.T, sink *MemorySink, ws string) *platstore.Project {
		t.Helper()
		proj := &platstore.Project{WorkspaceID: ws, Name: t.Name(), DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"qpa"}, DashboardVisibility: "public"}
		require.NoError(t, cs.CreateProject(ctx, proj))
		b := block("hello", "Hello")
		translated(b, "qpa", []model.Run{model.TextR("[Ĥéļļö]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "docs/a.md", []*model.Block{b}))
		require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, "u1", ""))
		require.NoError(t, bars.Set(ctx, proj.ID, "qpa", bundle.Bar{NoFailingChecks: true}, "u1", ""))
		p := publisher(sink)
		_, err := p.Publish(ctx, Request{Project: proj.ID, Stream: "main"})
		require.NoError(t, err)
		_, err = p.Publish(ctx, Request{Project: proj.ID, Stream: "release"})
		require.NoError(t, err)
		return proj
	}
	under := func(sink *MemorySink, prefix string) []string {
		var keys []string
		for k := range sink.Objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		return keys
	}
	// The server sends the workspace id it read before any delete.
	revoke := func(proj *platstore.Project) platev.Event {
		return platev.Event{Type: platev.EventContentRevokeRequested, ProjectID: proj.ID, WorkspaceID: proj.WorkspaceID}
	}
	rowsOf := func(t *testing.T, table, projectID string) int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE project_id=$1`, projectID).Scan(&n))
		return n
	}

	stops := []struct {
		name string
		stop func(t *testing.T, proj *platstore.Project)
	}{
		{name: "opted out", stop: func(t *testing.T, proj *platstore.Project) {
			require.NoError(t, bars.SetOptIn(ctx, proj.ID, false, "u1", ""))
		}},
		{name: "made private", stop: func(t *testing.T, proj *platstore.Project) {
			proj.DashboardVisibility = "private"
			require.NoError(t, cs.UpdateProject(ctx, proj))
		}},
		{name: "archived", stop: func(t *testing.T, proj *platstore.Project) {
			require.NoError(t, cs.ArchiveProject(ctx, proj.ID))
		}},
		{name: "deleted", stop: func(t *testing.T, proj *platstore.Project) {
			require.NoError(t, cs.DeleteProject(ctx, proj.ID))
			assert.Zero(t, rowsOf(t, "delivery_opt_ins", proj.ID), "the opt-in goes with the project")
			assert.Zero(t, rowsOf(t, "delivery_bars", proj.ID), "the bars go with the project")
		}},
	}
	// Each way of stopping revokes alike in a public and a private
	// workspace, since the workspace's visibility does not decide.
	var cases []struct {
		name string
		vis  platauth.DashboardVisibility
		stop func(t *testing.T, proj *platstore.Project)
	}
	for _, vis := range []platauth.DashboardVisibility{platauth.DashboardPublic, platauth.DashboardPrivate} {
		for _, st := range stops {
			cases = append(cases, struct {
				name string
				vis  platauth.DashboardVisibility
				stop func(t *testing.T, proj *platstore.Project)
			}{name: st.name + " in a " + string(vis) + " workspace", vis: vis, stop: st.stop})
		}
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			workspaces["acme"] = tt.vis
			t.Cleanup(func() { workspaces["acme"] = platauth.DashboardPublic })
			sink := &MemorySink{}
			proj := newPublished(t, sink, "acme")
			other := newPublished(t, sink, "acme")
			root := bundle.ProjectPrefix("acme", proj.ID)
			require.NotEmpty(t, under(sink, root))
			before := len(sink.Invalidations)

			tt.stop(t, proj)
			c := &Consumer{Publisher: publisher(sink)}
			res, err := c.Revoke(ctx, revoke(proj))
			require.NoError(t, err)
			require.NotNil(t, res)
			assert.Empty(t, under(sink, root), "nothing of the project is left under its prefix")
			assert.NotEmpty(t, under(sink, bundle.ProjectPrefix("acme", other.ID)), "another project's bundles stay")
			assert.Equal(t, len(sink.Deleted), res.Deleted)
			require.Len(t, sink.Invalidations, before+1)
			assert.Equal(t, []string{"/" + root + "*"}, sink.Invalidations[before])

			// Pointers go first, so no build finds a bundle being taken
			// apart; the record sets go last.
			rank := map[string]int{"streams/": 0, "manifests/": 1, "objects/": 2}
			last := 0
			for _, k := range sink.Deleted {
				part := strings.SplitAfterN(strings.TrimPrefix(k, root), "/", 2)[0]
				require.GreaterOrEqual(t, rank[part], last, "%s deleted out of order", k)
				last = rank[part]
			}

			again, err := c.Revoke(ctx, revoke(proj))
			require.NoError(t, err)
			assert.Zero(t, again.Deleted, "a second run finds nothing")
			assert.Len(t, sink.Invalidations, before+2, "an explicit request invalidates again, for a retry after a failed invalidation")
		})
	}

	t.Run("a deleted workspace takes every project's bundles", func(t *testing.T) {
		workspaces["w"] = platauth.DashboardPrivate
		sink := &MemorySink{}
		archived := newPublished(t, sink, "w")
		active := newPublished(t, sink, "w")
		require.NoError(t, cs.ArchiveProject(ctx, archived.ID))
		kept := newPublished(t, sink, "acme")
		stray := bundle.WorkspacePrefix("w") + "stray/streams/main/latest.json"
		sink.Objects[stray] = []byte("{}")
		ev := platev.Event{Type: platev.EventContentRevokeRequested, WorkspaceID: "w", Data: map[string]string{"scope": ScopeWorkspace}}
		c := &Consumer{Publisher: publisher(sink)}

		// A private workspace publishes, and a workspace revocation that
		// arrives while it still exists takes nothing.
		res, err := c.Revoke(ctx, ev)
		require.NoError(t, err)
		assert.Nil(t, res, "a workspace that still exists keeps its bundles, whatever its visibility")
		assert.NotEmpty(t, under(sink, bundle.ProjectPrefix("w", active.ID)))
		assert.Empty(t, sink.Deleted)

		delete(workspaces, "w")
		_, err = publisher(sink).Publishable(ctx, active.ID)
		require.ErrorIs(t, err, ErrNotPublishable, "a project of a deleted workspace does not publish")
		res, err = c.Revoke(ctx, ev)
		require.NoError(t, err)
		assert.Empty(t, under(sink, bundle.WorkspacePrefix("w")), "nothing of the workspace is left")
		assert.NotEmpty(t, under(sink, bundle.ProjectPrefix("acme", kept.ID)), "another workspace's bundles stay")
		assert.Equal(t, "/content/w/*", res.Invalidated)
		assert.Equal(t, []string{"/content/w/*"}, sink.Invalidations[len(sink.Invalidations)-1])
	})

	t.Run("a project that publishes again keeps its bundles", func(t *testing.T) {
		sink := &MemorySink{}
		proj := newPublished(t, sink, "acme")
		require.NoError(t, bars.SetOptIn(ctx, proj.ID, false, "u1", ""))
		require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, "u1", ""))
		c := &Consumer{Publisher: publisher(sink)}
		res, err := c.Revoke(ctx, revoke(proj))
		require.NoError(t, err)
		assert.Nil(t, res)
		assert.NotEmpty(t, under(sink, bundle.ProjectPrefix("acme", proj.ID)))
		assert.Empty(t, sink.Deleted)
	})

	t.Run("a refused publication clears a prefix a lost revocation left", func(t *testing.T) {
		sink := &MemorySink{}
		proj := newPublished(t, sink, "acme")
		require.NoError(t, bars.SetOptIn(ctx, proj.ID, false, "u1", ""))
		c := &Consumer{Publisher: publisher(sink)}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
		t.Cleanup(func() { slog.SetDefault(prev) })
		res, err := c.Run(ctx, platev.Event{Type: platev.EventContentPublishRequested, ProjectID: proj.ID, Actor: "member-7", Data: map[string]string{"stream": "main"}})
		require.NoError(t, err)
		assert.Nil(t, res)
		assert.Empty(t, under(sink, bundle.ProjectPrefix("acme", proj.ID)))

		// An operator sees the refusal at the level prod logs, with why.
		var line map[string]any
		for l := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(l), &m))
			if m["msg"] == "content not published" {
				line = m
			}
		}
		require.NotNil(t, line, "no refusal at INFO in %s", logs.String())
		assert.Equal(t, "INFO", line["level"])
		assert.Equal(t, proj.ID, line["project"])
		assert.Contains(t, line["reason"], "publishing is not turned on for project "+proj.ID)
		assert.NotContains(t, logs.String(), "member-7")
	})
}

// fakeWorkspaces holds team workspaces by id, with each one's visibility. A
// workspace not in it was deleted.
type fakeWorkspaces map[string]platauth.DashboardVisibility

func (f fakeWorkspaces) GetWorkspace(_ context.Context, id string) (*platauth.Workspace, error) {
	v, ok := f[id]
	if !ok {
		return nil, fmt.Errorf("scan workspace: %w", sql.ErrNoRows)
	}
	return &platauth.Workspace{ID: id, Type: platauth.WorkspaceTypeTeam, DashboardVisibility: v}, nil
}

// publicWorkspace is the public team workspace "acme".
func publicWorkspace() fakeWorkspaces {
	return fakeWorkspaces{"acme": platauth.DashboardPublic}
}

// hookedSink calls a hook before each write and each delete reaches the
// sink, for a test that acts in the middle of a publication or revocation.
type hookedSink struct {
	*MemorySink
	beforePut    func(key string)
	beforeDelete func(keys []string)
	put          []string
}

func (h *hookedSink) Put(ctx context.Context, key string, body []byte, contentType, cacheControl string) error {
	if h.beforePut != nil {
		h.beforePut(key)
	}
	h.put = append(h.put, key)
	return h.MemorySink.Put(ctx, key, body, contentType, cacheControl)
}

func (h *hookedSink) Delete(ctx context.Context, keys []string) error {
	if h.beforeDelete != nil {
		h.beforeDelete(keys)
	}
	return h.MemorySink.Delete(ctx, keys)
}

// TestPublisher_SerializesWithRevocation pins the race between a publication
// and a revocation of one project: each holds the project's lock across
// workers while it writes or deletes, and a publication checks the project
// again right before it writes the pointer. A project that stops publishing
// while its bundle is built ends with nothing under its prefix, whether its
// revocation arrives mid-build or is lost.
func TestPublisher_SerializesWithRevocation(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	bars := bstore.NewDeliveryBarStore(db.DB)
	locks := bstore.NewProjectLocks(db.DB, "content-delivery")
	// held reports whether some session holds projectID's lock, from a
	// session of its own.
	held := func(t *testing.T, projectID string) bool {
		t.Helper()
		var got bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, locks.Key(projectID)).Scan(&got))
		if got {
			_, err := db.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, locks.Key(projectID))
			require.NoError(t, err)
		}
		return !got
	}
	newProject := func(t *testing.T) *platstore.Project {
		t.Helper()
		proj := &platstore.Project{WorkspaceID: "acme", Name: t.Name(), DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"qpa"}, DashboardVisibility: "public"}
		require.NoError(t, cs.CreateProject(ctx, proj))
		b := block("hello", "Hello")
		translated(b, "qpa", []model.Run{model.TextR("[Ĥéļļö]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "docs/a.md", []*model.Block{b}))
		require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, "u1", ""))
		return proj
	}
	isManifest := func(key string) bool { return strings.Contains(key, "/manifests/") }
	isPointer := func(key string) bool { return strings.HasSuffix(key, "/latest.json") }

	for _, revocation := range []string{"arrives mid-build", "is lost"} {
		t.Run("a project that stops while its bundle is built, and its revocation "+revocation, func(t *testing.T) {
			proj := newProject(t)
			root := bundle.ProjectPrefix("acme", proj.ID)
			sink := &hookedSink{MemorySink: &MemorySink{}}
			p := &Publisher{Content: cs, Bars: bars, Sink: sink, Workspaces: publicWorkspace(), Locks: locks}
			revoked := make(chan error, 1)
			sink.beforePut = func(key string) {
				if !isManifest(key) {
					return
				}
				assert.True(t, held(t, proj.ID), "the publication holds the project's lock while it writes")
				require.NoError(t, bars.SetOptIn(ctx, proj.ID, false, "u1", ""))
				if revocation == "arrives mid-build" {
					go func() {
						_, err := p.Revoke(ctx, "acme", proj.ID, true)
						revoked <- err
					}()
				}
			}
			sink.beforeDelete = func([]string) {
				assert.True(t, held(t, proj.ID), "a revocation holds the project's lock while it deletes")
			}

			_, err := p.Publish(ctx, Request{Project: proj.ID, Stream: "main"})
			require.ErrorIs(t, err, ErrNotPublishable)
			if revocation == "arrives mid-build" {
				require.NoError(t, <-revoked)
			}
			for _, k := range sink.put {
				assert.False(t, isPointer(k), "no pointer is written for a project that stopped: %s", k)
			}
			var left []string
			for k := range sink.Objects {
				if strings.HasPrefix(k, root) {
					left = append(left, k)
				}
			}
			assert.Empty(t, left, "nothing of the project is left under its prefix")
			assert.False(t, held(t, proj.ID), "the lock is released")
		})
	}
}

// TestDeliveryBars_DefaultsAndHistory pins the bar store: a language with no
// bar has its default, a set bar is in force, and a bar that names an origin
// or review state that does not exist is refused.
func TestDeliveryBars_DefaultsAndHistory(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	proj := &platstore.Project{WorkspaceID: "acme", Name: "Docs", DefaultSourceLanguage: "en"}
	require.NoError(t, cs.CreateProject(ctx, proj))
	bars := bstore.NewDeliveryBarStore(db.DB)

	got, err := bars.Current(ctx, proj.ID, []string{"nb", "qpa"})
	require.NoError(t, err)
	assert.Equal(t, bundle.Bar{MinReview: "translated", NoFailingChecks: true, Default: true}, got["nb"].Bar)
	assert.Equal(t, bundle.Bar{NoFailingChecks: true, Default: true}, got["qpa"].Bar)
	assert.Equal(t, "default", got["nb"].SetBy)

	require.NoError(t, bars.Set(ctx, proj.ID, "nb", bundle.Bar{Origins: []string{"human", "memory"}, MinReview: "established"}, "u1", "reviewed only"))
	got, err = bars.Current(ctx, proj.ID, []string{"nb"})
	require.NoError(t, err)
	assert.Equal(t, bundle.Bar{Origins: []string{"human", "memory"}, MinReview: "established"}, got["nb"].Bar)
	assert.Equal(t, "u1", got["nb"].SetBy)
	assert.Equal(t, "reviewed only", got["nb"].Reason)

	require.ErrorContains(t, bars.Set(ctx, proj.ID, "nb", bundle.Bar{Origins: []string{"robot"}}, "u1", ""), "origin")
	require.ErrorContains(t, bars.Set(ctx, proj.ID, "nb", bundle.Bar{MinReview: "perfect"}, "u1", ""), "review state")
}
