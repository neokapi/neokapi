package source

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// sourceRev is the revision of a plain-text source under the project's source
// language, en: the basis a checkout records and the revision a venue holds.
func sourceRev(text string) string {
	return venue.SourceRevision(model.NewBlock("", text), "en")
}

// targetRev is the revision of a plain-text French translation.
func targetRev(text string) string {
	return model.RunsRevision(model.Variant("fr"), []model.Run{model.TextR(text)})
}

// applyFrench rewrites the French translation of the greeting through the
// change service, as a person's kapi apply does.
func applyFrench(t *testing.T, c *Connector, text string) {
	t.Helper()
	ctx := context.Background()
	svc, err := c.app.ChangeService(ctx, host.ChangeServiceOptions{Project: c.project.RecipePath(), SourceLocale: "en"})
	require.NoError(t, err)
	fr := model.EditionKey{Locale: "fr"}
	var read change.BlockRead
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: "locales/en.json", Editions: []model.EditionKey{fr}},
		func(_ *model.Block, r change.BlockRead) error {
			if r.Ref.Block == "greeting" {
				read = r
			}
			return nil
		})
	require.NoError(t, err)
	res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{{
		Kind: change.KindSetContent, At: change.Ref{Doc: "locales/en.json", Block: "greeting", Edition: fr},
		IfMatch: read.Editions["fr"].Rev, Body: &change.SetContent{Text: &text},
	}}}, change.Actor{Kind: change.ActorPerson})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
}

// A push carries the recorded write of each translation the checkout holds,
// beside its decisions, until the venue has applied a push that carried it,
// and again when it changes.
func TestPush_SendsTheEditionWritesUntilTheVenueAppliedThem(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := translatedCheckout(t, srv)
	up(t, conn)

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, srv.writesSent, "the translations the run wrote go with the push")

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, srv.writesSent, "the venue applied them, and nothing moved")

	applyFrench(t, conn, "Salut tout le monde")
	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, 3, srv.writesSent, "the write that changed goes again, alone")
}

// The block history is shared by every branch of a checkout, so the latest
// write of a translation can be another branch's. After a checkout of a branch
// a pass wrote earlier, the push sends the write that left the translation the
// checkout holds: that pass's, with the source it was made from.
func TestPush_SendsTheWriteOfTheTranslationTheCheckoutHolds(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := translatedCheckout(t, srv)
	en := filepath.Join(conn.project.Root, "locales", "en.json")
	fr := filepath.Join(conn.project.Root, "locales", "fr.json")

	// Branch A, translated by a pass.
	up(t, conn)
	enA, err := os.ReadFile(en)
	require.NoError(t, err)
	frA, err := os.ReadFile(fr)
	require.NoError(t, err)

	// Branch B rewords the greeting, and a pass translates it.
	require.NoError(t, os.WriteFile(en, []byte(`{"greeting": "Hello there", "farewell": "Goodbye now"}`+"\n"), 0o644))
	up(t, conn)

	// git checkout A.
	require.NoError(t, os.WriteFile(en, enA, 0o644))
	require.NoError(t, os.WriteFile(fr, frA, 0o644))
	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)

	var greeting *venue.EditionWrite
	for i, w := range srv.writes {
		if w.Unit == filedAs(t, conn, "locales/en.json", "greeting") {
			greeting = &srv.writes[i]
		}
	}
	require.NotNil(t, greeting)
	assert.Equal(t, venue.WriterTool, greeting.Writer, "the pass on A wrote it")
	assert.Equal(t, sourceRev("Hello world"), greeting.Basis, "from the source branch A holds")
	b := &model.Block{}
	var held map[string]string
	require.NoError(t, json.Unmarshal(frA, &held))
	b.SetTargetText("fr", held["greeting"])
	assert.Equal(t, model.EditionRevision(b, model.EditionKey{Locale: "fr"}), greeting.Revision, "the translation A holds")
}

