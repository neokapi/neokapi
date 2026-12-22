//go:build !js

package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
)

func aspect(t *testing.T, ans *contextnav.ExplainAnswer, name string) contextnav.Aspect {
	t.Helper()
	for _, a := range ans.Aspects {
		if a.Aspect == name {
			return a
		}
	}
	t.Fatalf("no %s aspect in %+v", name, ans.Aspects)
	return contextnav.Aspect{}
}

func TestContextExplainTracesAFileAndABlock(t *testing.T) {
	a, p, cmd := navFixture(t)
	key := blockKeyOf(t, a, cmd, "docs/guide.md", "content memory")
	before := storeDigest(t, a, p)

	file, err := a.ContextExplain(t.Context(), cmd, contextnav.ExplainRequest{Path: "docs/guide.md"})
	require.NoError(t, err)
	assert.Equal(t, "support/docs", file.Point)
	assert.Equal(t, "file", file.ResolvesThrough)
	voice := aspect(t, file, contextnav.AspectVoice)
	assert.Equal(t, contextnav.AspectResolved, voice.Status)
	require.Len(t, voice.Layers, 2, "the collection's channel and the project default; the item declares none")
	assert.Equal(t, contextnav.LayerGoverns, voice.Layers[0].State, "the collection's channel governs")
	assert.Equal(t, "collections[0].channel", voice.Layers[0].Field)
	assert.Equal(t, "support/docs", voice.Layers[0].Point)
	assert.Equal(t, contextnav.LayerNotReached, voice.Layers[1].State)
	assert.Equal(t, "fjordline", voice.Binding, "the support profile binds no voice, so defaults.voice applies")
	assert.Equal(t, "defaults.voice", voice.BindingField)
	terms := aspect(t, file, contextnav.AspectTerms)
	assert.Equal(t, "project terms", terms.Binding)
	spans := aspect(t, file, contextnav.AspectSpanRules)
	assert.Equal(t, contextnav.AspectResolved, spans.Status)
	assert.Equal(t, voice.Layers, spans.Layers, "span rules resolve with the voice profile that governs")
	assert.Empty(t, spans.Binding, "the answer reads no profile, so it names none as holding span rules")
	assert.Contains(t, spans.Note, "fjordline")
	constraints := aspect(t, file, contextnav.AspectConstraints)
	assert.Equal(t, contextnav.AspectResolved, constraints.Status)
	assert.Nil(t, constraints.Constraint, "the fixture binds no constraint")

	block, err := a.ContextExplain(t.Context(), cmd, contextnav.ExplainRequest{Block: key})
	require.NoError(t, err)
	assert.Equal(t, "docs/guide.md", block.Document, "a block resolves through its file")
	assert.Equal(t, file.Aspects, block.Aspects)
	assert.NotEmpty(t, block.Notes)

	app, err := a.ContextExplain(t.Context(), cmd, contextnav.ExplainRequest{Path: "app/en.json"})
	require.NoError(t, err)
	assert.Empty(t, app.Point, "the app catalog sits at the project default")
	assert.Equal(t, contextnav.LayerGoverns, aspect(t, app, contextnav.AspectVoice).Layers[0].State)

	assert.Equal(t, before, storeDigest(t, a, p), "explain wrote nothing")

	// The channel's surface, refined by the docs folder's context file, is reported
	// with the keys it was layered from.
	raw, err := os.ReadFile(p.Recipe)
	require.NoError(t, err)
	recipe := strings.Replace(string(raw), "    channels: [docs]\n",
		"    channels:\n      - id: docs\n        surface: reader\n", 1)
	require.NotEqual(t, string(raw), recipe)
	require.NoError(t, os.WriteFile(p.Recipe, []byte(recipe), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(p.Recipe), "docs", project.ContextFileName), []byte("max_chars: 80\nkind: paragraph\n"), 0o644))
	bound, err := a.ContextExplain(t.Context(), cmd, contextnav.ExplainRequest{Path: "docs/guide.md"})
	require.NoError(t, err)
	c := aspect(t, bound, contextnav.AspectConstraints)
	require.NotNil(t, c.Constraint)
	assert.Equal(t, 80, c.Constraint.MaxChars, "the context file's hard limit")
	assert.Equal(t, "paragraph", c.Constraint.Kind)
	assert.Equal(t, "reader", c.Constraint.Surface, "and the channel's surface still applies")
	assert.Equal(t, "docs/.kapictx.yaml", c.BindingField)
	fields := []string{}
	for _, l := range c.Layers {
		fields = append(fields, l.Field)
	}
	assert.Equal(t, []string{"profiles.support.channels[0].surface", "docs/.kapictx.yaml"}, fields)
}

