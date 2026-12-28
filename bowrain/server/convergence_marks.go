package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A change that needs machine work marks the needs-work set (markWork). The
// reconciler takes a stream with marks no derive has read, when its project
// converges on push (convergence_reconciler.go). Each derive of a view reads
// the stream's marks, and a view that ends clears the work it found current
// (convergence_scope.go); a mark made after its last derive makes the stream
// a candidate again.

// markWork marks the needs-work set of the project's stream. A failure is
// logged: the change still opens or joins a view where it asks for one.
func (o *convergenceOrchestrator) markWork(ctx context.Context, projectID, stream string, marks ...bstore.WorkMark) {
	store := o.server.ConvergenceRunStore
	if store == nil {
		return
	}
	if err := store.MarkWork(ctx, projectID, stream, marks); err != nil {
		slog.WarnContext(ctx, "convergence: marking work failed", "project", projectID, "stream", stream, "error", err)
	}
}

// pushWork is the work a push event marks: each item it changed in every
// language, or every item without a list, which is a sync of a repository that
// changed nothing. The files a sync leaves out of the reading for names and
// terms (jobs.DataFilesLeftOut) are translated, so each is marked too.
func pushWork(data map[string]string) []bstore.WorkMark {
	var marks []bstore.WorkMark
	mark := func(item string) {
		if item = strings.TrimSpace(item); item != "" {
			marks = append(marks, bstore.WorkMark{Item: item, Kind: bstore.WorkDraft, Source: true})
		}
	}
	for item := range strings.SplitSeq(data["items"], ",") {
		mark(item)
	}
	if left := data[jobs.DataFilesLeftOut]; left != "" {
		var items []string
		if err := json.Unmarshal([]byte(left), &items); err != nil {
			slog.Warn("convergence: the files a sync left out cannot be read, so the whole stream is marked", "error", err)
			return []bstore.WorkMark{{Kind: bstore.WorkDraft, Source: true}}
		}
		for _, item := range items {
			mark(item)
		}
	}
	if len(marks) == 0 {
		return []bstore.WorkMark{{Kind: bstore.WorkDraft, Source: true}}
	}
	return marks
}

// The triggers of a run started for content that arrived without a push
// (contentArrived). The wire values are fixed: they are persisted on run rows,
// and the page of a run has a label for each.
const (
	triggerUpload = "upload"
	triggerFetch  = "fetch"
)

// contentArrived follows content that reached a stream without a push: a file
// a person uploaded, or what a fetch stored. changed names the items whose
// texts are not the ones the stream held (store.Replaced). Like a push
// (startOnPushRun) it marks each for drafting in every language and starts a
// run when the project converges on push. A manual project's next run reads the
// marks. A run that does not start is logged, and the reconciler takes the
// marked stream.
//
// A mark for a changed source starts the item's draft attempts again and frees
// work that waits for a person (MarkWork), so an item that arrived unchanged
// is never marked, and an arrival that changed nothing starts no run.
func (s *Server) contentArrived(ctx context.Context, trigger, workspaceID, projectID, stream string, changed []string) {
	// The content is stored, so what follows from it outlives the request.
	ctx = context.WithoutCancel(ctx)
	s.shipInputsChanged(ctx, workspaceID, projectID, stream)
	if s.convergence == nil || len(changed) == 0 {
		return
	}
	marks := make([]bstore.WorkMark, 0, len(changed))
	for _, item := range changed {
		marks = append(marks, bstore.WorkMark{Item: item, Kind: bstore.WorkDraft, Source: true})
	}
	s.convergence.markWork(ctx, projectID, stream, marks...)
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err == nil && s.convergesOnPush(ctx, proj, stream) {
		_, _, err = s.convergence.StartRun(ctx, projectID, stream, trigger, nil)
	}
	if err != nil {
		slog.WarnContext(ctx, "convergence: no run was started for new content",
			"project", projectID, "stream", stream, "trigger", trigger, "error", err)
	}
}

// convergeAddedLanguagesClaim is the claim a recipe change's language marks
// are made under, once per event. It is apart from convergeOnPushGroup's
// claim, which the voice recheck of the same event takes.
const convergeAddedLanguagesClaim = convergeOnPushGroup + ".languages"

// markAddedLanguages marks every item of each of the project's streams in
// each target language a recipe change added, whatever the project's
// policy. A row that names every item makes the stream's next view derive
// the whole stream, so the new language is drafted there; an on-push
// project's reconciler takes the stream at once, and a manual project's next
// run reads the marks. A proposed change adds no language until it is
// accepted, so it marks nothing.
func (s *Server) markAddedLanguages(ev platev.Event) error {
	if ev.ProjectID == "" || s.convergence == nil || s.ContentStore == nil || s.ConvergenceRunStore == nil {
		return nil
	}
	rc := platev.ParseRecipeChange(ev.Data)
	if rc.Source == recipeChangeSourceProposal || rc.Targets == nil {
		return nil
	}
	added := rc.Targets.Added()
	if len(added) == 0 {
		return nil
	}
	return s.actOnce(convergeAddedLanguagesClaim, ev, func() error {
		// Event-bus callback: the marks outlive the request that changed
		// the targets.
		ctx := context.Background()
		streams, err := s.ContentStore.ListStreams(ctx, ev.ProjectID, false)
		if err != nil {
			return event.ClassError("list_streams", err)
		}
		names := []string{runStream("")}
		for _, st := range streams {
			if name := runStream(st.Name); !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		marks := make([]bstore.WorkMark, 0, len(added))
		for _, l := range added {
			marks = append(marks, bstore.WorkMark{Locale: l, Kind: bstore.WorkDraft})
		}
		for _, name := range names {
			s.convergence.markWork(ctx, ev.ProjectID, name, marks...)
		}
		slog.InfoContext(ctx, "convergence: added target languages marked for drafting",
			"project", ev.ProjectID, "languages", strings.Join(added, ","), "streams", len(names))
		s.convergence.nudge()
		return nil
	})
}
