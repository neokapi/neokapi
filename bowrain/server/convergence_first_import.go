package server

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// The first import from a connected repository starts no run. Its files wait in
// the needs-work set (store.FirstImportHold) until a person starts their
// translation, because a whole repository in every language can use the credits
// of a month at once. Whatever arrives later is translated as before: a sync
// that changes one of the waiting files releases that file alone.
//
// Every view leaves the waiting files out of its numbers, its checks and its
// drafts. So a changed term, a new language, a sync that changes nothing and
// the pass over the whole stream start nothing for them.

// StallFirstImport is the reason of a stream whose first import waits for a
// person. It is platform-only, like the budget reasons: the wire value is
// carried on run events and persisted on run rows and work rows.
const StallFirstImport convergence.StallReason = bstore.FirstImportHold

// errStallFirstImport has the sentence of a run that ended while files of a
// first import wait.
var errStallFirstImport = &stallError{
	reason:  StallFirstImport,
	message: "the files of the first import are not translated yet. Start their translation on the project's home page",
	hold:    true,
}

// firstImportItems returns the items of the stream that wait for a person to
// start the translation of a first import. An error ends the caller's derive or
// production, so a set that cannot be read drafts nothing.
func (o *convergenceOrchestrator) firstImportItems(ctx context.Context, projectID, stream string) (map[string]bool, error) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return nil, nil
	}
	return runs.FirstImportItems(ctx, projectID, runStream(stream))
}

// withoutItems returns the numbers of a stream less those of some items.
func withoutItems(stats *platstore.TranslationDashboardStats, basis basisRollup, items map[string]bool) (*platstore.TranslationDashboardStats, basisRollup) {
	if len(items) == 0 {
		return stats, basis
	}
	out := *stats
	out.ItemStats = slices.DeleteFunc(slices.Clone(stats.ItemStats), func(it platstore.ItemTranslationStats) bool {
		return items[it.ItemName]
	})
	out.LocaleStats = slices.Clone(stats.LocaleStats)
	of := map[string]int{}
	for i, ls := range out.LocaleStats {
		of[ls.Locale] = i
	}
	left := basisRollup{project: maps.Clone(basis.project), byColl: basis.byColl, byItem: maps.Clone(basis.byItem)}
	for _, it := range stats.ItemStats {
		if !items[it.ItemName] {
			continue
		}
		most := 0 // every language has the item's texts to translate
		for _, ls := range it.Locales {
			most = max(most, ls.TotalBlocks)
			if i, ok := of[ls.Locale]; ok {
				out.LocaleStats[i].TotalBlocks -= ls.TotalBlocks
				out.LocaleStats[i].TranslatedBlocks -= ls.TranslatedBlocks
			}
		}
		out.TranslatableBlocks -= most
		for loc, c := range basis.byItem[it.ItemName] {
			left.project[loc] = left.project[loc].less(c)
		}
		delete(left.byItem, it.ItemName)
	}
	return &out, left
}

// startByPerson starts the run a person asked for, or returns the open one. The
// files of a first import join it. In a project that converges on push, a run
// of some languages alone leaves them: the page asks about them there.
func (o *convergenceOrchestrator) startByPerson(ctx context.Context, projectID, stream, trigger string, locales []string) (*bstore.ConvergenceRun, bool, error) {
	if len(locales) == 0 || o.startsNothing(ctx, projectID) {
		run, _, err := o.releaseFirstImport(ctx, projectID, stream, trigger, locales)
		if err != nil {
			return nil, false, err
		}
		if run != nil {
			return run, true, nil
		}
	}
	return o.StartRun(ctx, projectID, stream, trigger, locales)
}

// startsNothing reports whether the project starts no run by itself.
func (o *convergenceOrchestrator) startsNothing(ctx context.Context, projectID string) bool {
	if o.server.ContentStore == nil {
		return false
	}
	proj, err := o.server.ContentStore.GetProject(ctx, projectID)
	return err == nil && proj != nil && platstore.NormalizeConvergePolicy(proj.ConvergePolicy) == platstore.ConvergePolicyManual
}

