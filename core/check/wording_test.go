package check

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

func wordingFindings(t *testing.T, o WordingOptions, b *model.Block) []Finding {
	t.Helper()
	_, err := NewPlainWordingTool(o).ApplyContext(t.Context(), &model.Part{Type: model.PartBlock, Resource: b})
	require.NoError(t, err)
	return Findings(tool.NewBlockView(b))
}

func flagged(t *testing.T, o WordingOptions, text string) []string {
	t.Helper()
	var words []string
	for _, f := range wordingFindings(t, o, CanaryBlock(text)) {
		words = append(words, f.OriginalText)
	}
	return words
}

func TestPlainWordingFindsThingsDescribedAsPeople(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"Each finding names its place.":                                             "names",
		"The file says which language it is in.":                                    "says",
		"The rule decides whether the check fails.":                                 "decides",
		"The server refuses the change.":                                            "refuses",
		"The command asks for a language.":                                          "asks",
		"The app knows the project's languages.":                                    "knows",
		"The app also knows the project's languages.":                               "knows",
		"The error message names the file.":                                         "names",
		"`kapi check` tells you what to fix.":                                       "tells",
		"The two rules say different things.":                                       "say",
		"Files name their language.":                                                "name",
		"The file must name the language.":                                          "name",
		"The page does not say when the check ran.":                                 "say",
		"The page doesn’t say when the check ran.":                                  "say",
		"It names the file.":                                                        "names",
		"You open the file. It names the language.":                                 "names",
		"If you open a file, the page says when it changed.":                        "says",
		"Choose a rule that decides whether the check fails.":                       "decides",
		"The manifest, which names the languages, is in the root.":                  "names",
		"The rule for a file decides the outcome.":                                  "decides",
		"For each block the tool decides whether to translate it.":                  "decides",
		"The folder is the one named by the setting.":                               "named",
		"A person reads the page, and the page tells them what to do.":              "tells",
		"Otherwise the file says nothing.":                                          "says",
		"All the files say which language they are in.":                             "say",
		"What the file says is what the reader gets.":                               "says",
		"The person who owns the file reads what the error says there.":             "says",
		"The server shares your terms with the whole team.":                         "shares",
		"The app shares your drafts, notes and files with colleagues.":              "shares",
		"The server, built for teams, shares the terms with a team and its agents.": "shares",
		"The page, however, does not say when the check ran.":                       "say",
		"The app thinks that you are offline.":                                      "thinks",
		"The parser understands both spellings.":                                    "understands",
		"The compiler complains about the type.":                                    "complains",
		"The app talks to the server.":                                              "talks",
		"The tool guesses the language of the file.":                                "guesses",
	} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{want}, flagged(t, WordingOptions{}, text))
		})
	}
}

func TestPlainWordingLeavesOtherTextAlone(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		// A person, an agent or a group of people is the subject.
		"The reviewer decides whether the rule holds.",
		"You name the file.",
		"The owner of the workspace decides whether to publish.",
		"The person who opened the file says that it is ready.",
		"The agent asks for a decision.",
		"The assistant rewrites the text. Because rule ids are stable, it knows which finding is new.",
		"A team keeps its rules here. It decides which ones apply.",
		"Everyone who opens the page knows the rule.",
		"The minister decides whether to sign the law.",
		"Ada says the page is ready.",
		"The court refuses the appeal.",
		// The word is a noun, or part of one.
		"The file names in the list are sorted.",
		"The table lists the file names the export wrote.",
		"The column names are fixed.",
		"The page answers are saved.",
		"The form has three asks.",
		"The setting is named `language`.",
		"The file is known to be large.",
		"A guide to learn the framework.",
		"Three rules to know the basics.",
		"The function returns a promise.",
		"The notice on the page is short.",
		// Two things can share something, and people share with each other.
		"The two programs share a cache.",
		"The module shares its cache with the server.",
		"The cache is shared by the server.",
		"The function returns the cells that share an edge with cell i.",
		"The projects share the terms, and you work with a colleague.",
		"The team shares its terms with the agents.",
		"You share the file with your team.",
		// The verb after an insertion belongs to a person or to the reader.
		"The owner of the file, for example, decides.",
		"The reviewer opens the file, reads the page, asks for help.",
		"In the files, for example, name the language.",
		// The subject cannot be read.
		"{name} says hello.",
		// The verb fits a thing.
		"The file sets the language.",
		"Each finding is marked in the document.",
		// The word stands inside code.
		"Set `the file says` in the header.",
		"",
	} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, flagged(t, WordingOptions{}, text))
		})
	}
}

func TestPlainWordingReadsAroundInlineCodes(t *testing.T) {
	t.Parallel()
	open := func(id, typ string) model.Run { return model.Run{PcOpen: &model.PcOpenRun{ID: id, Type: typ}} }
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	closing := func(id string) model.Run { return model.Run{PcClose: &model.PcCloseRun{ID: id}} }

	bold := &model.Block{ID: "b", Translatable: true}
	bold.SetSourceRuns([]model.Run{text("The "), open("1", "fmt:bold"), text("file"), closing("1"), text(" says when it changed.")})
	got := wordingFindings(t, WordingOptions{}, bold)
	require.Len(t, got, 1, "emphasis on the subject does not hide it")
	assert.Equal(t, "says", got[0].OriginalText)
	assert.Equal(t, `"The file says" describes a thing as a person`, got[0].Message)
	assert.Equal(t, "says", got[0].Position.TextIn(bold.SourceRuns()), "the position is the verb")

	code := &model.Block{ID: "c", Translatable: true}
	code.SetSourceRuns([]model.Run{open("1", model.TypeInlineCode), text("kapi.yaml"), closing("1"), text(" names the languages.")})
	got = wordingFindings(t, WordingOptions{}, code)
	require.Len(t, got, 1, "a code span is a thing")
	assert.Equal(t, `"kapi.yaml names" describes a thing as a person`, got[0].Message)

	placeholder := &model.Block{ID: "p", Translatable: true}
	placeholder.SetSourceRuns([]model.Run{{Ph: &model.PlaceholderRun{ID: "1", Type: "code:variable"}}, text(" says the page is ready.")})
	assert.Empty(t, wordingFindings(t, WordingOptions{}, placeholder), "a placeholder can hold a person's name")
}

