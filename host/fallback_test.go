package host

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/project"
)

// A run that has no translation for a block leaves its original in the translated
// file. That text is no translation that somebody made, so a later run drafts the
// block, also when the original has changed by then.

// projectRuns are the ways to run the flow of a recordingProject.
var projectRuns = map[string]func(t *testing.T, recipe string) error{
	"kapi up": func(t *testing.T, recipe string) error {
		a := &App{SourceLang: "en"}
		a.InitRegistries()
		cmd := NewEnvCommand(t.Context(), "up")
		a.AddFlowRunFlags(cmd)
		cmd.Flags().String(projectFlagName, recipe, "")
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		proj, err := project.Load(recipe)
		require.NoError(t, err)
		return a.RunDefaultFlowConverge(cmd, proj, recipe, ConvergeOptions{MaxPasses: 1, noChecks: true})
	},
	"kapi run": func(t *testing.T, recipe string) error {
		a := &App{SourceLang: "en", Quiet: true}
		a.InitRegistries()
		return runProjectFlowCmd(t, a, "ready", recipe, "", "fr")
	},
}

// The held block of alpha has its original in the French file. It is drafted once
// the forbidden word is gone.
func TestFallback_TheOriginalInAFileIsNoTranslation(t *testing.T) {
	french := func(recipe, file string) string {
		return filepath.Join(filepath.Dir(recipe), "out", "fr", file+".json")
	}
	before := map[string]func(t *testing.T, recipe, file string){
		"a run wrote it": func(*testing.T, string, string) {},
		"from before kapi": func(t *testing.T, recipe, file string) {
			require.NoError(t, os.MkdirAll(filepath.Dir(french(recipe, file)), 0o755))
			require.NoError(t, os.WriteFile(french(recipe, file),
				fmt.Appendf(nil, `{"%[1]s.first": "%[1]s vous salue.", "%[1]s.second": "The account of %[1]s."}`, file), 0o644))
		},
	}
	for name, run := range projectRuns {
		for origin, place := range before {
			for _, files := range [][]string{{"alpha"}, {"alpha", "bravo"}} {
				t.Run(fmt.Sprintf("%s, %s, %d", name, origin, len(files)), func(t *testing.T) {
					recipe, write, sent := recordingProject(t, files...)
					for _, f := range files {
						place(t, recipe, f)
					}
					for range 2 {
						require.NoError(t, run(t, recipe))
					}
					first := sent()
					assert.NotContains(t, first, "The account of")
					if origin == "from before kapi" {
						assert.NotContains(t, first, "alpha greets you.", "somebody made that translation")
					}

					write("alpha", "The profile of alpha.")
					require.NoError(t, run(t, recipe))
					assert.Contains(t, sent(), "The profile of alpha.")
				})
			}
		}
	}
}

// The default flow, and a flow whose drafting step looks at each block. The first
// run has no model. A run that stopped has the files written and nothing on record.
func TestFallback_AModelDraftsTheBlockLater(t *testing.T) {
	flows := maps.Clone(ownFlows)
	flows["default flow"] = nil
	for name, steps := range flows {
		for _, stopped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, stopped %t", name, stopped), func(t *testing.T) {
				p := newUntranslatedLoop(t)
				if steps != nil {
					p.flows(steps...)
				}
				require.NoError(t, os.MkdirAll(filepath.Dir(p.target()), 0o755))
				p.byHand(map[string]string{"fleet": "Fleet", "save": "Lagre"})
				p.readsFiles()
				if stopped {
					p.forgetFirst()
				}
				p.source("Our fleet", "Save")
				assert.Empty(t, p.byHandMarks(), "nobody has to look at a copy of the original")
				p.up()
				assert.Contains(t, p.file()["fleet"], "Our", "it has a draft")
				assert.Equal(t, "Lagre", p.file()["save"])
				assert.Empty(t, p.byHandMarks())
				for _, answer := range p.memory("Our fleet") {
					assert.NotEqual(t, "Fleet", answer)
				}
			})
		}
	}
}

// A variety of the source language keeps most texts, so a copy of the original can
// be the translation there. It waits for a person when the original changes.
func TestFallback_AVarietyOfTheSourceLanguage(t *testing.T) {
	p := newUntranslatedLoop(t)
	p.project(func(proj *project.KapiProject) { proj.Defaults.SourceLanguage = "nb-NO" })
	require.NoError(t, os.MkdirAll(filepath.Dir(p.target()), 0o755))
	p.byHand(map[string]string{"fleet": "Fleet", "save": "Lagre"})
	p.readsFiles()
	p.source("Our fleet", "Save")
	p.up()
	assert.Equal(t, "Fleet", p.file()["fleet"])
	assert.Equal(t, []string{"fleet"}, p.stands().left)
}

// readsFiles is a run that takes what the files have and drafts nothing.
func (p *editedLoop) readsFiles() {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	steps := proj.Flows["translate"]
	proj.Flows["translate"] = &flow.StepsSpec{Steps: []flow.FlowStep{{Tool: "recycle"}}}
	require.NoError(p.t, project.Save(p.recipe, proj))
	p.up()
	proj.Flows["translate"] = steps
	require.NoError(p.t, project.Save(p.recipe, proj))
	data, err := os.ReadFile(p.target())
	require.NoError(p.t, err)
	var texts map[string]string
	require.NoError(p.t, json.Unmarshal(data, &texts))
	require.Equal(p.t, "Fleet", texts["fleet"], "the copy stays until a model drafts the block")
}