// releaseFirstImport releases the waiting files of the stream's first import
// and opens a run for them in one commit, so of two people who start them at
// once one opens a run. It returns that run, or nil when an open run takes them
// or none wait, and how many files it released.
func (o *convergenceOrchestrator) releaseFirstImport(ctx context.Context, projectID, stream, trigger string, locales []string) (*bstore.ConvergenceRun, int, error) {
	run := &bstore.ConvergenceRun{ProjectID: projectID, Stream: runStream(stream), Trigger: trigger, Locales: locales}
	n, opened, err := o.server.ConvergenceRunStore.ReleaseHeldAndOpenRun(ctx, run, StallFirstImport)
	if err != nil {
		return nil, 0, fmt.Errorf("start the translation of a first import: %w", err)
	}
	if n == 0 {
		return nil, 0, nil
	}
	o.nudge()
	slog.InfoContext(ctx, "convergence: a person started the translation of a first import",
		"project", projectID, "stream", stream, "files", n, "started", opened)
	if !opened {
		return nil, n, nil
	}
	ctx = context.WithoutCancel(ctx)
	o.trackRunStarted(ctx, run)
	o.publishStreamChanged(ctx, run)
	return run, n, nil
}

// filesNotTranslated is how many files of the connector's first import wait for
// a person, zero while the import still runs. The files a failed import stored
// wait too.
func (s *Server) filesNotTranslated(ctx context.Context, cfg bstore.ConnectorConfig) int {
	projectID := cfg.Config["project_id"]
	if s.ConvergenceRunStore == nil || projectID == "" || importing(cfg) {
		return 0
	}
	waiting, err := s.ConvergenceRunStore.FirstImports(ctx, []string{projectID})
	if err != nil {
		slog.WarnContext(ctx, "convergence: the files of a first import cannot be counted", "project", projectID, "error", err)
		return 0
	}
	n := 0
	for _, w := range waiting {
		if w.ConnectorID == cfg.ID {
			n += w.Files
		}
	}
	return n
}

// importing reports whether the connector's first import has neither completed
// nor failed.
func importing(cfg bstore.ConnectorConfig) bool {
	return cfg.ImportedAt.IsZero() && cfg.LastError == ""
}

// firstImportsOf counts the files that wait on a stream of each project, less
// the ones of an import that still runs.
func (s *Server) firstImportsOf(ctx context.Context, workspaceID string, projectIDs []string) (map[streamKey]int, error) {
	waiting, err := s.ConvergenceRunStore.FirstImports(ctx, projectIDs)
	if err != nil || len(waiting) == 0 {
		return nil, err
	}
	running := map[string]bool{}
	if s.ConnectorConfigStore != nil {
		for _, w := range waiting {
			if _, seen := running[w.ConnectorID]; seen {
				continue
			}
			// The files of a connector that is gone wait too.
			cfg, err := s.ConnectorConfigStore.Get(ctx, workspaceID, w.ConnectorID, bstore.WithRedactedSecrets())
			running[w.ConnectorID] = err == nil && importing(cfg)
		}
	}
	out := map[streamKey]int{}
	for _, w := range waiting {
		if !running[w.ConnectorID] {
			out[streamKey{w.ProjectID, w.Stream}] += w.Files
		}
	}
	return out, nil
}

// FirstImportView contains the numbers a person sees before the translation of a
// first import starts: how many of its files wait, and how many of the
// project's files are read for names and terms with it.
type FirstImportView struct {
	Files       int `json:"files"`
	FilesToRead int `json:"files_to_read"`
}

// firstImportView counts what TranslateFirstImport starts in the project.
func (s *Server) firstImportView(ctx context.Context, proj *platstore.Project) (FirstImportView, error) {
	files, err := s.firstImportsOf(ctx, proj.WorkspaceID, []string{proj.ID})
	if err != nil {
		return FirstImportView{}, err
	}
	view := FirstImportView{Files: files[streamKey{proj.ID, mainStream}]}
	if view.Files == 0 {
		return view, nil
	}
	if reason, _ := s.readingBlocked(ctx, proj); reason != "" {
		return view, nil
	}
	for _, cfg := range s.connectorsOf(ctx, proj) {
		view.FilesToRead += s.filesLeftOut(ctx, cfg)
	}
	return view, nil
}

