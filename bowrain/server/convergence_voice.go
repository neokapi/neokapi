package server

import (
	"context"
	"log/slog"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A change to a voice profile, a voice rule, a binding or a decision marks
// every stream of the workspace's on-push projects for a recheck (#4398 stage
// 4). The graph holds no edge from a block to the voice that governs it, and
// a profile reaches a block through the binding ladder (core/voicescope) and
// through the profiles that extend it. So the recheck resolves the voice at
// each point: the whole-stream derive holds every target to the checks at its
// point, with no AI, and only the targets that fail are drafted.

// voiceRecheckEvents are the events that change the voice a point resolves.
var voiceRecheckEvents = map[platev.EventType]bool{
	platev.EventVoiceProfileUpdated:   true,
	platev.EventVoiceRulePromoted:     true,
	platev.EventVoiceRuleAutoPromoted: true,
	platev.EventVoiceRuleDemoted:      true,
}

// voiceRecheckKinds are the context items whose recording can change the
// checks at a point: the voice, its rules, a binding, a declared term rule,
// and a decision, which keeps or drops one of them.
var voiceRecheckKinds = []platev.ContextItemKind{
	platev.ContextItemVoiceRule, platev.ContextItemVoiceProfile, platev.ContextItemBinding,
	platev.ContextItemTermRule, platev.ContextItemDecision,
}

// changesVoice reports whether an event changes the voice, the rules or the
// decisions that the checks at a point read. A context change that wrote
// terms alone is left to the terms refresh, which publishes terms.changed.
func changesVoice(ev platev.Event) bool {
	if voiceRecheckEvents[ev.Type] {
		return true
	}
	if ev.Type != platev.EventContextRecorded {
		return false
	}
	c := platev.ParseContextChange(ev.Data)
	for _, k := range voiceRecheckKinds {
		if c.ItemKind == k || len(c.Counts[k]) > 0 {
			return true
		}
	}
	return false
}

// markVoiceReach marks every stream of the workspace's on-push projects for
// a recheck, once per event.
func (s *Server) markVoiceReach(ev platev.Event) error {
	if s.convergence == nil || s.ContentStore == nil || s.ConvergenceRunStore == nil || ev.WorkspaceID == "" {
		return nil
	}
	return s.actOnce(convergeOnPushGroup, ev, func() error {
		// Event-bus callback: the marks outlive the request that changed
		// the voice.
		s.convergence.markWorkspaceStreams(context.Background(), ev.WorkspaceID, string(ev.Type))
		return nil
	})
}

// markWorkspaceStreams marks each active stream of the workspace's on-push
// projects with a check mark of every item in every language.
func (o *convergenceOrchestrator) markWorkspaceStreams(ctx context.Context, workspaceID, cause string) {
	cs := o.server.ContentStore
	projects, err := cs.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing a workspace's projects for a recheck failed",
			"workspace", workspaceID, "error", err)
		return
	}
	marked := 0
	for _, proj := range projects {
		if platstore.NormalizeConvergePolicy(proj.ConvergePolicy) != platstore.ConvergePolicyOnPush {
			continue
		}
		streams, err := cs.ListStreams(ctx, proj.ID, false)
		if err != nil {
			slog.WarnContext(ctx, "convergence: listing a project's streams for a recheck failed",
				"project", proj.ID, "error", err)
			continue
		}
		for _, st := range streams {
			o.markWork(ctx, proj.ID, runStream(st.Name), bstore.WorkMark{Kind: bstore.WorkCheck})
			marked++
		}
	}
	if marked > 0 {
		slog.InfoContext(ctx, "convergence: a voice or decision change marked streams for a recheck",
			"workspace", workspaceID, "streams", marked, "cause", cause)
		o.nudge()
	}
}
