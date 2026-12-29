package reviewdeck

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/review"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// fixBlock is an English source with one placeholder and its Norwegian draft.
func fixBlock(draft ...model.Run) *model.Block {
	b := &model.Block{ID: "b1", Translatable: true, SourceLocale: "en"}
	b.SetSourceRuns([]model.Run{model.TextR("Save the workspace "), model.PhR(model.PlaceholderRun{ID: "1", Type: "var", Data: "{name}", Equiv: "name"})})
	b.SetTargetRuns("nb", draft)
	return b
}

func namePh() model.Run {
	return model.PhR(model.PlaceholderRun{ID: "1", Type: "var", Data: "{name}", Equiv: "name"})
}

func nbRules() []profile.TermRuleSet {
	return []profile.TermRuleSet{{Kind: profile.VocabForbidden, Rules: []profile.TermRule{
		{Term: "arbeidsrommet", Replacement: "arbeidsområdet"},
		{Term: "lagre", Replacement: ""},
	}}}
}

func TestFixCandidates_TermFixKeepsThePlaceholder(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	res, err := FixCandidates(context.Background(), FixCandidatesRequest{
		Block: b, Source: "en", Target: "nb", Reason: FixReasonWrongTerm, TermRules: nbRules(),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	c := res.Candidates[0]
	assert.Equal(t, FixTerm, c.Kind)
	assert.Equal(t, "Lagre arbeidsområdet {name}", c.Text)
	assert.Equal(t, []FixChange{{From: "arbeidsrommet", To: "arbeidsområdet", Count: 1}}, c.Changes)
	assert.True(t, model.DiffRunCodes(b.SourceRuns(), c.Runs).Balanced(), "the placeholder stays a run")
	assert.Equal(t, "Lagre arbeidsrommet {name}", model.RenderRunsWithData(b.TargetRuns("nb")), "the block is left as it was")

	var removed, added []string
	for _, s := range c.Diff.Prior {
		if s.Op == "removed" {
			removed = append(removed, s.Text)
		}
	}
	for _, s := range c.Diff.Current {
		if s.Op == "added" {
			added = append(added, s.Text)
		}
	}
	assert.Equal(t, []string{"arbeidsrommet"}, removed)
	assert.Equal(t, []string{"arbeidsområdet"}, added)
}

func TestFixCandidates_NoTermFixWithoutAViolation(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsområdet "), namePh())
	res, err := FixCandidates(context.Background(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", TermRules: nbRules()})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)
}

// One tap writes a fix, so the content memory offers the approved translations
// of the same words, and never the translation of a text that reads alike.
func TestFixCandidates_ApprovedForTheSameWords(t *testing.T) {
	ctx := t.Context()
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	tm := memory.NewInMemoryStore()
	add := func(id, project string, source, target []model.Run) {
		require.NoError(t, tm.Add(ctx, memory.Entry{ID: id, ProjectID: project, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": source, "nb": target}}))
	}
	words := func(text string) []model.Run { return []model.Run{model.TextR(text), namePh()} }
	add("same words", "", b.SourceRuns(), words("Lagre arbeidsområdet "))
	add("the draft", "", b.SourceRuns(), words("Lagre arbeidsrommet "))
	add("no placeholder", "", b.SourceRuns(), []model.Run{model.TextR("Lagre arbeidsområdet")})
	add("other capitals", "", words("save the Workspace "), words("lagre Arbeidsområdet "))
	add("not in view", "other", b.SourceRuns(), words("Lagre området "))
	add("reads alike", "", words("Save the workspaces "), words("Lagre arbeidsområdene "))

	alike, err := tm.Lookup(ctx, b, "en", "nb", memory.DefaultLookupOptions())
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(alike, func(m memory.Match) bool { return m.Entry.ID == "reads alike" }), "a search finds it")

	res, err := FixCandidates(ctx, FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm,
		MemoryProjects: &memory.ProjectAllowList{IDs: []string{"docs"}}, Reason: FixReasonMeaning})
	require.NoError(t, err)
	var texts []string
	for _, c := range res.Candidates {
		require.Equal(t, FixMemory, c.Kind)
		require.NotNil(t, c.Score)
		assert.Equal(t, "Approved before for the same words", c.Label)
		assert.Empty(t, c.Source)
		texts = append(texts, c.Text)
	}
	assert.Equal(t, []string{"Lagre arbeidsområdet {name}", "lagre Arbeidsområdet {name}"}, texts)
	assert.Equal(t, []DroppedFix{{Kind: FixMemory, Label: "Approved before for the same words", Why: "its links, formatting or placeholders are not those of this block"}}, res.Dropped)
	assert.Empty(t, res.Notes)
}

// The same sentence about another customer is not the same words: its
// translation is left out, also where the memory could put the name in.
func TestFixCandidates_AnotherNameIsNotTheSameWords(t *testing.T) {
	org := func(name string) model.Run {
		return model.PhR(model.PlaceholderRun{ID: "e1", Type: string(model.EntityOrganization), Data: name})
	}
	about := func(before, name, after string) []model.Run {
		return []model.Run{model.TextR(before), org(name), model.TextR(after)}
	}
	tm := memory.NewInMemoryStore()
	add := func(id, name, nb string) {
		require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: id, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": about("Write to ", name, " today"), "nb": about(nb, name, " i dag")},
			Entities: []memory.EntityMapping{{PlaceholderID: "e1", Type: model.EntityOrganization, Values: map[model.LocaleID]memory.EntityValue{"en": {Text: name}, "nb": {Text: name}}}}}))
	}
	add("other", "Acme", "Skriv til ")
	add("own", "Globex", "Send en melding til ")

	b := &model.Block{ID: "b1", Translatable: true, SourceLocale: "en"}
	b.SetSourceRuns(about("Write to ", "Globex", " today"))
	b.SetTargetRuns("nb", about("Skriv brev til ", "Globex", " i dag"))
	b.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "e1", Range: model.SpanAnchor(model.RunPos{Run: 1}, model.RunPos{Run: 2}),
		Value: &model.EntityAnnotation{Text: "Globex", Type: model.EntityOrganization}})
	found, err := tm.Lookup(t.Context(), b, "en", "nb", memory.ReuseOptions(""))
	require.NoError(t, err)
	require.Len(t, found, 2, "the memory pairs both with this text")

	res, err := FixCandidates(t.Context(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "Send en melding til Globex i dag", res.Candidates[0].Text)
	assert.Empty(t, res.Dropped)

	match, err := review.ApprovedFor(t.Context(), tm, b, "en", "nb", "", nil)
	require.NoError(t, err)
	require.NotNil(t, match)
	assert.Equal(t, "Send en melding til Globex i dag", match.Target, "the review shows the same one")
}

func TestFixCandidates_OffersAFewOfMany(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	tm := memory.NewInMemoryStore()
	for _, nb := range []string{"Lagre ", "Lagre nå ", "Lagre her ", "Behold ", "Ta vare på "} {
		require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: nb, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": b.SourceRuns(), "nb": {model.TextR(nb), namePh()}}}))
	}
	res, err := FixCandidates(t.Context(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm})
	require.NoError(t, err)
	assert.Len(t, res.Candidates, 3)
}

// One line says that approved translations of the same words cannot take the
// text's codes, however many there are.
func TestFixCandidates_SaysOnceWhatDoesNotFit(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	tm := memory.NewInMemoryStore()
	for _, nb := range []string{"Lagre", "Lagre nå", "Lagre her"} {
		require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: nb, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": b.SourceRuns(), "nb": {model.TextR(nb)}}}))
	}
	res, err := FixCandidates(t.Context(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)
	assert.Len(t, res.Dropped, 1)
}

// A text whose words changed offers the translation it had before, says which
// words that was for, and puts it after every fix for the words of now.
func TestFixCandidates_ThisTextBeforeItChanged(t *testing.T) {
	ctx := t.Context()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	tm := memory.NewInMemoryStore()
	approve := func(id, unit, project, source, target string, hour int) {
		when := at.Add(time.Duration(hour) * time.Hour)
		require.NoError(t, tm.Add(ctx, memory.Entry{ID: id, Unit: unit, ProjectID: project, HintSrcLang: "en", CreatedAt: when, UpdatedAt: when,
			Variants: map[model.LocaleID][]model.Run{"en": {model.TextR(source), namePh()}, "nb": {model.TextR(target), namePh()}}}))
	}
	approve("1", "workspace.save", "docs", "Keep the room ", "Behold rommet ", 0)
	approve("2", "workspace.save", "docs", "Save the room ", "Lagre rommet ", 1)
	approve("3", "workspace.save", "other", "Store the room ", "Lagre i rommet ", 2)
	approve("4", "workspace.open", "docs", "Open the room ", "Åpne rommet ", 3)
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	b.Key = "workspace.save"

	for _, reason := range append([]FixReason{""}, FixReasons...) {
		res, err := FixCandidates(ctx, FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm, MemoryProjectID: "docs",
			Reason: reason, TermRules: nbRules(), AI: demoRewrite})
		require.NoError(t, err)
		require.Len(t, res.Candidates, 3, "%s: %+v", reason, res)
		last := res.Candidates[2]
		assert.Equal(t, FixMemory, last.Kind, reason)
		assert.Equal(t, "Approved before the source changed", last.Label)
		assert.Equal(t, "Save the room {name}", last.Source)
		assert.Equal(t, "Lagre rommet {name}", last.Text)
		assert.Equal(t, []model.Run{model.TextR("Lagre rommet "), namePh()}, last.Runs)
		assert.Nil(t, last.Score)
	}

	b.SetSourceRuns([]model.Run{model.TextR("Save the room "), namePh()})
	res, err := FixCandidates(ctx, FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm, MemoryProjectID: "docs"})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1, "its words are those of the earlier version")
	assert.Equal(t, "Approved before for the same words", res.Candidates[0].Label)
	assert.Empty(t, res.Candidates[0].Source)

	b.SetSourceRuns([]model.Run{model.TextR("Save the workspace")})
	res, err = FixCandidates(ctx, FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm, MemoryProjectID: "docs"})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "the text has no placeholder now")
	assert.Equal(t, []DroppedFix{{Kind: FixMemory, Label: "Approved before the source changed", Why: "its links, formatting or placeholders are not those of this block"}}, res.Dropped)
}

