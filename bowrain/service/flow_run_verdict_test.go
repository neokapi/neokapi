package service

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A tool's output is never a verdict: a flow run stores what it produced as
// the run's draft, at translated at most, and never over an approved
// translation.

// verdictTool writes text as the French translation of every block, at status.
func verdictTool(text string, status model.TargetStatus) func() tool.Tool {
	return func() tool.Tool {
		return &tool.BaseTool{ToolName: "claims-verdict", Produce: func(v tool.VariantView) error {
			v.SetEdition(model.EditionKey{Locale: "fr"}, model.Edition{
				Runs: []model.Run{{Text: &model.TextRun{Text: text}}}, Status: model.Status(status),
			})
			return nil
		}}
	}
}

func verdictFlow() *flow.FlowDefinition {
	return &flow.FlowDefinition{ID: "claims-verdict", Name: "Claims a verdict", Nodes: []flow.FlowNode{
		{ID: "claims-verdict", Type: flow.NodeTool, Name: "claims-verdict"},
	}}
}

// frOf is the French translation of the block of a.json whose source is source.
func frOf(t *testing.T, cs store.ContentStore, source string) (string, model.TargetStatus) {
	t.Helper()
	for _, b := range itemBlocks(t, cs, "a.json") {
		if b.SourceText() == source {
			e, _ := b.TargetEdition("fr")
			return model.RunsText(e.Runs), model.TargetStatus(e.Status)
		}
	}
	t.Fatalf("no block %q", source)
	return "", ""
}

func TestAFlowRunStoresAToolsClaimedVerdictAtTranslated(t *testing.T) {
	fs, cs, _ := newFlowRunFixture(t)
	fs.toolReg.Register("claims-verdict", verdictTool("Bonjour", model.TargetStatusEstablished))
	fs.allowDoubleTool("claims-verdict")
	_, err := fs.RunFlow(context.Background(), FlowRun{Definition: verdictFlow(), ProjectID: "p1", Items: []string{"a.json"}, TargetLocales: []string{"fr"}})
	require.NoError(t, err)
	text, status := frOf(t, cs, "Hello there.")
	assert.Equal(t, "Bonjour", text)
	assert.Equal(t, model.TargetStatusTranslated, status)
}

// seedFrench stores a.json with "Hello there." translated as french at status.
func seedFrench(t *testing.T, cs store.ContentStore, french string, status model.TargetStatus) {
	t.Helper()
	b := translatableBlock("a1", "Hello there.")
	b.SetTargetEdition(model.EditionKey{Locale: "fr"}, model.Edition{
		Runs: []model.Run{{Text: &model.TextRun{Text: french}}}, Status: model.Status(status),
	})
	require.NoError(t, cs.StoreBlocksForItem(context.Background(), "p1", "main", "a.json", []*model.Block{b, translatableBlock("a2", "Good morning.")}))
	_, held := frOf(t, cs, "Hello there.")
	require.Equal(t, status, held)
}

func TestAFlowRunNeverReplacesAnApprovedTranslation(t *testing.T) {
	fs, cs, _ := newFlowRunFixture(t)
	ctx := context.Background()
	seedFrench(t, cs, "Bonjour", model.TargetStatusEstablished)

	fs.toolReg.Register("claims-verdict", verdictTool("Salut", model.TargetStatusTranslated))
	fs.allowDoubleTool("claims-verdict")
	res, err := fs.RunFlow(ctx, FlowRun{Definition: verdictFlow(), ProjectID: "p1", Items: []string{"a.json"}, TargetLocales: []string{"fr"}})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Kept)

	text, status := frOf(t, cs, "Hello there.")
	assert.Equal(t, "Bonjour", text, "the approved translation stays")
	assert.Equal(t, model.TargetStatusEstablished, status)
	text, _ = frOf(t, cs, "Good morning.")
	assert.Equal(t, "Salut", text, "a translation nobody approved takes the run's draft")
}

func TestAFlowRunCannotRaiseATranslationItLeavesAlone(t *testing.T) {
	fs, cs, _ := newFlowRunFixture(t)
	seedFrench(t, cs, "Bonjour", model.TargetStatusTranslated)

	// The same wording, claimed approved.
	fs.toolReg.Register("claims-verdict", verdictTool("Bonjour", model.TargetStatusEstablished))
	fs.allowDoubleTool("claims-verdict")
	_, err := fs.RunFlow(context.Background(), FlowRun{Definition: verdictFlow(), ProjectID: "p1", Items: []string{"a.json"}, TargetLocales: []string{"fr"}})
	require.NoError(t, err)

	text, status := frOf(t, cs, "Hello there.")
	assert.Equal(t, "Bonjour", text)
	assert.Equal(t, model.TargetStatusTranslated, status)
}

func TestAFlowRunsDraftIsDirectedByThePersonWhoStartedIt(t *testing.T) {
	fs, cs, _ := newFlowRunFixture(t)
	// A person starts the run.
	ctx := bstore.WithChangeContext(context.Background(), bstore.ChangeContext{Actor: "u-runner"})
	fs.toolReg.Register("claims-verdict", verdictTool("Bonjour", model.TargetStatusTranslated))
	fs.allowDoubleTool("claims-verdict")
	_, err := fs.RunFlow(ctx, FlowRun{Definition: verdictFlow(), ProjectID: "p1", Items: []string{"a.json"}, TargetLocales: []string{"fr"}, Actor: "u-runner"})
	require.NoError(t, err)

	var id string
	for _, b := range itemBlocks(t, cs, "a.json") {
		if b.SourceText() == "Hello there." {
			id = b.ID
		}
	}
	var author, directedBy string
	require.NoError(t, cs.(*bstore.PostgresStore).DB().QueryRowContext(ctx,
		`SELECT author, directed_by FROM block_history
		 WHERE project_id='p1' AND block_id=$1 AND locale='fr' AND change_type IN ('target_added', 'target_modified')
		 ORDER BY id DESC LIMIT 1`, id).Scan(&author, &directedBy))
	assert.Empty(t, author, "the tool wrote the draft, no person")
	assert.Equal(t, "u-runner", directedBy, "the person who started the run directed it")

	// The review gate judges the director as the draft's author today.
	authors, err := cs.(store.TargetAuthorStore).LastTargetAuthors(ctx, "p1", "main", []string{id}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, "u-runner", authors[store.TargetRef{BlockID: id, Locale: "fr"}])
}