func TestPlainWordingSettings(t *testing.T) {
	t.Parallel()
	const waiter, product = "The server asks for your order.", "Bowrain asks for a language."

	assert.Equal(t, []string{"asks"}, flagged(t, WordingOptions{}, waiter))
	assert.Empty(t, flagged(t, WordingOptions{People: []string{"server"}}, waiter))

	assert.Empty(t, flagged(t, WordingOptions{}, product))
	assert.Equal(t, []string{"asks"}, flagged(t, WordingOptions{Things: []string{"Bowrain"}}, product))

	reported := wordingFindings(t, WordingOptions{}, CanaryBlock(waiter))
	failing := wordingFindings(t, WordingOptions{Fails: true}, CanaryBlock(waiter))
	require.Len(t, reported, 1)
	require.Len(t, failing, 1)
	assert.False(t, reported[0].Fails, "a finding is reported unless the project makes it fail")
	assert.True(t, failing[0].Fails)
}

func TestPlainWordingUsesTheProjectsOwnVerbs(t *testing.T) {
	t.Parallel()
	own := WordingOptions{Verbs: map[string][]string{"hold": {"contain", "have"}, "carry": {"include"}, "sit": {"be"}, "travel": nil}}

	for text, want := range map[string][2]string{
		"The file holds the terms.":          {`"The file holds": this project does not use "hold" for a thing`, `Use "contains" or "has"`},
		"The files hold the terms.":          {`"The files hold": this project does not use "hold" for a thing`, `Use "contain" or "have"`},
		"The terms are held by the server.":  {`"held by the server": this project does not use "hold" for a thing`, `Use "contained" or "had"`},
		"Each block carries an id.":          {`"Each block carries": this project does not use "carry" for a thing`, `Use "includes"`},
		"The page sits in the root.":         {`"The page sits": this project does not use "sit" for a thing`, `Use "is"`},
		"The rule travels with the project.": {`"The rule travels": this project does not use "travel" for a thing`, "Use the verb for what happens"},
	} {
		got := wordingFindings(t, own, CanaryBlock(text))
		require.Len(t, got, 1, text)
		assert.Equal(t, CategoryProjectVerb, got[0].Category, text)
		assert.Equal(t, want, [2]string{got[0].Message, got[0].Suggestion}, text)
		assert.Empty(t, wordingFindings(t, WordingOptions{}, CanaryBlock(text)), "only the project avoids the verb: %s", text)
	}
	for _, text := range []string{
		"The reviewer holds the lock.",
		"You carry the change over by hand.",
		"The hold on the page is released.",
		"The file contains the terms.",
	} {
		assert.Empty(t, wordingFindings(t, own, CanaryBlock(text)), text)
	}
	assert.Equal(t, []string{"says"}, flagged(t, own, "The file says so."), "the built-in verbs still apply")
}

func TestWordingRuleWithTheProjectsVerbs(t *testing.T) {
	t.Parallel()
	assert.Equal(t, WordingRule, WordingRuleWith(nil))
	assert.Equal(t, WordingRule+" In this project, do not use these verbs for a thing either: hold (use contain or have), travel.",
		WordingRuleWith(map[string][]string{"travel": nil, "hold": {"contain", "have"}}))
}

func TestPlainWordingSuggestsFittingVerbs(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"The rule decides the outcome.":           `Use the verb for what happens, such as "determines", "sets" or "controls"`,
		"The rules decide the outcome.":           `Use the verb for what happens, such as "determine", "set" or "control"`,
		"The outcome is decided by the rule.":     `Use the verb for what happens, such as "determined", "set" or "controlled"`,
		"The app knows the languages.":            `Use the verb for what happens, such as "has", "reads" or "stores"`,
		"The command asks for a language.":        `Use the verb for what happens, such as "requires", "prompts for" or "requests"`,
		"The server refuses the change.":          `Use the verb for what happens, such as "rejects" or "blocks"`,
		"The app can remember the last language.": `Use the verb for what happens, such as "store" or "keep"`,
		"The setting is forgotten by the app.":    `Use the verb for what happens, such as "deleted" or "dropped"`,
		"The app thinks that you are offline.":    `Use the verb for what happens, such as "treats it as" or "expects"`,
	} {
		got := wordingFindings(t, WordingOptions{}, CanaryBlock(text))
		require.Len(t, got, 1, text)
		assert.Equal(t, want, got[0].Suggestion)
	}
}

func TestPlainWordingLeavesCodeCommentsOut(t *testing.T) {
	t.Parallel()
	b := CanaryBlock("The file says which language it is in.")
	b.Type = comment.BlockType
	b.Properties = map[string]string{comment.PropLanguage: "go"}
	assert.Empty(t, wordingFindings(t, WordingOptions{}, b))
}

func TestPlainWordingCanaryIsCaught(t *testing.T) {
	t.Parallel()
	outcome, err := Probe(WordingCanaries(), "", func(b *model.Block) ([]Finding, error) {
		return wordingFindings(t, WordingOptions{People: []string{"file", "rule"}}, b), nil
	})
	require.NoError(t, err)
	assert.Equal(t, CanaryCaught, outcome.Status)
}