// translatedCheckout is a checkout of proj1 on srv whose English catalog a
// pseudo-translation flow translates into French.
func translatedCheckout(t *testing.T, srv *refServer) *Connector {
	t.Helper()
	return checkoutOf(t, srv, "en",
		map[string]string{"locales/en.json": `{"greeting": "Hello world", "farewell": "Goodbye now"}` + "\n"},
		coreproj.Collection{Name: "app", Path: "locales/en.json", Target: "locales/{lang}.json"})
}

// checkoutOf is a checkout of proj1 on srv, written in source, holding files
// and claiming them by collections, which a pseudo-translation flow
// translates into French.
func checkoutOf(t *testing.T, srv *refServer, source model.LocaleID, files map[string]string, collections ...coreproj.Collection) *Connector {
	t.Helper()
	return checkoutAt(t, srv.URL, "/projects/proj1", "proj1", "test-token", source, files, collections...)
}

// checkoutAt is checkoutOf for the project at serverURL+projectPath, whose id
// is projectID, reached with token.
func checkoutAt(t *testing.T, serverURL, projectPath, projectID, token string, source model.LocaleID, files map[string]string, collections ...coreproj.Collection) *Connector {
	t.Helper()
	devenvtest.DataRoot(t)
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())
	t.Setenv("KAPI_NO_PROJECT", "1")
	root := t.TempDir()
	for name, body := range files {
		abs := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte(body), 0o644))
	}
	recipe := &bproject.Recipe{
		Defaults: coreproj.Defaults{
			SourceLanguage: source, TargetLanguages: []model.LocaleID{"fr"}, Flow: "pseudo",
			TranslateAfter: string(model.TranslateAfterNone), Materialize: coreproj.MaterializeManual,
		},
		Collections: collections,
		Flows:       map[string]*flow.StepsSpec{"pseudo": {Steps: []flow.FlowStep{{Tool: "pseudo-translate"}}}},
		Server:      &bproject.ServerSpec{URL: serverURL + projectPath, Stream: "main"},
	}
	proj, err := bproject.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	client := apiclient.NewProjectBearerClient(serverURL, projectID, token)
	client.SetStream("main")
	a := testApp(t)
	a.InitRegistries()
	a.SourceLang = string(source)
	return &Connector{
		app: a, project: proj, client: client, formatReg: reg,
		cache:  bproject.LoadSyncCache(proj.Layout),
		refs:   refcache.Load(proj.Layout, config.NormalizeServerURL(serverURL), projectID),
		stream: "main", maxBatch: 1000,
	}
}

// up runs one convergence pass on the checkout, as kapi up does.
func up(t *testing.T, c *Connector) {
	t.Helper()
	cmd := host.NewEnvCommand(context.Background(), "up")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	c.app.AddFlowRunFlags(cmd)
	host.AddUpFlags(cmd)
	host.AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set("project", c.project.RecipePath()))
	proj, err := coreproj.Load(c.project.RecipePath())
	require.NoError(t, err)
	require.NoError(t, c.app.RunDefaultFlowConverge(cmd, proj, c.project.RecipePath(), host.ConvergeOptions{MaxPasses: 1}))
}