// connectorsOf returns the connectors bound to the project.
func (s *Server) connectorsOf(ctx context.Context, proj *platstore.Project) []bstore.ConnectorConfig {
	if s.ConnectorConfigStore == nil {
		return nil
	}
	all, err := s.ConnectorConfigStore.List(ctx, proj.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing the connectors of a project failed", "project", proj.ID, "error", err)
		return nil
	}
	return slices.DeleteFunc(all, func(c bstore.ConnectorConfig) bool { return c.Config["project_id"] != proj.ID })
}

// HandleGetFirstImport returns how many files of a first import wait for a
// person.
// GET /…/projects/:id/convergence/first-import
func (s *Server) HandleGetFirstImport(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ConvergenceRunStore == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence runs not configured"})
	}
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	view, err := s.firstImportView(c.Request().Context(), proj)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, view)
}

// TranslateFirstImportResponse is what starting the translation of a first
// import did. Run is the run that takes the files, absent when none wait and no
// run is open. Files is how many of them this call started, and FilesRead how
// many files it queued for the reading for names and terms.
type TranslateFirstImportResponse struct {
	Run       *convergenceRunView `json:"run,omitempty"`
	Files     int                 `json:"files"`
	FilesRead int                 `json:"files_read"`
}

// HandleTranslateFirstImport starts the translation of the files of a first
// import, and the reading of the project's left-out files for names and terms.
// Of two people who start it at once, one opens the run and the other gets the
// same run.
// POST /…/projects/:id/convergence/first-import
func (s *Server) HandleTranslateFirstImport(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermTranslate); err != nil {
		return err
	}
	if s.convergence == nil || s.ConvergenceRunStore == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence runs not configured"})
	}
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	run, files, err := s.convergence.releaseFirstImport(ctx, proj.ID, mainStream, "manual", nil)
	if err != nil {
		return serverErr(c, err)
	}
	out, status := TranslateFirstImportResponse{Files: files}, http.StatusOK
	if run != nil {
		status = http.StatusCreated
	} else if run, err = s.ConvergenceRunStore.ActiveRun(ctx, proj.ID, mainStream); err != nil {
		return serverErr(c, err)
	}
	if run != nil {
		view := toConvergenceRunView(run)
		out.Run = &view
	}
	if files > 0 {
		out.FilesRead = s.readAllLeftOut(context.WithoutCancel(ctx), proj)
	}
	return c.JSON(status, out)
}

// readAllLeftOut queues the reading for names and terms of every file the syncs
// of the project's connectors left out, and returns how many. It queues none
// where a person could not start it (HandleReadLeftOut). Connections shows the
// files that are left then.
func (s *Server) readAllLeftOut(ctx context.Context, proj *platstore.Project) int {
	left, ok := s.ExtractionJobStore.(jobs.LeftOutExtractionStore)
	if !ok || s.ExtractionQueue == nil {
		return 0
	}
	if reason, _ := s.readingBlocked(ctx, proj); reason != "" {
		return 0
	}
	n := 0
	for _, cfg := range s.connectorsOf(ctx, proj) {
		files := s.filesLeftOut(ctx, cfg)
		if files == 0 {
			continue
		}
		queued, err := s.queueLeftOut(ctx, left, proj, cfg.ID, files)
		if err != nil {
			slog.WarnContext(ctx, "extraction jobs: the files of a first import cannot be queued for reading",
				"project", proj.ID, "connector", cfg.ID, "error", err)
		}
		n += queued
	}
	return n
}

// skipItems widens a skip of the checks by some items.
func skipItems(skip func(item string, loc model.LocaleID) bool, items map[string]bool) func(string, model.LocaleID) bool {
	return func(item string, loc model.LocaleID) bool { return items[item] || skip(item, loc) }
}
