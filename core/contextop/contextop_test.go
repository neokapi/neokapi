package contextop_test

import (
	"context"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openWorkspace opens a real local workspace in a directory of its own. Every
// test here drives the log through the backend it will use in production.
func openWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	ws, err := workspace.OpenLocal(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

func person(name string) optypes.Actor {
	return optypes.Actor{Kind: optypes.ActorPerson, Name: name}
}

func agent(name, session string) optypes.Actor {
	return optypes.Actor{Kind: optypes.ActorAgent, Name: name, Session: session}
}

func termRule(term, replacement string, advisory bool) optypes.Subject {
	return optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{
		Term: term, Replacement: replacement, Advisory: advisory,
	}}
}

func TestLedger_AppendAndRead(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	written, err := ledger.Append(ctx, contextop.Record{
		Project:  "prj_docs",
		Actor:    agent("claude", "s1"),
		Kind:     contextop.KindObserve,
		Subject:  termRule("utilise", "use", false),
		Evidence: []optypes.Evidence{{Path: "docs/guide.md", Unit: "p1", Quote: "we utilise it"}},
	})
	require.NoError(t, err)
	assert.True(t, workspace.ValidOpID(written.ID), "the log gives the operation an id every log agrees on")
	assert.Equal(t, workspace.ShortOpID(written.ID), written.Short, "and a short form a person types")
	assert.Equal(t, optypes.StatusSuggested, written.Status, "a proposal starts as a candidate")
	assert.False(t, written.At.IsZero(), "the operation is stamped from Go's clock")
	assert.Equal(t, contextop.LevelProject, written.Scope.Level, "a rule starts scoped to its project")

	read, err := ledger.Get(ctx, written.Short)
	require.NoError(t, err)
	assert.Equal(t, written.Subject, read.Subject)
	assert.Equal(t, written.Evidence, read.Evidence)
	assert.Equal(t, written.Actor, read.Actor)

	_, err = ledger.Get(ctx, "99")
	assert.ErrorIs(t, err, contextop.ErrNotFound)
}

func TestLedger_FoldsStatusFromLaterOperations(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		act  contextop.Kind
		want optypes.Status
	}{
		{"keeping establishes a suggestion", contextop.KindKeep, optypes.StatusEstablished},
		{"dropping sets it aside", contextop.KindDrop, optypes.StatusDropped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)
			proposed, err := ledger.Append(ctx, contextop.Record{
				Project: "prj_docs", Actor: agent("claude", "s1"),
				Kind: contextop.KindObserve, Subject: termRule("utilise", "use", false),
			})
			require.NoError(t, err)

			_, err = ledger.Append(ctx, contextop.Record{
				Project: "prj_docs", Actor: person("asgeir"), Kind: tt.act, Target: proposed.ID,
			})
			require.NoError(t, err)

			folded, err := ledger.Get(ctx, proposed.ID)
			require.NoError(t, err)
			assert.Equal(t, tt.want, folded.Status)
			assert.Equal(t, tt.want.Answers(), folded.Status.Answers())
		})
	}
}

func TestLedger_ConfirmCarriesEditsAndScope(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	proposed, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: agent("claude", "s1"),
		Kind: contextop.KindObserve, Subject: termRule("utilise", "use", true),
	})
	require.NoError(t, err)

	_, err = ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindKeep, Target: proposed.ID,
		Subject: termRule("utilise", "use", false),
		Scope:   contextop.Scope{Level: contextop.LevelWorkspace},
	})
	require.NoError(t, err)

	folded, err := ledger.Get(ctx, proposed.ID)
	require.NoError(t, err)
	rule, ok := folded.Rule()
	require.True(t, ok)
	assert.False(t, rule.Advisory, "a confirmation's edit replaces the proposed rule")
	assert.Equal(t, contextop.LevelWorkspace, folded.Scope.Level, "keeping can widen in the same step")
}

func TestLedger_ResetSetsAsideEverythingAfterItsPoint(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	before, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: agent("claude", "s0"),
		Kind: contextop.KindObserve, Subject: termRule("synergy", "use", false),
	})
	require.NoError(t, err)
	var first string
	for _, term := range []string{"utilise", "leverage"} {
		r, err := ledger.Append(ctx, contextop.Record{
			Project: "prj_docs", Actor: agent("claude", "s1"),
			Kind: contextop.KindObserve, Subject: termRule(term, "use", false),
		})
		require.NoError(t, err)
		if first == "" {
			first = r.ID
		}
	}
	other, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_other", Actor: agent("claude", "s1"),
		Kind: contextop.KindObserve, Subject: termRule("utilize", "use", false),
	})
	require.NoError(t, err)

	reset, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindReset, Before: first,
	})
	require.NoError(t, err)

	setAside, err := ledger.Records(ctx, contextop.Filter{Project: "prj_docs", Session: "s1", Subjects: true})
	require.NoError(t, err)
	require.Len(t, setAside, 2)
	for _, r := range setAside {
		assert.Equal(t, optypes.StatusReset, r.Status)
		assert.False(t, r.Status.Answers())
	}
	kept, err := ledger.Get(ctx, before.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusSuggested, kept.Status, "what came before the point stands")
	elsewhere, err := ledger.Get(ctx, other.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusSuggested, elsewhere.Status, "another project is untouched")

	// A reset before the reset takes it back.
	_, err = ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindReset, Before: reset.ID,
	})
	require.NoError(t, err)
	restored, err := ledger.Records(ctx, contextop.Filter{Project: "prj_docs", Session: "s1", Subjects: true})
	require.NoError(t, err)
	for _, r := range restored {
		assert.Equal(t, optypes.StatusSuggested, r.Status)
	}
}

