package store

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/locale"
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

// FrozenLanguagesProperty is the project Properties key that holds the
// languages the recipe freezes (defaults.frozen_languages), comma-joined as
// venue.SettingFrozenLanguages carries them. The venue publishes them beside
// the target languages and drafts none of them.
const FrozenLanguagesProperty = "frozen_languages"

// FrozenLanguagesOf returns the languages the project's recipe freezes, as
// the last push that applied them left them, less any that are also target
// languages: a target language is drafted, whatever the property says.
func FrozenLanguagesOf(p *Project) []model.LocaleID {
	if p == nil || p.Properties[FrozenLanguagesProperty] == "" {
		return nil
	}
	var out []model.LocaleID
	for part := range strings.SplitSeq(p.Properties[FrozenLanguagesProperty], ",") {
		l := model.LocaleID(strings.TrimSpace(part))
		if l == "" || slices.Contains(p.TargetLanguages, l) || slices.Contains(out, l) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// PublishedLanguages returns the languages a delivery bundle holds for the
// project: its target languages, then its frozen languages.
func PublishedLanguages(p *Project) []model.LocaleID {
	if p == nil {
		return nil
	}
	return append(slices.Clone(p.TargetLanguages), FrozenLanguagesOf(p)...)
}

// validLanguageList reports whether v is a comma-joined list of language
// tags, or empty.
func validLanguageList(v string) bool {
	if v == "" {
		return true
	}
	for part := range strings.SplitSeq(v, ",") {
		if _, err := locale.Parse(part); err != nil || part == "" {
			return false
		}
	}
	return true
}

// RecipeSettingsOf returns the recipe-owned settings a project holds, each at
// its effective value: the converge policy (on-push when unset), the
// translate_after level (written when unset), the recipe's term rules (""
// when none are held), its frozen languages ("" when none are held) and its
// target languages. It is what the push negotiation reports, so a producer
// compares its recipe with the values the server runs by rather than with
// whatever raw text happens to be stored.
func RecipeSettingsOf(p *Project) venue.ProjectSettings {
	termRules, _ := RecipeTermRulesOf(p).Encode()
	return venue.ProjectSettings{
		venue.SettingConvergePolicy:  NormalizeConvergePolicy(projectConvergePolicy(p)),
		venue.SettingTranslateAfter:  string(TranslateAfterFor(p)),
		venue.SettingTermRules:       termRules,
		venue.SettingFrozenLanguages: frozenLanguagesSetting(p),
		venue.SettingTargetLanguages: targetLanguagesSetting(p),
	}
}

func targetLanguagesSetting(p *Project) string {
	if p == nil {
		return ""
	}
	out := make([]string, len(p.TargetLanguages))
	for i, l := range p.TargetLanguages {
		out[i] = string(l)
	}
	return strings.Join(out, ",")
}

func frozenLanguagesSetting(p *Project) string {
	if p == nil {
		return ""
	}
	return p.Properties[FrozenLanguagesProperty]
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
	case venue.SettingFrozenLanguages:
		return validLanguageList(value)
	case venue.SettingTargetLanguages:
		return validLanguageList(value)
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
// not know are ignored. An empty target language list is a recipe that
// declares none, which leaves the project's own list in force.
func ApplyRecipeSettings(p *Project, s venue.ProjectSettings) []SettingChange {
	if p == nil {
		return nil
	}
	held := RecipeSettingsOf(p)
	var changes []SettingChange
	for _, key := range []string{venue.SettingConvergePolicy, venue.SettingFrozenLanguages, venue.SettingTargetLanguages, venue.SettingTermRules, venue.SettingTranslateAfter} {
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
		case venue.SettingFrozenLanguages:
			if p.Properties[FrozenLanguagesProperty] == want {
				continue
			}
			if want == "" {
				delete(p.Properties, FrozenLanguagesProperty)
				break
			}
			if p.Properties == nil {
				p.Properties = map[string]string{}
			}
			p.Properties[FrozenLanguagesProperty] = want
		case venue.SettingTargetLanguages:
			if want == "" || held[key] == want {
				continue
			}
			p.TargetLanguages = nil
			for part := range strings.SplitSeq(want, ",") {
				p.TargetLanguages = append(p.TargetLanguages, model.LocaleID(part))
			}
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
		case venue.SettingConvergePolicy, venue.SettingTranslateAfter, venue.SettingTermRules, venue.SettingFrozenLanguages, venue.SettingTargetLanguages:
			if !settingKnown(key, settings[key]) {
				return fmt.Errorf("the recipe setting %s holds %q, which the recipe schema does not allow", key, settings[key])
			}
		}
	}
	return nil
}