// A pull brings down a venue's translation, and the venue's record says which
// source it made it from. Where that is the source the checkout holds, the
// pull records it as the translation's basis, and a later source edit here is
// drift. Where the venue does not know, the pull records none, and the checkout
// claims nothing about the translation. Either way the push names no source
// for a pulled translation: the venue keeps its own record of what it made.
// Where it is another wording, the pull holds the translation back and writes
// nothing.
func TestPull_RecordsTheBasisTheVenueGaveATranslation(t *testing.T) {
	cases := []struct {
		name      string
		venue     string // the source the venue's record says it translated
		basis     bool
		held      bool
		staleNext int
	}{
		{name: "the venue made it from the source the checkout holds", venue: "Hello there", basis: true, staleNext: 1},
		{name: "the venue made it from another wording", venue: "Hello world", held: true},
		{name: "the venue does not know its source"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
			conn := translatedCheckout(t, srv)
			ctx := context.Background()
			require.NoError(t, os.WriteFile(filepath.Join(conn.project.Root, "locales", "en.json"),
				[]byte(`{"greeting": "Hello there", "farewell": "Goodbye now"}`+"\n"), 0o644))
			fr := model.EditionKey{Locale: "fr"}
			sent := &model.Block{ID: "row-greeting", Name: "greeting", Translatable: true, SourceLocale: "en"}
			sent.SetSourceText("Hello there")
			made := model.Edition{Runs: []model.Run{model.TextR("Bonjour le monde")}}
			if tc.venue != "" {
				made.Derived = &model.Derivation{Rev: sourceRev(tc.venue)}
			}
			sent.SetTargetEdition(fr, made)
			blocks := []apiclient.SyncBlock{apiclient.BlockToSyncBlock(sent, "locales/en.json")}
			gate := newPullGateFor(blocks, "fr")
			gate.record = conn.recordedHolds(ctx, blocks, "fr", nil, false, nil)
			greeting := func() change.BlockRead {
				svc, err := conn.app.ChangeService(ctx, host.ChangeServiceOptions{Project: conn.project.RecipePath(), SourceLocale: "en"})
				require.NoError(t, err)
				var read change.BlockRead
				_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: "locales/en.json", Editions: []model.EditionKey{fr}},
					func(_ *model.Block, r change.BlockRead) error {
						if r.Ref.Block == "greeting" {
							read = r
						}
						return nil
					})
				require.NoError(t, err)
				return read
			}
			wrote, refused, err := conn.pullEdition(ctx, newPullServices(), "locales/en.json", "fr", pulledTargets(blocks, "fr"), gate, nil, pulledBases(blocks, "fr", nil), pulledOrigins(blocks, "fr"), nil)
			require.NoError(t, err)
			if tc.held {
				require.False(t, wrote)
				require.Len(t, refused, 1)
				assert.Equal(t, gateStale, refused[0].hold.Rule)
				assert.Empty(t, greeting().Editions["fr"].Rev, "the checkout held no translation, and holds none")
				return
			}
			require.Empty(t, refused)
			require.True(t, wrote)

			read := greeting()
			require.NotEmpty(t, read.Editions["fr"].Rev)
			if tc.basis {
				assert.Equal(t, read.Rev, read.Editions["fr"].Basis, "made from the source the checkout holds")
			} else {
				assert.Empty(t, read.Editions["fr"].Basis, "the checkout knows no source it was made from")
			}

			_, err = conn.Push(ctx, venueconn.PushOptions{})
			require.NoError(t, err)
			require.Len(t, srv.writes, 1)
			w := srv.writes[0]
			assert.Equal(t, venue.WriterTool, w.Writer)
			assert.Equal(t, venue.OriginPull, w.Origin)
			assert.Equal(t, read.Editions["fr"].Rev, w.Revision)
			assert.Empty(t, w.Basis, "the push names no source for it")
			assert.False(t, w.Produced(), "the venue marks no draft for it")
			assert.False(t, w.KnowsNoBasis(), "and keeps its own basis")
			writes, how, err := conn.projectEditionWrites(ctx, map[string][]*model.Block{"locales/en.json": {sent}}, map[*model.Block]string{sent: "greeting"})
			require.NoError(t, err)
			assert.Len(t, writes, 1)
			assert.Empty(t, how, "the checkout knows that it pulled it, and not how it was made")

			require.NoError(t, os.WriteFile(filepath.Join(conn.project.Root, "locales", "en.json"),
				[]byte(`{"greeting": "Hello, everyone", "farewell": "Goodbye now"}`+"\n"), 0o644))
			plan, err := conn.app.UpPlan(ctx, conn.project.RecipePath(), "en")
			require.NoError(t, err)
			assert.Equal(t, tc.staleNext, plan.Totals.Stale, "a source edit after the pull")
		})
	}
}

