package tools_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// voiceOf is a voice with what it sets for fr-CA.
func voiceOf(guidelines string, canadian coreprofile.LocaleOverride) *coreprofile.VoiceProfile {
	return &coreprofile.VoiceProfile{
		ID: "house", Name: "House", Version: 1,
		Tone:    coreprofile.ToneProfile{Formality: "neutral", Guidelines: guidelines},
		Locales: map[model.LocaleID]coreprofile.LocaleOverride{"fr-CA": canadian},
	}
}

// voicedConfig drafts under voice as it is resolved for locale. An earlier
// version of kapi resolved it for no language, or without the cultural notes.
func voicedConfig(voice *coreprofile.VoiceProfile, locale model.LocaleID, rules ...coreprofile.TermRule) tools.AITranslateConfig {
	cfg := regionConfig(rules...)
	cfg.Profile = coreprofile.ResolveProfile(voice, locale, "", "")
	return cfg
}

// A draft that an earlier version of kapi made without what the voice sets for
// its language stays when that part applies. No request is made for it, then or
// after a change of the part, and a change of the rest of the voice drafts again.
func TestAITranslate_WhatAVoiceSetsForALanguageKeepsEarlierDrafts(t *testing.T) {
	part := coreprofile.LocaleOverride{Formality: "casual", CulturalNotes: "Write tu."}
	voice := voiceOf("Write plainly.", part)
	unnoted := voiceOf("Write plainly.", coreprofile.LocaleOverride{Formality: "casual"})
	for name, tc := range map[string]struct {
		made  tools.AITranslateConfig
		rules []coreprofile.TermRule
	}{
		"without the part":                      {voicedConfig(voice, ""), nil},
		"without the notes":                     {voicedConfig(unnoted, "fr-CA"), nil},
		"without the part or a word of fr":      {voicedConfig(voice, "", invoiceRule), []coreprofile.TermRule{invoiceRule, basketOfFr}},
		"without the part, with a word of fr":   {voicedConfig(voice, "", invoiceRule, basketOfFr), []coreprofile.TermRule{invoiceRule, basketOfFr}},
		"without the notes and the word of fr":  {voicedConfig(unnoted, "fr-CA", invoiceRule), []coreprofile.TermRule{invoiceRule, basketOfFr}},
		"without the part, with an own rule":    {voicedConfig(voice, "", invoiceRule), []coreprofile.TermRule{invoiceRule}},
		"without the part, a word came with it": {voicedConfig(voice, ""), []coreprofile.TermRule{basketOfFr}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newRegionDrafts(t)
			before := d.run(tc.made)
			require.Equal(t, 1, d.calls)
			// An earlier version recorded no language for the voice.
			d.forgetVoiceLocale()

			now := voicedConfig(voice, "fr-CA", tc.rules...)
			require.NotEqual(t, before.ContextFingerprint, stampOf(now).ContextFP)
			redraft := now
			redraft.OlderPrompt = tool.OlderPromptRedraft
			for name, cfg := range map[string]tools.AITranslateConfig{"keep": now, "redraft older prompts": redraft} {
				tl := tools.NewAITranslateTool(d.provider(), cfg)
				assert.True(t, tl.ReusesStoredTarget(t.Context(), regionBlock(), d.stored()), "%s: the plan counts no draft", name)
				_, older := tl.OlderPromptContract(t.Context(), regionBlock(), d.stored())
				assert.False(t, older, "%s: the prompt contract is the current one", name)
			}
			for range 2 {
				after := d.run(now)
				assert.Equal(t, 1, d.calls, "the draft is served from the store")
				assert.Equal(t, before.ContextFingerprint, after.ContextFingerprint)
				assert.Empty(t, after.VoiceLocale)
				assert.Empty(t, d.stored().VoiceLocale())
			}

			part := part
			part.CulturalNotes = "Write vous."
			d.run(voicedConfig(voiceOf("Write plainly.", part), "fr-CA", tc.rules...))
			if tc.made.Profile.Tone.Formality == "neutral" {
				assert.Equal(t, 1, d.calls, "the part of the language is not in what it was made under")
			}
			calls := d.calls
			d.run(voicedConfig(voiceOf("Write briefly.", part), "fr-CA", tc.rules...))
			assert.Equal(t, calls+1, d.calls, "a change of the rest of the voice drafts again")
		})
	}
}

// A new draft records the language its voice was resolved for, and a later
// change of what the voice sets for the language drafts it again.
func TestAITranslate_ANewDraftHasWhatTheVoiceSetsForItsLanguage(t *testing.T) {
	d := newRegionDrafts(t)
	first := d.run(voicedConfig(voiceOf("Write plainly.", coreprofile.LocaleOverride{}), "fr-CA"))
	assert.Equal(t, model.LocaleID("fr-CA"), first.VoiceLocale)
	assert.Equal(t, model.LocaleID("fr-CA"), d.stored().VoiceLocale())
	d.run(voicedConfig(voiceOf("Write plainly.", coreprofile.LocaleOverride{Formality: "casual"}), "fr-CA"))
	assert.Equal(t, 2, d.calls, "a part that was added since")
	d.run(voicedConfig(voiceOf("Write plainly.", coreprofile.LocaleOverride{Formality: "formal"}), "fr-CA"))
	assert.Equal(t, 3, d.calls, "a change of it")
	assert.Empty(t, d.run(regionConfig()).VoiceLocale, "no voice governs the last one")
}

// A draft from an older prompt contract is reported as such, also when what the
// voice sets for its language came later. It is kept, or drafted again when the
// run is told to.
func TestAITranslate_AnOlderPromptAndAVoicePartOfALanguage(t *testing.T) {
	voice := voiceOf("Write plainly.", coreprofile.LocaleOverride{Formality: "casual"})
	d := newRegionDrafts(t)
	d.run(voicedConfig(voice, ""))
	toolstest.RaisePromptContract(t, 2)

	cfg := voicedConfig(voice, "fr-CA")
	tl := tools.NewAITranslateTool(d.provider(), cfg)
	contract, older := tl.OlderPromptContract(t.Context(), regionBlock(), d.stored())
	assert.True(t, older)
	assert.Equal(t, 1, contract)
	redraft := cfg
	redraft.OlderPrompt = tool.OlderPromptRedraft
	assert.False(t, tools.NewAITranslateTool(d.provider(), redraft).ReusesStoredTarget(t.Context(), regionBlock(), d.stored()))

	d.run(cfg)
	assert.Equal(t, 1, d.calls)
	_, older = tl.OlderPromptContract(t.Context(), regionBlock(), d.stored())
	assert.False(t, older, "it is stamped with the current contract")
}

func stampOf(cfg tools.AITranslateConfig) coreprofile.Stamp {
	return coreprofile.StampOf(coreprofile.Governance{Profile: cfg.Profile, TermRules: cfg.TermRules}, string(cfg.TargetLocale))
}
