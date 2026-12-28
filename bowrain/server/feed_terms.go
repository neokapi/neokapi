package server

import (
	"cmp"

	"github.com/labstack/echo/v5"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// conceptWritten publishes the caller's own write of concept: op is what they did
// to it, and t the event for one that is in force. A write that admission let
// stand as a suggestion is told as one, and changes nothing a check reads.
func (s *Server) conceptWritten(c *echo.Context, out *termslog.Outcome, t knowledge.EventType, op platev.ContextOperation, concept termtypes.Concept) {
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	if out.Suggested() {
		change, project := conceptChange(platev.ContextOpPropose, concept, "")
		s.emitContextChange(c, platev.EventContextRecorded, project, concept.ID, change)
		return
	}
	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{conceptEdited(t, wsID, actor, op, concept, "")})
}

// conceptEdited is conceptEvent for what the caller did to concept themselves,
// so that the feed tells of it: they added it, edited it, or answered a
// suggestion with it. word names what they did it to, when that is not what the
// concept says as a rule.
func conceptEdited(t knowledge.EventType, workspaceID, actor string, op platev.ContextOperation, concept termtypes.Concept, word string) knowledge.MergeEvent {
	ev := conceptEvent(t, workspaceID, concept.ID, actor)
	change, project := conceptChange(op, concept, word)
	ev.ProjectID, ev.Change = project, &change
	return ev
}

// termsKept publishes the events of terms kept in one go as one decision. An event
// goes out when the next one comes, and the last carries what all of them changed,
// so the feed tells of it in one entry.
type termsKept struct {
	decision string
	publish  func(knowledge.MergeEvent)
	last     *knowledge.MergeEvent
}

func (k *termsKept) add(ev knowledge.MergeEvent) {
	ev.DecisionID = k.decision
	if k.last != nil {
		k.last.Change.Merge(*ev.Change)
		ev.Change, k.last.Change = k.last.Change, nil
		k.publish(*k.last)
	}
	k.last = &ev
}

// done publishes the last event. It is called once, also when keeping the terms
// stopped part-way.
func (k *termsKept) done() {
	if k.last != nil {
		k.publish(*k.last)
	}
}

// conceptsImported publishes the concepts an import writes: wrote takes each one,
// and done is called when the import has ended, also with an error. There is one
// event for each concept, as for any other write of one, so what follows a change
// of the terms also follows an import: approved translations are checked again.
// The feed has one entry for the import.
func (s *Server) conceptsImported(c *echo.Context) (wrote func(concept termtypes.Concept, created bool), done func()) {
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	kept := termsKept{decision: id.New(), publish: func(ev knowledge.MergeEvent) {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{ev})
	}}
	return func(concept termtypes.Concept, created bool) {
		t, op := knowledge.EventConceptUpdated, platev.ContextOpEdit
		if created {
			t, op = knowledge.EventConceptCreated, platev.ContextOpAdd
		}
		kept.add(conceptEdited(t, wsID, actor, op, concept, ""))
	}, kept.done
}

// conceptChange is what op did to concept, as the feed shows it, and the project
// it is filed under. Whoever may view that project reads it. A concept limited to
// one project is filed there. One limited to several is filed under none of them
// and names no term (knowledge.Audience.File).
func conceptChange(op platev.ContextOperation, concept termtypes.Concept, word string) (platev.ContextChange, string) {
	change := platev.ContextChange{
		ActorKind: platev.ContextActorPerson, ItemID: concept.ID,
		Counts: platev.ContextCounts{platev.ContextItemTerm: {op: 1}},
	}
	limits := knowledge.Audience{}
	if projects := platstore.ConceptProjects(concept); len(projects) > 0 {
		limits.OneOf = [][]string{projects}
	}
	project, named := limits.File("")
	if named {
		sample := ruleSample(concept)
		if word != "" {
			sample = platev.ContextSample{Kind: platev.ContextItemTerm, Term: word}
		}
		sample.Operation = op
		change.AddSample(sample)
	}
	return change, project
}

// ruleSample is a concept as the feed names it: the word rule it states, when it
// forbids a term, or else the term to write.
func ruleSample(concept termtypes.Concept) platev.ContextSample {
	if len(concept.Terms) == 0 {
		return platev.ContextSample{}
	}
	first := concept.Terms[0]
	with := func(status model.TermStatus) string {
		for _, t := range concept.Terms {
			if t.Status == status && t.Locale == first.Locale {
				return t.Text
			}
		}
		return ""
	}
	avoid, use := with(model.TermForbidden), with(model.TermPreferred)
	if avoid != "" {
		return platev.ContextSample{Kind: platev.ContextItemTermRule, Term: avoid, Replacement: use}
	}
	return platev.ContextSample{Kind: platev.ContextItemTerm, Term: cmp.Or(use, first.Text)}
}