// Who made a pulled translation is for the merge, the review and the run. The
// push sends the same write for it, and the plan and the coverage count it the
// same while its source stays. Once the source changes, a run translates again
// what a model made, and leaves what a person or an agent wrote.
func TestPull_TheMakerOfATranslationChangesNoPush(t *testing.T) {
	type outcome struct {
		write         venue.EditionWrite
		how           map[[3]string]model.Origin
		pulled, moved host.UpPlanScope
		coverage      []host.LocaleCoverage
	}
	after := func(t *testing.T, made model.Origin) outcome {
		t.Helper()
		devenvtest.AnotherDataRoot(t) // the record of one case is not that of another
		ctx := t.Context()
		srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
		conn := translatedCheckout(t, srv)
		sent := &model.Block{ID: "row-greeting", Name: "greeting", Translatable: true, SourceLocale: "en"}
		sent.SetSourceText("Hello world")
		sent.SetTargetEdition(model.EditionKey{Locale: "fr"}, model.Edition{
			Runs: []model.Run{model.TextR("Bonjour le monde")}, Origin: made, Derived: &model.Derivation{Rev: sourceRev("Hello world")}})
		blocks := []apiclient.SyncBlock{apiclient.BlockToSyncBlock(sent, "locales/en.json")}
		gate := newPullGateFor(blocks, "fr")
		gate.record = conn.recordedHolds(ctx, blocks, "fr", nil, false, nil)
		wrote, refused, err := conn.pullEdition(ctx, newPullServices(), "locales/en.json", "fr", pulledTargets(blocks, "fr"), gate, nil,
			pulledBases(blocks, "fr", nil), pulledOrigins(blocks, "fr"), nil)
		require.NoError(t, err)
		require.True(t, wrote)
		require.Empty(t, refused)

		var out outcome
		_, err = conn.Push(ctx, venueconn.PushOptions{})
		require.NoError(t, err)
		require.Len(t, srv.writes, 1)
		out.write = srv.writes[0]
		_, out.how, err = conn.projectEditionWrites(ctx, map[string][]*model.Block{"locales/en.json": {sent}}, map[*model.Block]string{sent: "greeting"})
		require.NoError(t, err)
		units, err := conn.app.UnitsFromProject(&conn.project.Recipe.KapiProject, conn.project.Root, "")
		require.NoError(t, err)
		out.coverage, err = conn.app.ComputeShipCoverage(ctx, &conn.project.Recipe.KapiProject, conn.project.Root, units, nil)
		require.NoError(t, err)
		plan, err := conn.app.UpPlan(ctx, conn.project.RecipePath(), "en")
		require.NoError(t, err)
		out.pulled = plan.Totals
		require.NoError(t, os.WriteFile(filepath.Join(conn.project.Root, "locales", "en.json"),
			[]byte(`{"greeting": "Hello, everyone", "farewell": "Goodbye now"}`+"\n"), 0o644))
		plan, err = conn.app.UpPlan(ctx, conn.project.RecipePath(), "en")
		require.NoError(t, err)
		out.moved = plan.Totals
		return out
	}
	unknown := after(t, model.Origin{})
	assert.Equal(t, venue.WriterTool, unknown.write.Writer)
	assert.Equal(t, venue.OriginPull, unknown.write.Origin)
	assert.Empty(t, unknown.write.GoverningFingerprint)
	assert.Empty(t, unknown.how)
	assert.Equal(t, 1, unknown.moved.Stale)
	assert.Zero(t, unknown.moved.LeftForPerson)
	for name, tc := range map[string]struct {
		made    model.Origin
		written bool
	}{
		"a person": {made: model.Origin{Kind: model.OriginHuman}, written: true},
		"an agent": {made: model.Origin{Kind: model.OriginAgent, Engine: "claude"}, written: true},
		"a model":  {made: model.Origin{Kind: model.OriginAI, Engine: "demo", Tool: "translate", ContextFingerprint: "of-the-venue"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := after(t, tc.made)
			if tc.written {
				assert.Zero(t, got.moved.Stale)
				assert.Equal(t, 1, got.moved.LeftForPerson, "a run leaves what somebody wrote")
				assert.Equal(t, unknown.moved.AIRemaining-1, got.moved.AIRemaining)
				got.moved = unknown.moved
			}
			assert.Equal(t, unknown, got)
		})
	}
}

