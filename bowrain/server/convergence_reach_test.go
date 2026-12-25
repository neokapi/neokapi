package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Somebody keeps 200 terms in one go. The feed tells of it in one entry, and every
// document that holds a text with one of them is checked: a sentence that stands in
// three documents is one text of the graph and three to check. The entry has one
// line of numbers.
func TestContextScanApprove_ManyTermsAreOneDecision(t *testing.T) {
	const kept = 200
	s, scanID := setupScanApproval(t)
	ctx := t.Context()
	cs := s.ContentStore.(*bstore.PostgresStore)
	db := cs.DB()

	proj := &platstore.Project{
		Name: "Travel", WorkspaceID: approveWSID, DefaultSourceLanguage: "en-US", TargetLanguages: []model.LocaleID{"de", "fr"},
	}
	require.NoError(t, cs.CreateProject(ctx, proj))
	for i := range 9 {
		b := model.NewBlock("t", fmt.Sprintf("Keep word%03d in the bag.", i/3))
		for _, l := range proj.TargetLanguages {
			b.SetTargetText(l, "Im Koffer.")
		}
		item := fmt.Sprintf("trip-%d.md", i)
		require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: item, Format: "markdown", ItemType: "file"}))
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", item, []*model.Block{b}))
	}

	s.ActivityStore = bstore.NewActivityStore(db.DB)
	recorder := bevent.NewActivityRecorder(s.ActivityStore, s.EventBus)
	t.Cleanup(recorder.Close)
	g := platgraph.NewSQLGraphStore(db.Pool())
	require.NoError(t, g.EnsureGraph(ctx))
	s.GraphStore = g
	// The workspace has one terms store, under its id and its address.
	tb, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, approveWSSlug))
	require.NoError(t, err)
	s.wsStores.termsFactory = func() terms.Store { return tb }
	s.startTermsGraphRefresh(g, 200*time.Millisecond)
	s.convergence = newConvergenceOrchestrator(s)
	s.convergence.reconcileEvery = 25 * time.Millisecond
	s.subscribeConvergeOnPush()
	words := make([]map[string]string, kept)
	for i := range words {
		words[i] = map[string]string{"term": fmt.Sprintf("word%03d", i)}
	}
	body, err := json.Marshal(map[string]any{"profile": map[string]string{"name": "Acme Voice"}, "locale": "en-US", "terms": words})
	require.NoError(t, err)
	rec, err := approveScan(t, s, scanID, string(body))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	marks := map[string]string{}
	require.Eventually(t, func() bool {
		var raw string
		err := db.QueryRowContext(ctx, `SELECT COALESCE(json_object_agg(item, decisions), '{}')::text FROM convergence_work WHERE project_id = $1`, proj.ID).Scan(&raw)
		return err == nil && json.Unmarshal([]byte(raw), &marks) == nil && len(marks) == 9
	}, 20*time.Second, 25*time.Millisecond, "every document that holds one of the three sentences")
	var decision string
	for item, d := range marks {
		require.NotContains(t, d, ",", item)
		decision = d
	}

	// The rows of all the events are there once the last one is.
	var told []bstore.Activity
	require.Eventually(t, func() bool {
		page, err := s.ActivityStore.List(ctx, bstore.ActivityQuery{WorkspaceID: approveWSID, Limit: kept + 50})
		if err != nil {
			return false
		}
		told = nil
		created := 0
		for _, a := range page.Activities {
			if a.Type == bstore.ActivityConceptCreated {
				created++
			}
			if decisionOfEntry(&a) == decision {
				told = append(told, a)
			}
		}
		return created == kept
	}, 10*time.Second, 20*time.Millisecond)
	require.Len(t, told, 1)
	assert.Equal(t, kept, told[0].Counts["add"])
	assert.Len(t, platev.ParseContextChange(told[0].Data).Samples, platev.MaxContextSamples)

	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })
	var led bstore.LedTo
	require.Eventually(t, func() bool {
		all, err := s.ConvergenceRunStore.WhatDecisionsLedTo(ctx, []bstore.LedToScope{{ProjectID: proj.ID, Stream: "main"}}, []string{decision})
		led = all[decision]
		return err == nil && led.Checked > 0
	}, 20*time.Second, 25*time.Millisecond)
	assert.Equal(t, 18, led.Checked, "nine documents in two languages")

	// The rest of the act comes after the check of its first part, and the number
	// is of both.
	more := model.NewBlock("t", "Take the ferry.")
	more.SetTargetText("de", "Mit der Fähre.")
	more.SetTargetText("fr", "En ferry.")
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: "ferry.md", Format: "markdown", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "ferry.md", []*model.Block{more}))
	ferry := termtypes.Concept{ID: "ferry", Terms: []termtypes.Term{{Text: "ferry", Locale: "en-US", Status: model.TermApproved}}}
	require.NoError(t, tb.AddConcept(ctx, ferry))
	late := conceptEvent(knowledge.EventConceptCreated, approveWSID, ferry.ID, "u-approve")
	late.DecisionID = decision
	s.publishKnowledgeEventsIn(ctx, approveWSSlug, "u-approve", []knowledge.MergeEvent{late})
	require.Eventually(t, func() bool {
		all, err := s.ConvergenceRunStore.WhatDecisionsLedTo(ctx, []bstore.LedToScope{{ProjectID: proj.ID, Stream: "main"}}, []string{decision})
		led = all[decision]
		return err == nil && led.Checked > 18
	}, 20*time.Second, 25*time.Millisecond)
	assert.Equal(t, 20, led.Checked)

	var asked int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM decision_checks WHERE project_id = $1`, proj.ID).Scan(&asked))
	assert.Equal(t, 1, asked)
}
