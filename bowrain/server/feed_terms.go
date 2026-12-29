package server

import (
	"cmp"

	"github.com/labstack/echo/v5"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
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

// conceptChanges adds up what one person did to several concepts in one go, for
// one entry of the feed.
type conceptChanges struct {
	n       int
	change  platev.ContextChange
	project string
}

// add takes the change of one concept, and the project it is filed under
// (conceptChange). Whoever may view an entry's project reads the entry. Changes in
// one project are filed there. Others are filed under none, and then only the
// terms of the whole workspace are shown.
func (a *conceptChanges) add(change platev.ContextChange, project string) {
	a.n++
	if a.n == 1 {
		a.change, a.project = change, project
		return
	}
	if project != a.project {
		if a.project != "" {
			a.change.Samples = nil
		}
		if project != "" {
			change.Samples = nil
		}
		a.project = ""
	}
	a.change.Merge(change)
}

// termsKept publishes the events of terms kept in one go as one decision. An event
// goes out when the next one comes, and the last has what all of them changed, so
// the feed has one entry for them.
type termsKept struct {
	decision string
	publish  func(knowledge.MergeEvent)
	last     *knowledge.MergeEvent
	all      conceptChanges
}

func (k *termsKept) add(ev knowledge.MergeEvent) {
	if k.last != nil {
		k.publish(*k.last)
	}
	k.all.add(*ev.Change, ev.ProjectID)
	ev.DecisionID, ev.Change = k.decision, nil
	k.last = &ev
}

// done publishes the last event. It is called once, also when keeping the terms
// stopped part-way.
func (k *termsKept) done() {
	if k.last != nil {
		k.last.ProjectID, k.last.Change = k.all.project, &k.all.change
		k.publish(*k.last)
	}
}

// conceptsWritten publishes the concepts of one write, such as an import: wrote
// takes each one once the write is stored, and done is called after the last.
// There is one event for each concept in force, as for a concept written alone, so
// what follows a change of the terms also follows this one: approved translations
// are checked again. The feed has one entry for all of them, and one for the
// concepts that wait for a person, which change nothing a check reads.
func (s *Server) conceptsWritten(c *echo.Context) (wrote func(sqlterms.ImportedRow), done func()) {
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	kept := termsKept{decision: id.New(), publish: func(ev knowledge.MergeEvent) {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{ev})
	}}
	var waiting conceptChanges
	wrote = func(row sqlterms.ImportedRow) {
		switch {
		case row.Suggested:
			waiting.add(conceptChange(platev.ContextOpPropose, row.Concept, ""))
		case row.Created:
			kept.add(conceptEdited(knowledge.EventConceptCreated, wsID, actor, platev.ContextOpAdd, row.Concept, ""))
		default:
			kept.add(conceptEdited(knowledge.EventConceptUpdated, wsID, actor, platev.ContextOpEdit, row.Concept, ""))
		}
	}
	return wrote, func() {
		kept.done()
		s.emitContextChange(c, platev.EventContextRecorded, waiting.project, waiting.change.ItemID, waiting.change)
	}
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
