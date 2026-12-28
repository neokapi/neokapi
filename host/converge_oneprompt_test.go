package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// withheldLanguage is a project with a ship gate that asks for an approval of
// every text. So a run withholds each new Norwegian translation.
type withheldLanguage struct {
	t      *testing.T
	a      *App
	cmd    *EnvCommand
	recipe string
	dir    string

	mu      sync.Mutex
	prompts []string
}

const (
	offlineBefore = "Compass cannot reach Tidewatch."
	offlineAfter  = "The terminal is offline."
)

// newWithheldLanguage decides on the translation of the first text. wording is
// what a tool wrote there before, or "" for the draft of the first run. Nobody
// decides on the second text, so the gate withholds the language. With file, the
// language was delivered before the gate, and its file keeps what it had.
func newWithheldLanguage(t *testing.T, file bool, wording string, outcome change.Outcome) *withheldLanguage {
	t.Helper()
	p := &withheldLanguage{t: t}
	p.a, p.cmd, p.recipe, p.dir = newLoopProject(t, nil)
	p.source(offlineBefore)
	// The previous version goes to the model where a voice or a term applies.
	writeVoiceProfile(t, p.dir, "name: Plain\nstyle:\n  prohibited_patterns:\n    - regex: '(?i)\\bsimply\\b'\n")
	readProjectContext(t, p.dir)
	withhold := gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}
	if file {
		p.configure(gate.Gate{"translated": {Pct: 100}})
		p.up()
		require.FileExists(t, p.target(), "the first run delivers the language")
	} else {
		p.configure(withhold)
		p.up()
		require.NoFileExists(t, p.target(), "the first run keeps the drafts")
	}

	apply := func(who change.Actor, op func(at change.Ref, rev, basis string) change.Op) {
		t.Helper()
		svc, err := p.a.ChangeService(t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "desktop"})
		require.NoError(t, err)
		page, err := svc.Read(t.Context(), change.ReadRequest{Doc: "src/app.json", Blocks: []string{"offline"}, Editions: []model.EditionKey{{Locale: "nb"}}})
		require.NoError(t, err)
		require.Len(t, page.Blocks, 1)
		at := page.Blocks[0].Ref
		at.Edition = model.EditionKey{Locale: "nb"}
		res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{op(at, page.Blocks[0].Editions["nb"].Rev, page.Blocks[0].Rev)}}, who)
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	}
	if wording != "" {
		apply(change.Actor{Kind: change.ActorTool, Name: "translate"}, func(at change.Ref, rev, _ string) change.Op { return setTo(at, rev, wording) })
	}
	apply(changePerson, func(at change.Ref, rev, basis string) change.Op {
		return change.Op{Kind: change.KindDecide, At: at, IfMatch: rev, Basis: basis, Body: &change.Decide{Outcome: outcome}}
	})

	p.configure(withhold)
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		p.mu.Lock()
		defer p.mu.Unlock()
		var text strings.Builder
		for _, m := range ex.Messages {
			text.WriteString(m.Text() + "\n")
		}
		p.prompts = append(p.prompts, text.String())
	}))
	return p
}

func (p *withheldLanguage) configure(ship gate.Gate) {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	proj.Defaults.TargetLanguages = []model.LocaleID{"nb"}
	proj.Defaults.Materialize = project.MaterializeOnConverge
	proj.Flows["translate"] = &flow.StepsSpec{Steps: []flow.FlowStep{
		{Tool: "recycle", Config: map[string]any{"fill_target": true}},
		{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
	}}
	proj.ShipGate = ship
	require.NoError(p.t, project.Save(p.recipe, proj))
}

func (p *withheldLanguage) source(offline string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "src", "app.json"), []byte(`{"offline":"`+offline+`","save":"Save"}`), 0o644))
}

func (p *withheldLanguage) target() string { return filepath.Join(p.dir, "out", "nb", "app.json") }

func (p *withheldLanguage) up() ConvergeOutput {
	p.t.Helper()
	return converge(p.t, p.a, p.cmd, p.recipe)
}

// A changed text is translated by one call to the model, also while a ship gate
// withholds the language. Its file has the earlier translation then, and every
// pass and every run reads that one as the previous version. Without a file,
// the content memory has no words of the earlier translation, so the model gets
// no previous version.
func TestUp_AWithheldChangeIsSentToTheModelOnce(t *testing.T) {
	for name, file := range map[string]bool{"the language has a file": true, "the language has no file": false} {
		t.Run(name, func(t *testing.T) {
			p := newWithheldLanguage(t, file, "", change.OutcomeEstablish)
			p.source(offlineAfter)
			out := p.up()
			assert.False(t, out.Converged, "the gate withholds the language")
			require.Len(t, p.prompts, 1, "%s", strings.Join(p.prompts, "\n=====\n"))
			assert.Contains(t, p.prompts[0], offlineAfter)
			if file {
				assert.Contains(t, p.prompts[0], offlineBefore, "the model gets the earlier original")
				body, err := os.ReadFile(p.target())
				require.NoError(t, err)
				assert.Contains(t, string(body), "Tidewatch", "the file keeps the earlier translation")
			}

			p.up()
			assert.Len(t, p.prompts, 1, "the next run uses the draft of this one")
		})
	}
}

// The same holds for a translation that a person rejected.
func TestUp_AWithheldRedraftOfARejectedTextIsSentToTheModelOnce(t *testing.T) {
	for name, file := range map[string]bool{"the language has a file": true, "the language has no file": false} {
		t.Run(name, func(t *testing.T) {
			p := newWithheldLanguage(t, file, "Kompasset er borte.", change.OutcomeReject)
			out := p.up()
			assert.False(t, out.Converged, "the gate withholds the language")
			require.Len(t, p.prompts, 1, "%s", strings.Join(p.prompts, "\n=====\n"))
			assert.Contains(t, p.prompts[0], "rejected draft: Kompasset er borte.")

			if file {
				p.up()
				assert.Len(t, p.prompts, 1, "the next run uses the draft of this one")
			}
		})
	}
}
