package store

import (
	"testing"

	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecipeSettingsOfResolvesDefaults(t *testing.T) {
	assert.Equal(t, venue.ProjectSettings{
		venue.SettingConvergePolicy: ConvergePolicyOnPush,
		venue.SettingTranslateAfter: "written",
		venue.SettingTermRules:      "",
	}, RecipeSettingsOf(&Project{}), "an unset project holds the defaults")

	assert.Equal(t, venue.ProjectSettings{
		venue.SettingConvergePolicy: ConvergePolicyManual,
		venue.SettingTranslateAfter: "none",
		venue.SettingTermRules:      "",
	}, RecipeSettingsOf(&Project{
		ConvergePolicy: ConvergePolicyManual,
		Properties:     map[string]string{TranslateAfterProperty: "none"},
	}))
}

func TestApplyRecipeSettings(t *testing.T) {
	p := &Project{ConvergePolicy: ConvergePolicyOnPush}

	changes := ApplyRecipeSettings(p, venue.ProjectSettings{
		venue.SettingConvergePolicy: ConvergePolicyManual,
		venue.SettingTranslateAfter: "established",
	})
	assert.Equal(t, []SettingChange{
		{Setting: venue.SettingConvergePolicy, From: ConvergePolicyOnPush, To: ConvergePolicyManual},
		{Setting: venue.SettingTranslateAfter, From: "written", To: "established"},
	}, changes)
	assert.Equal(t, ConvergePolicyManual, p.ConvergePolicy)
	assert.Equal(t, "established", string(TranslateAfterFor(p)))

	assert.Empty(t, ApplyRecipeSettings(p, RecipeSettingsOf(p)), "settings already held change nothing")
}

// encodeRules is the settings value a recipe with these rules sends.
func encodeRules(t *testing.T, all ...profile.TermRule) string {
	t.Helper()
	s, err := profile.RecipeTermRules{All: all}.Encode()
	require.NoError(t, err)
	return s
}

// The recipe's term rules are held as the head of the project's governance
// writes holds them. Applying another set replaces the held one whichever way
// it moves: no set ranks as stricter than another. A value the server cannot
// read changes nothing.
func TestRecipeTermRulesSetting(t *testing.T) {
	period := profile.TermRule{Term: "billing period", Replacement: "période de facturation"}
	reading := profile.TermRule{Term: "reading", Replacement: "relevé", Advisory: true}
	one, two := encodeRules(t, period), encodeRules(t, period, reading)

	p := &Project{}
	changes := ApplyRecipeSettings(p, venue.ProjectSettings{venue.SettingTermRules: two})
	assert.Equal(t, []SettingChange{{Setting: venue.SettingTermRules, From: "", To: two}}, changes)
	assert.Equal(t, two, RecipeSettingsOf(p)[venue.SettingTermRules])
	assert.Equal(t, []profile.TermRule{period, reading}, RecipeTermRulesOf(p).For("fr"))

	assert.Equal(t, []SettingChange{{Setting: venue.SettingTermRules, From: two, To: one}},
		ApplyRecipeSettings(p, venue.ProjectSettings{venue.SettingTermRules: one}), "dropping a rule applies")
	assert.Empty(t, ApplyRecipeSettings(p, venue.ProjectSettings{venue.SettingTermRules: "{"}), "an unreadable value changes nothing")
	assert.Equal(t, []SettingChange{{Setting: venue.SettingTermRules, From: one, To: ""}},
		ApplyRecipeSettings(p, venue.ProjectSettings{venue.SettingTermRules: ""}))
	assert.NotContains(t, p.Properties, TermRulesProperty)
	assert.True(t, RecipeTermRulesOf(p).Empty())
}