// The translation of an earlier text can have an earlier number, so the reviewer
// gets it beside the candidate. A term fix writes only the words of its rule.
func TestFixCandidates_ShowTheChangedValues(t *testing.T) {
	tm := memory.NewInMemoryStore()
	require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: "1", Unit: "workspace.wait", HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("The workspace opens in 40 seconds")}, "nb": {model.TextR("Rommet åpnes om 40 sekunder")}}}))
	b := &model.Block{ID: "b1", Key: "workspace.wait", Translatable: true}
	b.SetSourceRuns([]model.Run{model.TextR("The workspace opens in 30 seconds")})
	b.SetTargetRuns("nb", []model.Run{model.TextR("Arbeidsrommet åpnes om 30 sekunder")})
	res, err := FixCandidates(t.Context(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm, TermRules: nbRules()})
	require.NoError(t, err)
	changed := map[FixKind][]check.ValueChange{}
	for _, c := range res.Candidates {
		changed[c.Kind] = c.ChangedValues
	}
	assert.Equal(t, map[FixKind][]check.ValueChange{
		FixTerm:   nil,
		FixMemory: {{Kind: check.FactNumber, Was: "30", Now: "40"}},
	}, changed)
}

// A variable a file writes in its text is held to the same rule as a code.
func TestFixCandidates_KeepsAVariableWrittenAsText(t *testing.T) {
	ctx := t.Context()
	b := &model.Block{ID: "b1", Translatable: true, SourceLocale: "en"}
	b.SetSourceText("Hello {{name}}")
	tm := memory.NewInMemoryStore()
	for id, target := range map[string]string{"lost": "Hei", "kept": "Hei, {{name}}"} {
		require.NoError(t, tm.Add(ctx, memory.Entry{ID: id, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": b.SourceRuns(), "nb": {model.TextR(target)}}}))
	}
	res, err := FixCandidates(ctx, FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "Hei, {{name}}", res.Candidates[0].Text)
	assert.Len(t, res.Dropped, 1)
}

// unread is a content memory that finds nothing but this text's history.
type unread struct{ *memory.InMemoryStore }

func (unread) Lookup(context.Context, *model.Block, model.LocaleID, model.LocaleID, memory.LookupOptions) ([]memory.Match, error) {
	return nil, errors.New("connection refused")
}

func TestFixCandidates_AnUnreadMemoryIsANote(t *testing.T) {
	tm := memory.NewInMemoryStore()
	require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: "1", Unit: "workspace.save", HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Save the room "), namePh()}, "nb": {model.TextR("Lagre rommet "), namePh()}}}))
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	b.Key = "workspace.save"
	res, err := FixCandidates(t.Context(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: unread{tm}})
	require.NoError(t, err)
	assert.Equal(t, []string{"the content memory could not be read: connection refused"}, res.Notes)
	require.Len(t, res.Candidates, 1, "what could be read is offered")
	assert.Equal(t, "Lagre rommet {name}", res.Candidates[0].Text)
	assert.Equal(t, "Approved before the source changed", res.Candidates[0].Label)

	b.SetSourceRuns([]model.Run{model.TextR("Save the room "), namePh()})
	res, err = FixCandidates(t.Context(), FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: unread{tm}})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "Approved before for the same words", res.Candidates[0].Label)
}

func TestFixCandidates_DropsACandidateThatBreaksAPlaceholder(t *testing.T) {
	ctx := context.Background()
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	tm := memory.NewInMemoryStore()
	require.NoError(t, tm.Add(ctx, memory.Entry{ID: "lost", Variants: map[model.LocaleID][]model.Run{
		"en": b.SourceRuns(),
		"nb": {model.TextR("Lagre arbeidsområdet")},
	}}))
	res, err := FixCandidates(ctx, FixCandidatesRequest{Block: b, Source: "en", Target: "nb", Memory: tm})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)
	require.NotEmpty(t, res.Dropped)
	assert.Equal(t, FixMemory, res.Dropped[0].Kind)
	assert.Contains(t, res.Dropped[0].Why, "placeholder")
}