// approveBerth approves the app catalog's one nb translation the way a review
// surface does: a decide operation through the change service.
func approveBerth(t *testing.T, a *host.App, p facetest.Project) {
	t.Helper()
	ctx := t.Context()
	edition := model.EditionKey{Locale: "nb"}
	svc, err := a.ChangeService(ctx, host.ChangeServiceOptions{Project: p.Recipe, Origin: "test", TargetLocale: edition.Locale})
	require.NoError(t, err)
	page, err := svc.Read(ctx, change.ReadRequest{Doc: "app/nb.json", Blocks: []string{"berth"}, Editions: []model.EditionKey{edition}})
	require.NoError(t, err)
	require.NotEmpty(t, page.Blocks)
	b := page.Blocks[0]
	at, rev := b.Ref, b.Rev
	if at.Edition.Canonical() != edition.Canonical() {
		at.Edition, rev = edition, model.AbsentRevision
		if ed, ok := b.Editions[at.EditionText()]; ok {
			rev = ed.Rev
		}
	}
	res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{
		{Kind: change.KindDecide, At: at, IfMatch: rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
	}}, change.Actor{Kind: change.ActorPerson})
	require.NoError(t, err)
	require.Equal(t, change.OpApplied, res.Ops[0].Status, "%+v", res.Ops[0].Error)
}

func decisionID(t *testing.T, a *host.App, cmd host.Command) string {
	t.Helper()
	src, done, err := a.ContextNavSources(t.Context(), cmd)
	defer done()
	require.NoError(t, err)
	ds, _, err := src.Decisions.DecisionsBy(t.Context(), "", 10)
	require.NoError(t, err)
	require.Len(t, ds, 1)
	return contextnav.DecisionRefID(ds[0].Document, ds[0].Unit, ds[0].Variant)
}

func TestContextDecisionContextReconstructsTheDecisionsInstant(t *testing.T) {
	a, p, cmd := navFixture(t)
	approveBerth(t, a, p)
	id := decisionID(t, a, cmd)
	before := storeDigest(t, a, p)

	ans, err := a.ContextDecisionContext(t.Context(), cmd, contextnav.DecisionContextRequest{Decision: id})
	require.NoError(t, err)
	require.NotEmpty(t, ans.Decision.GoverningFingerprint, "an approval records what governed it")
	assert.Equal(t, contextnav.CheckMatches, ans.Check, "%+v", ans.Notes)
	require.NotNil(t, ans.Then)
	require.NotNil(t, ans.Now)
	assert.Equal(t, ans.Then.Fingerprint, ans.Now.Fingerprint, "nothing has moved since")
	assert.Empty(t, ans.Changes)
	wire, err := json.Marshal(ans)
	require.NoError(t, err)
	assert.Contains(t, string(wire), `"changes":[]`, "no change is an empty list on the wire, never null")
	require.NotNil(t, ans.Then.Voice)
	assert.Equal(t, before, storeDigest(t, a, p), "the decision context wrote nothing")

	// Move the context: a new revision of the voice and a new term.
	require.NoError(t, os.WriteFile(p.Abs(".kapi/voice.yaml"), []byte(`name: Fjordline
description: Plain, exact writing for people in a hurry.
tone:
  personality: [clear, restrained]
  formality: formal
`), 0o644))
	var file map[string]any
	raw, err := os.ReadFile(p.Abs(".kapi/terms.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &file))
	file["concepts"] = append(file["concepts"].([]any), map[string]any{
		"id": "c-quay",
		"terms": []any{
			map[string]any{"text": "quay", "locale": "en", "status": "preferred"},
			map[string]any{"text": "kai", "locale": "nb", "status": "preferred"},
		},
	})
	raw, err = json.Marshal(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p.Abs(".kapi/terms.json"), raw, 0o644))
	_, err = a.ImportProjectContext(t.Context(), p.Recipe, host.ContextImportRequest{})
	require.NoError(t, err)

	moved := storeDigest(t, a, p)
	later, err := a.ContextDecisionContext(t.Context(), cmd, contextnav.DecisionContextRequest{Decision: id})
	require.NoError(t, err)
	assert.Equal(t, contextnav.CheckMatches, later.Check, "the reconstruction still matches what the decision recorded: %+v", later.Notes)
	assert.Equal(t, ans.Then.Fingerprint, later.Then.Fingerprint)
	assert.NotEqual(t, later.Then.Fingerprint, later.Now.Fingerprint, "the context has moved since")
	assert.Equal(t, later.Then.Voice.Revision+1, later.Now.Voice.Revision)
	aspects := map[string]bool{}
	for _, c := range later.Changes {
		aspects[c.Aspect] = true
	}
	assert.True(t, aspects["voice"], "%+v", later.Changes)
	assert.True(t, aspects["terms"], "%+v", later.Changes)
	assert.Equal(t, moved, storeDigest(t, a, p), "the decision context wrote nothing")
}
