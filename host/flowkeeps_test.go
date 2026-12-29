package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// ownFlows are the flows whose drafting step sees each block without a
// translation, or translates it again.
var ownFlows = map[string][]flow.FlowStep{
	"translate only":              {{Tool: "translate", Config: map[string]any{"provider": "demo"}}},
	"translate with skip_matched": {{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}}},
	"recycle, no skip_matched":    {{Tool: "recycle"}, {Tool: "translate", Config: map[string]any{"provider": "demo"}}},
}

// flows sets the steps of the project's own flow.
func (p *editedLoop) flows(steps ...flow.FlowStep) {
	p.t.Helper()
	p.project(func(proj *project.KapiProject) { proj.Flows["translate"] = &flow.StepsSpec{Steps: steps} })
}

func (p *editedLoop) sources(texts string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "src", "app.json"), []byte(texts), 0o644))
}

// A run with a flow of the project's own leaves the translations that were in the
// file before kapi, as a run with the default flow does.
func TestOwnFlow_LeavesTranslationsFromBeforeKapi(t *testing.T) {
	for name, steps := range ownFlows {
		t.Run(name, func(t *testing.T) {
			p := newHandMade(t)
			p.flows(steps...)
			p.sources(`{"fleet":"Fleet","save":"Save","port":"Port"}`)
			sent := p.prompts()
			for range 2 {
				p.up()
				assert.Equal(t, "Flåten", p.file()["fleet"])
				assert.Equal(t, "Lagre", p.file()["save"])
				assert.Contains(t, p.file()["port"], "Port", "the run drafted the block that had none")
			}
			assert.Len(t, sent(), 1)

			// The original of one of them changes, and a new block comes.
			p.sources(`{"fleet":"Our fleet","save":"Save","port":"Port","crew":"Crew"}`)
			p.up()
			assert.Equal(t, "Flåten", p.file()["fleet"])
			assert.Equal(t, "Lagre", p.file()["save"])
			assert.Contains(t, p.file()["crew"], "Crew")
			assert.Equal(t, []string{"fleet"}, p.byHandMarks(), "it waits for a person")
		})
	}
}

// A correction and an approval stay too, and a draft that nobody touched is made
// again when its original changes ("save").
func TestOwnFlow_LeavesCorrectionsAndApprovals(t *testing.T) {
	for name, steps := range ownFlows {
		t.Run(name, func(t *testing.T) {
			p := newUntranslatedLoop(t)
			p.flows(steps...)
			p.up()
			p.types("Flåten")
			p.sources(`{"fleet":"Fleet","save":"Save the plan","port":"Port"}`)
			p.up()
			assert.Equal(t, "Flåten", p.file()["fleet"], "corrected in the file")
			assert.Contains(t, p.file()["save"], "plan")
			assert.Contains(t, p.file()["port"], "Port")

			p.applies(change.Actor{Kind: change.ActorPerson, Name: "ola"}, "Hele flåten")
			p.approves()
			p.sources(`{"fleet":"Fleet","save":"Save the plan","port":"Port","crew":"Crew"}`)
			p.up()
			assert.Equal(t, "Hele flåten", p.file()["fleet"], "approved")
			assert.Contains(t, p.file()["crew"], "Crew")

			p.sources(`{"fleet":"Our fleet","save":"Save the plan","port":"Port","crew":"Crew"}`)
			p.up()
			assert.Equal(t, "Hele flåten", p.file()["fleet"], "the original changed")
			assert.Equal(t, []string{"fleet"}, p.stands().left, "it waits for a person")
		})
	}
}

// upperStep writes every translation in capital letters.
type upperStep struct{ locale model.LocaleID }

func (upperStep) Name() string                      { return "capitals" }
func (upperStep) Description() string               { return "writes the translations in capital letters" }
func (upperStep) Config() tool.ToolConfig           { return nil }
func (upperStep) SetConfig(_ tool.ToolConfig) error { return nil }

func (u upperStep) Process(_ context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	for p := range in {
		if b, ok := p.Resource.(*model.Block); ok && b.HasTarget(u.locale) {
			b.SetTargetText(u.locale, strings.ToUpper(b.TargetText(u.locale)))
		}
		out <- p
	}
	return nil
}

// A step that changes translations on purpose changes the ones made by hand too:
// it reads them from the block.
func TestOwnFlow_AStepAfterTheDraftReadsTheTranslation(t *testing.T) {
	p := newHandMade(t)
	p.a.ToolReg.RegisterWithSchema("capitals", func() tool.Tool { return upperStep{} }, &schema.ComponentSchema{
		ID: "capitals", Title: "Capitals", ToolMeta: &schema.ToolMeta{ID: "capitals", DisplayName: "Capitals"}})
	p.a.ToolReg.SetConfigFactory("capitals", func(_ map[string]any, targetLang string) (tool.Tool, error) {
		return upperStep{locale: model.LocaleID(targetLang)}, nil
	})
	p.flows(flow.FlowStep{Tool: "translate", Config: map[string]any{"provider": "demo"}}, flow.FlowStep{Tool: "capitals"})
	p.sources(`{"fleet":"Fleet","save":"Save","port":"Port"}`)
	p.up()
	assert.Equal(t, "FLÅTEN", p.file()["fleet"])
	assert.Contains(t, p.file()["port"], "PORT")
}