// pulledBases reads the venue's record of each pulled translation: the source
// a decision or a draft of the venue's names, while the record describes the
// translation pulled.
func TestPulledBases_NameTheSourceTheVenueRecorded(t *testing.T) {
	block := func(name, source, target string) apiclient.SyncBlock {
		b := &model.Block{ID: "row-" + name, Name: name, Translatable: true}
		b.SetSourceText(source)
		b.SetTargetText("fr", target)
		return apiclient.BlockToSyncBlock(b, "locales/en.json")
	}
	record := func(unit, source, target string) venue.UnitDecision {
		return venue.UnitDecision{ItemName: "locales/en.json", Unit: unit, Variant: "fr",
			Basis: sourceRev(source), Revision: targetRev(target)}
	}
	blocks := []apiclient.SyncBlock{
		block("greeting", "Hello world", "Bonjour le monde"),
		block("farewell", "Goodbye now", "Au revoir"),
		block("thanks", "Thank you", "Merci"),
		block("title", "Welcome", "Bienvenue"),
	}
	revisioned := record("title", "Welcome", "Bienvenue")
	revisioned.Revision = "r:0000000000000000" // a record of another translation, by revision
	got := pulledBases(blocks, "fr", []venue.UnitDecision{
		record("greeting", "Hello", "Bonjour le monde"),
		record("farewell", "Goodbye now", "Salut"), // a record of another translation
		{ItemName: "locales/en.json", Unit: "thanks", Variant: "fr", Revision: targetRev("Merci")},
		revisioned,
	})
	assert.Equal(t, map[string]pulledBasis{targetMatchKey("greeting", nil): pulledBasis(sourceRev("Hello"))}, got)
}

// A translation the venue holds no decision on still carries the derivation it
// was made from across the wire, and the pull records it as the basis when it
// names the edition the block is written in. One derived from a tone edition
// names no source the checkout holds.
func TestPulledBases_FallsBackToTheCarriedDerivation(t *testing.T) {
	block := func(name, source, target string, d *model.Derivation) apiclient.SyncBlock {
		b := &model.Block{ID: "row-" + name, Name: name, Translatable: true, SourceLocale: "en"}
		b.SetSourceText(source)
		b.SetTargetEdition(model.EditionKey{Locale: "fr"}, model.Edition{Runs: []model.Run{model.TextR(target)}, Derived: d})
		return apiclient.BlockToSyncBlock(b, "locales/en.json")
	}
	blocks := []apiclient.SyncBlock{
		block("greeting", "Hello world", "Bonjour le monde", &model.Derivation{Rev: "r:1111111111111111"}),
		block("farewell", "Goodbye now", "Au revoir", &model.Derivation{From: model.EditionKey{Locale: "en"}, Rev: "r:2222222222222222"}),
		block("thanks", "Thank you", "Merci", &model.Derivation{From: model.EditionKey{Locale: "en", Tone: "formal"}, Rev: "r:3333333333333333"}),
		block("title", "Welcome", "Bienvenue", nil),
	}
	got := pulledBases(blocks, "fr", nil)
	assert.Equal(t, map[string]pulledBasis{
		targetMatchKey("greeting", nil): "r:1111111111111111",
		targetMatchKey("farewell", nil): "r:2222222222222222",
	}, got)
}

