package store

import (
	"fmt"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
)

// TermRulesProperty is the project Properties key that holds the term rules
// the recipe declares, encoded as profile.RecipeTermRules.Encode writes them.
// A push carries them and ApplyRecipeSettings writes them here.
const TermRulesProperty = "term_rules"

// RecipeTermRulesOf returns the term rules the project's recipe declares, as
// the last push that applied them left them. A value that does not decode
// reads as none.
func RecipeTermRulesOf(p *Project) profile.RecipeTermRules {
	if p == nil {
		return profile.RecipeTermRules{}
	}
	d, err := profile.DecodeRecipeTermRules(p.Properties[TermRulesProperty])
	if err != nil {
		return profile.RecipeTermRules{}
	}
	return d
}

// RecipeSettingsOf returns the recipe-owned settings a project holds, each at
// its effective value: the converge policy (on-push when unset), the
// translate_after level (written when unset) and the recipe's term rules (""
// when none are held). It is what the push negotiation reports, so a producer
// compares its recipe with the values the server runs by rather than with
// whatever raw text happens to be stored.
func RecipeSettingsOf(p *Project) venue.ProjectSettings {
	termRules, _ := RecipeTermRulesOf(p).Encode()
	return venue.ProjectSettings{
		venue.SettingConvergePolicy: NormalizeConvergePolicy(projectConvergePolicy(p)),
		venue.SettingTranslateAfter: string(TranslateAfterFor(p)),
		venue.SettingTermRules:      termRules,
	}
}

func projectConvergePolicy(p *Project) string {
	if p == nil {
		return ""
	}
	return p.ConvergePolicy
}

// settingKnown reports whether the server knows a setting and the value is one
// the recipe schema allows. A value it does not know is left as the project
// holds it.
func settingKnown(key, value string) bool {
	switch key {
	case venue.SettingTermRules:
		_, err := profile.DecodeRecipeTermRules(value)
		return err == nil
	case venue.SettingTranslateAfter:
		switch model.TranslateAfterLevel(value) {
		case model.TranslateAfterNone, model.TranslateAfterWritten, model.TranslateAfterEstablished:
			return true
		}
	case venue.SettingConvergePolicy:
		return value == ConvergePolicyOnPush || value == ConvergePolicyManual
	}
	return false
}

// SettingChange is one recipe-owned setting a push changed on a project.
type SettingChange struct {
	Setting string
	From    string
	To      string
}

// ApplyRecipeSettings writes the settings in s onto p and returns each stored
// value it changed, with the effective value it replaced, sorted by setting. A
// project that never stored a level holds the default, so writing the default
// explicitly is reported as a change from the default to itself.
//
// It writes what it is given: the head of the project's governance writes,
// which admission judged (bowrain/governlog). Keys and values the server does
// not know are ignored.
func ApplyRecipeSettings(p *Project, s venue.ProjectSettings) []SettingChange {
	if p == nil {
		return nil
	}
	held := RecipeSettingsOf(p)
	var changes []SettingChange
	for _, key := range []string{venue.SettingConvergePolicy, venue.SettingTermRules, venue.SettingTranslateAfter} {
		want, ok := s[key]
		if !ok {
			continue
		}
		if !settingKnown(key, want) {
			continue
		}
		switch key {
		case venue.SettingConvergePolicy:
			if p.ConvergePolicy == want {
				continue
			}
			p.ConvergePolicy = want
		case venue.SettingTranslateAfter:
			if p.Properties[TranslateAfterProperty] == want {
				continue
			}
			if p.Properties == nil {
				p.Properties = map[string]string{}
			}
			p.Properties[TranslateAfterProperty] = want
		case venue.SettingTermRules:
			if p.Properties[TermRulesProperty] == want {
				continue
			}
			if want == "" {
				delete(p.Properties, TermRulesProperty)
				break
			}
			if p.Properties == nil {
				p.Properties = map[string]string{}
			}
			p.Properties[TermRulesProperty] = want
		}
		changes = append(changes, SettingChange{Setting: key, From: held[key], To: want})
	}
	return changes
}

// CheckGovernanceWrite refuses a governance write the venue could not
// project: a document over MaxGovernanceDocument or one a resolver cannot
// read, or a setting the server knows given a value the recipe schema does
// not allow. Admission checks it before the write is appended, so the head a
// projection follows is always one it can write. A setting the server does
// not know passes and is ignored.
func CheckGovernanceWrite(document []byte, settings map[string]string) error {
	if len(document) > MaxGovernanceDocument {
		return fmt.Errorf("the governance document is %d bytes, more than the %d a project's governance may hold", len(document), MaxGovernanceDocument)
	}
	if _, err := project.DecodeGovernance(document); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		switch key {
		case venue.SettingConvergePolicy, venue.SettingTranslateAfter, venue.SettingTermRules:
			if !settingKnown(key, settings[key]) {
				return fmt.Errorf("the recipe setting %s holds %q, which the recipe schema does not allow", key, settings[key])
			}
		}
	}
	return nil
}