// demoRewrite is an AI rewrite by the demo provider.
func demoRewrite(_ context.Context, instruction string) ([]tool.Tool, func(), error) {
	return []tool.Tool{aitools.NewAITranslateTool(aiprovider.NewDemoProvider(aiprovider.Config{}), aitools.AITranslateConfig{
		SourceLocale: "en", TargetLocale: "nb", Instruction: instruction, BatchSize: 1,
	})}, func() {}, nil
}

// The AI rewrite runs a one-block translate through the demo provider, a
// deterministic stub, with the instruction FixInstruction builds.
func TestFixCandidates_AIRewriteOnRequest(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	var asked string
	chain := func(ctx context.Context, instruction string) ([]tool.Tool, func(), error) {
		asked = instruction
		return demoRewrite(ctx, instruction)
	}
	res, err := FixCandidates(context.Background(), FixCandidatesRequest{
		Block: b, Source: "en", Target: "nb", Reason: FixReasonTone, AI: chain,
	})
	require.NoError(t, err)
	assert.Contains(t, asked, "Lagre arbeidsrommet {name}", "the instruction carries the draft")
	assert.Contains(t, asked, "tone")
	require.Len(t, res.Candidates, 1, "%+v %+v", res.Dropped, res.Notes)
	c := res.Candidates[0]
	assert.Equal(t, FixAI, c.Kind)
	assert.Equal(t, []FixReason{FixReasonTone}, c.Reasons)
	assert.True(t, model.DiffRunCodes(b.SourceRuns(), c.Runs).Balanced())
	assert.Equal(t, "Lagre arbeidsrommet {name}", model.RenderRunsWithData(b.TargetRuns("nb")), "the block is left as it was")
}