func TestLedger_DropReachesThroughADecision(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	proposed, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"),
		Kind: contextop.KindObserve, Subject: termRule("utilise", "use", false),
	})
	require.NoError(t, err)
	confirmed, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindKeep, Target: proposed.ID,
	})
	require.NoError(t, err)

	behind, err := ledger.Subject(ctx, confirmed.ID)
	require.NoError(t, err)
	assert.Equal(t, proposed.ID, behind.ID, "naming a decision reaches the rule it decided")

	_, err = ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindDrop, Target: confirmed.ID,
	})
	require.NoError(t, err)
	folded, err := ledger.Get(ctx, proposed.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusDropped, folded.Status)
	assert.False(t, folded.Established)
}

func TestLedger_Filters(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	_, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: agent("claude", "s1"),
		Kind: contextop.KindObserve, Subject: termRule("utilise", "use", false),
	})
	require.NoError(t, err)
	_, err = ledger.Append(ctx, contextop.Record{
		Project: "prj_web", Actor: person("asgeir"),
		Kind: contextop.KindObserve, Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "we address the reader as you"},
	})
	require.NoError(t, err)

	tests := []struct {
		name   string
		filter contextop.Filter
		want   int
	}{
		{"everything", contextop.Filter{}, 2},
		{"one project", contextop.Filter{Project: "prj_docs"}, 1},
		{"one session", contextop.Filter{Session: "s1"}, 1},
		{"one actor by name", contextop.Filter{Actor: "asgeir"}, 1},
		{"one actor by kind", contextop.Filter{Actor: "agent"}, 1},
		{"one status", contextop.Filter{Status: optypes.StatusSuggested}, 2},
		{"one kind", contextop.Filter{Kinds: []contextop.Kind{contextop.KindCorrect}}, 0},
		{"a limit", contextop.Filter{Limit: 1}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ledger.Records(ctx, tt.filter)
			require.NoError(t, err)
			assert.Len(t, got, tt.want)
		})
	}

	newest, err := ledger.Records(ctx, contextop.Filter{})
	require.NoError(t, err)
	require.Len(t, newest, 2)
	assert.Greater(t, newest[0].ID, newest[1].ID, "a log reads newest first")
}

func TestLedger_Session(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	var first string
	for _, term := range []string{"utilise", "leverage"} {
		written, err := ledger.Append(ctx, contextop.Record{
			Project: "prj_docs", Actor: agent("claude", "s1"),
			Kind: contextop.KindObserve, Subject: termRule(term, "use", false),
		})
		require.NoError(t, err)
		if first == "" {
			first = written.ID
		}
	}
	_, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: agent("claude", "s1"),
		Kind: contextop.KindObserve, Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "the product is written Kapi"},
	})
	require.NoError(t, err)
	_, err = ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindKeep, Target: first,
	})
	require.NoError(t, err)

	summary, err := ledger.Session(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 3, summary.Operations)
	assert.Equal(t, workspace.ProjectKey("prj_docs"), summary.Project)
	assert.Equal(t, 3, summary.ByKind[contextop.KindObserve])
	assert.Equal(t, 1, summary.ByStatus[optypes.StatusEstablished])
	assert.Equal(t, 2, summary.ByStatus[optypes.StatusSuggested])
	assert.False(t, summary.First.IsZero())

	empty, err := ledger.Session(ctx, "s-unknown")
	require.NoError(t, err)
	assert.Zero(t, empty.Operations, "a session that did nothing here summarizes as nothing")

	_, err = ledger.Session(ctx, "  ")
	assert.Error(t, err)
}

func TestLedger_RejectsAnUnknownKindAndAMissingTarget(t *testing.T) {
	ctx := context.Background()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	_, err := ledger.Append(ctx, contextop.Record{Project: "p", Kind: "ponder"})
	require.ErrorContains(t, err, "not an operation kind")

	_, err = ledger.Append(ctx, contextop.Record{
		Project: "p", Actor: person("asgeir"), Kind: contextop.KindKeep, Target: "zzzzzzzz",
	})
	assert.ErrorIs(t, err, contextop.ErrNotFound)
}