// A venue's record names the source by revision: the basis names the source
// the checkout holds while the revision does, under any key a read of the
// document gives it, and a link moved in the source means it names another.
func TestPulledBasis_NamesTheSourceByRevision(t *testing.T) {
	link := func(href string) []model.Run {
		return []model.Run{
			model.TextR("Read the "),
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link", Data: `<a href="` + href + `">`}),
			model.TextR("guide"),
			model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link", Data: "</a>"}),
		}
	}
	held := model.NewRunsBlock("tu1", link("https://a.example"))
	held.SourceLocale = "en"
	venueRead := model.NewRunsBlock("tu1", link("https://a.example"))
	basis := pulledBasis(model.EditionRevision(venueRead, model.EditionKey{}))
	assert.True(t, basis.names(held, "en"), "the venue read the source under no language; the content is the one held")

	moved := model.NewRunsBlock("tu1", link("https://b.example"))
	moved.SourceLocale = "en"
	assert.False(t, basis.names(moved, "en"), "the link moved under the venue's translation")
	assert.True(t, pulledBasis(venue.SourceRevision(moved, "en")).names(moved, "en"),
		"the venue's revision of the source under the project's language names it")
	assert.False(t, pulledBasis("").names(held, "en"), "a record that names no source names none")
}

// After kapi up, the push carries how each translation was written: the source
// the run made it from, and that a tool in the flow wrote it. After a person
// rewrites one, the push says the person wrote it, from the source in front of
// them.
func TestPush_CarriesHowEachTranslationWasWritten(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := translatedCheckout(t, srv)
	up(t, conn)

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.Len(t, srv.writes, 2, "one write for each translation the run produced")
	sources := map[string]string{"greeting": "Hello world", "farewell": "Goodbye now"}
	svc, err := conn.app.ChangeService(context.Background(), host.ChangeServiceOptions{Project: conn.project.RecipePath(), SourceLocale: "en"})
	require.NoError(t, err)
	fr := model.EditionKey{Locale: "fr"}
	reads := map[string]change.BlockRead{}
	_, err = svc.ReadEach(context.Background(), change.ReadRequest{Doc: "locales/en.json", Editions: []model.EditionKey{fr}},
		func(_ *model.Block, r change.BlockRead) error {
			reads[r.Ref.Block] = r
			return nil
		})
	require.NoError(t, err)
	localOf := map[string]string{}
	for key := range sources {
		localOf[filedAs(t, conn, "locales/en.json", key)] = key
	}
	for _, w := range srv.writes {
		local := localOf[w.Unit]
		assert.Equal(t, "locales/en.json", w.ItemName)
		assert.Equal(t, "fr", w.Variant)
		assert.Equal(t, venue.WriterTool, w.Writer, "%s: a tool in the flow wrote it", local)
		assert.Equal(t, "flow:pseudo", w.Origin)
		assert.Equal(t, sourceRev(sources[local]), w.Basis, "%s: the source the run made it from", local)
		assert.Equal(t, reads[local].Editions["fr"].Rev, w.Revision, "%s: the translation on disk", local)
		assert.False(t, w.ByHand())
	}

	// A person rewrites the greeting's translation through kapi apply, in a
	// project a voice governs by now.
	proj, err := coreproj.Load(conn.project.RecipePath())
	require.NoError(t, err)
	proj.Defaults.Voice = &coreproj.VoiceBinding{Pack: "technical-docs"}
	require.NoError(t, coreproj.Save(conn.project.RecipePath(), proj))
	text := "Bonjour tout le monde"
	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{{
		Kind: change.KindSetContent, At: change.Ref{Doc: "locales/en.json", Block: "greeting", Edition: fr},
		IfMatch: reads["greeting"].Editions["fr"].Rev, Body: &change.SetContent{Text: &text},
	}}}, change.Actor{Kind: change.ActorPerson})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.Len(t, srv.writes, 1, "the venue applied the other write, which has not changed")
	var greeting *venue.EditionWrite
	for i, w := range srv.writes {
		if w.Unit == filedAs(t, conn, "locales/en.json", "greeting") {
			greeting = &srv.writes[i]
		}
	}
	require.NotNil(t, greeting, "the push carries the new write")
	assert.Equal(t, venue.WriterPerson, greeting.Writer)
	assert.Equal(t, "apply", greeting.Origin)
	assert.Equal(t, sourceRev("Hello world"), greeting.Basis, "the source in front of the person who wrote it")
	assert.True(t, greeting.ByHand(), "the pusher wrote it")
	assert.Empty(t, greeting.GoverningFingerprint, "a tool's write alone names the context it was produced under")
}