func TestFixCandidates_AIUnavailableIsANote(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	res, err := FixCandidates(context.Background(), FixCandidatesRequest{
		Block: b, Source: "en", Target: "nb",
		AI: func(context.Context, string) ([]tool.Tool, func(), error) {
			return nil, nil, errors.New("no AI provider is configured")
		},
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)
	assert.Equal(t, []string{"no AI rewrite: no AI provider is configured"}, res.Notes)
}

// A caller whose reader is on another machine words the notes itself.
func TestFixCandidates_TheCallerWordsTheNotes(t *testing.T) {
	b := fixBlock(model.TextR("Lagre arbeidsrommet "), namePh())
	var causes []string
	res, err := FixCandidates(context.Background(), FixCandidatesRequest{
		Block: b, Source: "en", Target: "nb", Memory: unreadMemory{},
		AI: func(context.Context, string) ([]tool.Tool, func(), error) {
			return nil, nil, errors.New("key sk-1 refused")
		},
		Note: func(kind FixKind, err error) string {
			causes = append(causes, err.Error())
			return "no " + string(kind)
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"no memory", "no ai"}, res.Notes)
	assert.Equal(t, []string{"disk gone", "key sk-1 refused"}, causes)
}

// unreadMemory is a content memory whose lookups fail.
type unreadMemory struct{ memory.ContentMemory }

func (unreadMemory) Lookup(context.Context, *model.Block, model.LocaleID, model.LocaleID, memory.LookupOptions) ([]memory.Match, error) {
	return nil, errors.New("disk gone")
}

func TestFixCandidates_ReasonOrdersTheKinds(t *testing.T) {
	assert.Equal(t, []FixKind{FixTerm, FixMemory, FixAI}, fixOrder(FixReasonWrongTerm))
	assert.Equal(t, []FixKind{FixMemory, FixAI, FixTerm}, fixOrder(FixReasonMeaning))
	assert.Equal(t, []FixKind{FixAI, FixMemory, FixTerm}, fixOrder(FixReasonGrammar))
	_, err := ParseFixReason("rude")
	assert.Error(t, err)
}

func TestClassifyDeckCard(t *testing.T) {
	score := func(n int) *int { return &n }
	tests := []struct {
		name  string
		facts DeckFacts
		want  DeckGroup
	}{
		{"clean and high", DeckFacts{Score: score(92), SourceChars: 40}, DeckFast},
		{"at the bar", DeckFacts{Score: score(80)}, DeckFast},
		{"low score", DeckFacts{Score: score(60)}, DeckCloser},
		{"no score", DeckFacts{}, DeckCloser},
		{"a finding that does not fail", DeckFacts{Findings: 1, Score: score(95)}, DeckCloser},
		{"a failing finding", DeckFacts{Findings: 1, FailingFindings: 1, Score: score(95)}, DeckDesk},
		{"stale", DeckFacts{Stale: true, Score: score(95)}, DeckDesk},
		{"made for an earlier original", DeckFacts{OriginalChanged: true, Score: score(95)}, DeckDesk},
		{"redraft", DeckFacts{RejectedRedraft: true, Score: score(95)}, DeckDesk},
		{"rejected as it stands", DeckFacts{Rejected: true, Score: score(95)}, DeckAside},
		{"rejected with a failing finding", DeckFacts{Rejected: true, FailingFindings: 1}, DeckAside},
		{"long source", DeckFacts{SourceChars: 281, Score: score(95)}, DeckDesk},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := ClassifyDeckCard(tc.facts, DeckPolicy{})
			assert.Equal(t, tc.want, got)
			assert.NotEmpty(t, reason)
		})
	}
	got, _ := ClassifyDeckCard(DeckFacts{SourceChars: 100, Score: score(95)}, DeckPolicy{LongSourceChars: 50})
	assert.Equal(t, DeckDesk, got, "the policy's limit applies")
}