func TestLedger_ResolvesATypedPrefix(t *testing.T) {
	ctx := t.Context()
	ledger := contextop.NewLedger(openWorkspace(t), contextop.Allow)

	var written []contextop.Record
	for _, term := range []string{"utilise", "leverage", "synergy"} {
		r, err := ledger.Append(ctx, contextop.Record{
			Project: "prj_docs", Actor: agent("claude", "s1"),
			Kind: contextop.KindObserve, Subject: termRule(term, "use", false),
		})
		require.NoError(t, err)
		written = append(written, r)
	}

	got, err := ledger.Get(ctx, "#"+strings.ToUpper(written[1].Short))
	require.NoError(t, err, "a short id copied from a log line resolves")
	assert.Equal(t, written[1].ID, got.ID)

	kept, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("asgeir"), Kind: contextop.KindKeep, Target: written[2].Short,
	})
	require.NoError(t, err)
	assert.Equal(t, written[2].ID, kept.Target, "an acting operation stores the full id it resolved")

	// Every id recorded here shares its first characters, the time part, so a
	// prefix of them is ambiguous and the error lists the candidates.
	shared := written[0].ID[:4]
	_, err = ledger.Get(ctx, shared)
	var ambiguous *workspace.AmbiguousOpIDError
	require.ErrorAs(t, err, &ambiguous)
	assert.Contains(t, ambiguous.Candidates, written[0].Short, "the candidates read as short ids")
	assert.Len(t, ambiguous.Candidates, 4)

	_, err = ledger.Get(ctx, "zzzz")
	assert.ErrorIs(t, err, contextop.ErrNotFound)
}

func TestSubjectDescribe(t *testing.T) {
	tests := []struct {
		name    string
		subject optypes.Subject
		want    string
	}{
		{"a term rule with a replacement", termRule("utilise", "use", false), `term "use", not "utilise"`},
		{"a word to avoid", termRule("utilise", "", false), `term not "utilise"`},
		{"a word to write", termRule("", "use", false), `term "use"`},
		{
			"a term rule with other forms",
			optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{
				Term: "Quick cast", Forms: []string{"QuickCast"}, Replacement: "Quickcast",
			}},
			`term "Quickcast", not "Quick cast", "QuickCast"`,
		},
		{
			"a content-memory pair",
			optypes.Subject{Kind: optypes.SubjectMemory, Memory: &optypes.MemoryPair{
				Source: "Save", Target: "Lagre", TargetLocale: "nb-NO",
			}},
			`memory "Save" into nb-NO`,
		},
		{"a note", optypes.Subject{Kind: optypes.SubjectNote, Text: "we say you"}, `note "we say you"`},
		{"nothing", optypes.Subject{}, ""},
		{"a term rule with no rule", optypes.Subject{Kind: optypes.SubjectTerm}, "term"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.subject.Describe())
		})
	}
}

// A project removed from the workspace (workspace.Forget) begins again with an
// empty record: what was recorded before the removal built a context the
// removal deleted, so the log reports nothing of it, as the projector replays
// nothing of it. What is recorded after the removal, and every other project,
// reads as before.
func TestLedger_RemovalDropsWhatCameBefore(t *testing.T) {
	ctx := context.Background()
	ws := openWorkspace(t)
	ledger := contextop.NewLedger(ws, contextop.Allow)

	for _, term := range []string{"utilise", "leverage"} {
		_, err := ledger.Append(ctx, contextop.Record{
			Project: "prj_docs", Actor: agent("claude", "s1"),
			Kind: contextop.KindObserve, Subject: termRule(term, "use", false),
		})
		require.NoError(t, err)
	}
	other, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_other", Actor: agent("claude", "s1"),
		Kind: contextop.KindObserve, Subject: termRule("utilize", "use", false),
	})
	require.NoError(t, err)

	_, err = ws.Register(ctx, "prj_docs", "docs", "")
	require.NoError(t, err)
	require.NoError(t, ws.Forget(ctx, "prj_docs"))

	after, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: agent("claude", "s2"),
		Kind: contextop.KindObserve, Subject: termRule("synergy", "use", false),
	})
	require.NoError(t, err)

	docs, err := ledger.Records(ctx, contextop.Filter{Project: "prj_docs"})
	require.NoError(t, err)
	require.Len(t, docs, 1, "only what was recorded after the removal")
	assert.Equal(t, after.ID, docs[0].ID)

	elsewhere, err := ledger.Records(ctx, contextop.Filter{Project: "prj_other"})
	require.NoError(t, err)
	require.Len(t, elsewhere, 1, "another project is untouched")
	assert.Equal(t, other.ID, elsewhere[0].ID)
}
