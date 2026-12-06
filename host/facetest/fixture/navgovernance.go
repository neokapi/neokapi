package fixture

import (
	"sort"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/contextnav"
)

// The governance questions the local faces are asked about the fixture:
// explain, for the guide, and the decision context, for an approval of the app
// catalog's one nb translation. The server holds no recipe and no operation
// log, so it is held to its own answers in its route tests rather than here.
const (
	// ExplainPath is the file explain is asked about.
	ExplainPath = "docs/guide.md"
	// DecisionTarget and DecisionKey name the translation a face approves
	// before it asks about the decision.
	DecisionTarget = "app/nb.json"
	DecisionKey    = "berth"
)

// ExplainFacts is what explain answers about ExplainPath.
type ExplainFacts struct {
	Point string `json:"point"`
	// Aspects is each aspect's status.
	Aspects map[string]string `json:"aspects"`
	// Voice and Terms are the bindings that won.
	Voice string `json:"voice"`
	Terms string `json:"terms"`
	// VoiceLayers is the voice's layers, each written `field state point`.
	VoiceLayers []string `json:"voice_layers"`
}

// DecisionFacts is what the decision context answers about the approval,
// asked straight after it was recorded.
type DecisionFacts struct {
	Check   string `json:"check"`
	Voice   string `json:"voice"`
	Terms   int    `json:"terms"`
	Changes int    `json:"changes"`
	// Moved reports that the context now differs from the reconstruction.
	Moved bool `json:"moved"`
}

// GovernanceFacts is the record of the governance questions.
type GovernanceFacts struct {
	Explain  ExplainFacts  `json:"explain"`
	Decision DecisionFacts `json:"decision"`
}

// ExplainFactsFrom projects an explain answer.
func ExplainFactsFrom(a *contextnav.ExplainAnswer) ExplainFacts {
	f := ExplainFacts{Point: a.Point, Aspects: map[string]string{}, VoiceLayers: []string{}}
	for _, as := range a.Aspects {
		f.Aspects[as.Aspect] = as.Status
		switch as.Aspect {
		case contextnav.AspectVoice:
			f.Voice = as.Binding
			for _, l := range as.Layers {
				f.VoiceLayers = append(f.VoiceLayers, strings.TrimSpace(l.Field+" "+l.State+" "+l.Point))
			}
		case contextnav.AspectTerms:
			f.Terms = as.Binding
		}
	}
	return f
}

// DecisionFactsFrom projects a decision context answer.
func DecisionFactsFrom(a *contextnav.DecisionContextAnswer) DecisionFacts {
	f := DecisionFacts{Check: a.Check, Changes: a.ChangesTotal}
	if a.Then != nil {
		f.Terms = a.Then.Terms
		if a.Then.Voice != nil {
			f.Voice = a.Then.Voice.Name
		}
		f.Moved = a.Now != nil && a.Now.Fingerprint != a.Then.Fingerprint
	}
	return f
}

// DecisionRef finds the approval on the person's neighbours answer
// (person: with no name, the person at the keyboard): the one decision the
// decided shelf lists. The decided block's own blessed_by shelf cannot list it
// yet for a keyed catalog (#4064).
func DecisionRef(t *testing.T, person *contextnav.NeighboursAnswer) string {
	t.Helper()
	var ids []string
	for _, s := range person.Shelves {
		if s.Relation != "decided" {
			continue
		}
		for _, it := range s.Items {
			ids = append(ids, it.Ref.String())
		}
	}
	sort.Strings(ids)
	if len(ids) != 1 {
		t.Fatalf("the person lists %d decisions, want 1: %v", len(ids), ids)
	}
	return ids[0]
}
