package server

import (
	"context"
	"log/slog"
	"slices"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	coreprofile "github.com/neokapi/neokapi/core/profile"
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

// checkSettings are the project and stream properties the checks at a point
// read: the voice binding (profile, channel and persona) and the recipe's
// term rules. A project or stream whose properties change one of them is
// marked for a recheck, and nothing else is (recipeChangeSourceStream).
var checkSettings = []string{
	coreprofile.PropertyProfileID, coreprofile.PropertyChannel, coreprofile.PropertyPersona,
	platstore.TermRulesProperty,
}

// recipeChangeSourceStream is the RecipeChange source of a change to one
// stream's properties. The change reaches that stream alone.
const recipeChangeSourceStream = "stream"

// changedCheckSettings lists the settings of checkSettings whose value differs
// between before and after, in checkSettings order, as recipe setting changes.
func changedCheckSettings(before, after map[string]string) []platev.SettingChange {
	var out []platev.SettingChange
	for _, key := range checkSettings {
		if before[key] != after[key] {
			out = append(out, platev.SettingChange{Name: key, Before: before[key], After: after[key]})
		}
	}
	return out
}

// changesCheckSettings reports whether a recipe change changed a setting the
// checks at a point read.
func changesCheckSettings(rc platev.RecipeChange) bool {
	for _, ch := range rc.Settings {
		if slices.Contains(checkSettings, ch.Name) {
			return true
		}
	}
	return false
}

// changesVoice reports whether an event changes the voice, the rules or the
// decisions that the checks at a point read. A context change that wrote
// terms alone is left to the terms refresh, which publishes terms.changed.
func changesVoice(ev platev.Event) bool {
	if voiceRecheckEvents[ev.Type] {
		return true
	}
	if ev.Type == platev.EventRecipeChanged {
		return changesCheckSettings(platev.ParseRecipeChange(ev.Data))
	}
	if ev.Type != platev.EventContextRecorded {
		return false
	}
	c := platev.ParseContextChange(ev.Data)
	for _, k := range voiceRecheckKinds {
		if c.ItemKind == k && c.Operation != platev.ContextOpPropose {
			return true
		}
		// What is only proposed changes no check: its approval is an event of
		// its own.
		for op := range c.Counts[k] {
			if op != platev.ContextOpPropose {
				return true
			}
		}
	}
	return false
}

// markVoiceReach marks streams for a recheck, once per event. A change to a
// project's or a stream's settings (a recipe change) reaches that project or
// that stream; any other change reaches every stream of the workspace's
// on-push projects.
func (s *Server) markVoiceReach(ev platev.Event) error {
	if s.convergence == nil || s.ContentStore == nil || s.ConvergenceRunStore == nil || ev.WorkspaceID == "" {
		return nil
	}
	return s.actOnce(convergeOnPushGroup, ev, func() error {
		// Event-bus callback: the marks outlive the request that changed
		// the voice.
		ctx := context.Background()
		s.convergence.markFailingSources(ctx, ev.WorkspaceID)
		if ev.Type == platev.EventRecipeChanged {
			if ev.ProjectID == "" {
				return nil
			}
			stream := ""
			if rc := platev.ParseRecipeChange(ev.Data); rc.Source == recipeChangeSourceStream {
				stream = rc.Stream
			}
			s.convergence.markProjectStreams(ctx, ev.ProjectID, stream, string(ev.Type))
			return nil
		}
		d := decisionBehind(ev)
		d.Everything = true
		s.convergence.markWorkspaceStreams(ctx, ev.WorkspaceID, string(ev.Type), d)
		return nil
	})
}

// markWorkspaceStreams marks each active stream of the workspace's on-push
// projects with a check mark of every item in every language, for the decisions
// that ask for it.
func (o *convergenceOrchestrator) markWorkspaceStreams(ctx context.Context, workspaceID, cause string, decisions ...bstore.Decision) {
	projects, err := o.server.ContentStore.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing a workspace's projects for a recheck failed",
			"workspace", workspaceID, "error", err)
		return
	}
	marked := 0
	for _, proj := range projects {
		marked += o.markStreamsOf(ctx, proj, "", decisions...)
	}
	o.reportMarked(ctx, marked, "workspace", workspaceID, cause)
}

// markProjectStreams marks the project's active streams, or the one stream
// when stream is not empty, when the project's policy is on-push.
func (o *convergenceOrchestrator) markProjectStreams(ctx context.Context, projectID, stream, cause string) {
	proj, err := o.server.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading a project for a recheck failed",
			"project", projectID, "error", err)
		return
	}
	o.reportMarked(ctx, o.markStreamsOf(ctx, proj, stream), "project", projectID, cause)
}

// markStreamsOf marks the active streams of an on-push project, or the one of
// them named stream, with a check mark of every item in every language, for the
// decisions that ask for it. It returns how many streams it marked.
func (o *convergenceOrchestrator) markStreamsOf(ctx context.Context, proj *platstore.Project, stream string, decisions ...bstore.Decision) int {
	if proj == nil || platstore.NormalizeConvergePolicy(proj.ConvergePolicy) != platstore.ConvergePolicyOnPush {
		return 0
	}
	streams, err := o.server.ContentStore.ListStreams(ctx, proj.ID, false)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing a project's streams for a recheck failed",
			"project", proj.ID, "error", err)
		return 0
	}
	marked := 0
	for _, st := range streams {
		if stream != "" && st.Name != stream {
			continue
		}
		o.askForDecisions(ctx, proj.ID, runStream(st.Name), decisions)
		o.markWork(ctx, proj.ID, runStream(st.Name), bstore.WorkMark{Kind: bstore.WorkCheck, Decisions: decisionIDs(decisions)})
		marked++
	}
	return marked
}

// reportMarked logs the streams a recheck marked and wakes the reconciler.
func (o *convergenceOrchestrator) reportMarked(ctx context.Context, marked int, scope, id, cause string) {
	if marked == 0 {
		return
	}
	slog.InfoContext(ctx, "convergence: a voice or decision change marked streams for a recheck",
		scope, id, "streams", marked, "cause", cause)
	o.nudge()
}
