package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/connector"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/primpact"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// The pull request impact report (#4331, step 1).
//
// A pull request on a repository a project is bound to gets one `Bowrain`
// check per head commit and, depending on the connection's comment setting,
// one comment that every push edits. Both say what the pull request means for
// the project's content: blocks added, changed and removed per collection, the
// texts it writes with a link to each, and per target language the blocks to
// translate and how many content memory covers. The server reads the changed
// files through the GitHub App, at the head commit, with the readers a forge
// ingest uses, and diffs them against the blocks the base branch's stream holds.
// Nothing in this path calls an AI provider, starts a run or writes content: a
// pull request from a fork gets exactly what the App can read, and nothing more.

const (
	// prImpactDebounce is how long a report waits for a newer push before it
	// runs, so a burst of pushes produces one report, for the last head.
	prImpactDebounce = 8 * time.Second
	// prImpactTimeout bounds one report.
	prImpactTimeout = 5 * time.Minute
	// prImpactMaxFiles bounds the changed files a report lists.
	prImpactMaxFiles = 1000
	// prImpactMaxReads bounds the files a report reads through the App.
	prImpactMaxReads = 200
	// prImpactMaxFolders bounds the folders of the base branch a report lists to
	// check the rules of removed files.
	prImpactMaxFolders = 100
)

// prImpactRunner debounces reports per pull request in this process. A push
// that arrives while a report waits replaces it; the database row
// (PRImpactHeads) then stops a report another instance started for an older
// head.
type prImpactRunner struct {
	mu       sync.Mutex
	debounce time.Duration // zero means prImpactDebounce
	pending  map[string]*time.Timer
	latest   map[string]string // pull request key → latest head seen here
	wg       sync.WaitGroup

	checksDenied sync.Map // installation id → struct{}: logged once
}

func prKey(repo string, number int) string {
	return strings.ToLower(repo) + "#" + strconv.Itoa(number)
}

func (r *prImpactRunner) delay() time.Duration {
	if r.debounce != 0 {
		return r.debounce
	}
	return prImpactDebounce
}

// schedule runs fn after the debounce delay, replacing a report still waiting
// for the same pull request.
func (r *prImpactRunner) schedule(key, sha string, fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]*time.Timer{}
		r.latest = map[string]string{}
	}
	r.latest[key] = sha
	if t, ok := r.pending[key]; ok && t.Stop() {
		r.wg.Done()
	}
	r.wg.Add(1)
	var t *time.Timer
	t = time.AfterFunc(r.delay(), func() {
		defer r.wg.Done()
		r.mu.Lock()
		if r.pending[key] == t {
			delete(r.pending, key)
		}
		r.mu.Unlock()
		fn()
	})
	r.pending[key] = t
}

// cancel drops a waiting report and forgets the pull request.
func (r *prImpactRunner) cancel(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.pending[key]; ok {
		if t.Stop() {
			r.wg.Done()
		}
		delete(r.pending, key)
	}
	delete(r.latest, key)
}

// latestHead is the latest head this process has seen for a pull request.
func (r *prImpactRunner) latestHead(key string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latest[key]
}

// wait blocks until every scheduled report has ended. Tests use it.
func (r *prImpactRunner) wait() { r.wg.Wait() }

// handlePullRequestEvent acknowledges a pull_request delivery and schedules
// its report. It answers 202 whatever happens next: the report runs off the
// request, and a failure in it never fails the webhook.
func (s *Server) handlePullRequestEvent(c *echo.Context, body []byte) error {
	ctx := c.Request().Context()
	delivery := c.Request().Header.Get("X-GitHub-Delivery")
	ack := func(reason string, args ...any) error {
		slog.InfoContext(ctx, "github app webhook: pull request acknowledged without a report",
			append([]any{"reason", reason, "delivery", delivery}, args...)...)
		return c.NoContent(http.StatusAccepted)
	}

	ev, ok := forge.ParsePullRequestEvent(body)
	if !ok {
		return ack("payload is not a pull request")
	}
	cfg, ok := s.forgeConfigByRepo(ctx, ev.RepoPath)
	if !ok {
		return ack("no forge connector tracks this repository", "repo", ev.RepoPath)
	}
	key := prKey(ev.RepoPath, ev.Number)
	baseBranch := cfg.Config["branch"]
	if baseBranch == "" {
		baseBranch = "main"
	}

	// An overlay belongs to its pull request whatever branch the pull
	// request targets, so the overlay's side of every event runs before the
	// base branch is looked at: a pull request re-targeted away from the
	// tracked branch is still closed, labelled and tracked.
	switch ev.Action {
	case "closed":
		s.prImpact.cancel(key)
		// Only a merge into the tracked branch, through an installation of
		// the connector's workspace, carries the overlay's review onto main.
		// A merge into any other branch put nothing on main. The overlay is
		// closed either way.
		promote := ev.Merged && ev.BaseRef == baseBranch && s.ownsInstallation(ctx, cfg, ev)
		s.closeOverlaysOf(ctx, cfg, pullRequestOrigin(ev), promote)
		if s.PRImpactHeads != nil {
			if err := s.PRImpactHeads.Forget(ctx, ev.RepoPath, ev.Number); err != nil {
				slog.WarnContext(ctx, "pull request impact: forgetting a closed pull request failed",
					"repo", ev.RepoPath, "pr", ev.Number, "error", err)
			}
		}
		return c.NoContent(http.StatusAccepted)
	case "labeled", "unlabeled":
		return s.handleDraftLabel(c, cfg, ev)
	default:
		s.trackPullRequestHead(ctx, cfg, ev)
	}

	if ev.BaseRef != baseBranch {
		return ack("pull request does not target the tracked branch",
			"repo", ev.RepoPath, "base", ev.BaseRef, "tracked_branch", baseBranch)
	}
	switch ev.Action {
	case "opened", "synchronize", "reopened":
	default:
		return ack("pull request action is not reported on", "action", ev.Action)
	}

	if ev.InstallationID == 0 {
		return ack("payload carries no installation", "repo", ev.RepoPath)
	}
	if s.ForgeInstallationStore != nil {
		owned, err := s.ForgeInstallationStore.OwnedBy(ctx, ev.InstallationID, cfg.WorkspaceID)
		if err != nil || !owned {
			return ack("the installation does not belong to the connector's workspace",
				"repo", ev.RepoPath, "installation", ev.InstallationID, "connector", cfg.ID)
		}
	}

	slog.InfoContext(ctx, "pull request impact: scheduled",
		"repo", ev.RepoPath, "pr", ev.Number, "head", ev.HeadSHA, "fork", ev.Fork(), "connector", cfg.ID)
	s.prImpact.schedule(key, ev.HeadSHA, func() { s.runPRImpact(cfg, ev) })
	return c.NoContent(http.StatusAccepted)
}

// prSuperseded reports whether a newer push, or the pull request closing, has
// replaced the head a report runs for.
func (s *Server) prSuperseded(ctx context.Context, ev forge.PullRequestEvent) bool {
	if s.prImpact.latestHead(prKey(ev.RepoPath, ev.Number)) != ev.HeadSHA {
		return true
	}
	if s.PRImpactHeads == nil {
		return false
	}
	latest, err := s.PRImpactHeads.Latest(ctx, ev.RepoPath, ev.Number)
	if err != nil {
		return false // the in-process view stands when the row cannot be read
	}
	return latest != ev.HeadSHA
}

// runPRImpact runs one report: the check in progress, the report, the check
// completed, then the comment.
func (s *Server) runPRImpact(cfg bstore.ConnectorConfig, ev forge.PullRequestEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), prImpactTimeout)
	defer cancel()
	log := slog.With("repo", ev.RepoPath, "pr", ev.Number, "head", ev.HeadSHA, "connector", cfg.ID)
	if s.GitHubApp == nil || s.prSuperseded(ctx, ev) {
		return
	}
	app := s.GitHubApp
	proj, ok := s.prImpactProject(ctx, cfg)
	if !ok {
		return
	}
	projectURL := s.prProjectURL(ctx, proj)

	checkID := s.startPRCheck(ctx, ev, projectURL)
	complete := func(conclusion string, out forge.CheckRunOutput) {
		if checkID == 0 {
			return
		}
		if err := app.UpdateCheckRun(ctx, ev.InstallationID, ev.RepoPath, checkID, forge.CheckRun{
			Status:      "completed",
			Conclusion:  conclusion,
			CompletedAt: time.Now().UTC().Format(time.RFC3339),
			Output:      &out,
		}); err != nil {
			log.Warn("pull request impact: completing the check failed", "error", err)
		}
	}

	rep, err := s.buildPRImpact(ctx, cfg, proj, ev, projectURL)
	if s.prSuperseded(ctx, ev) {
		complete("neutral", forge.CheckRunOutput{
			Title:   "Superseded",
			Summary: "A newer push, or the pull request closing, replaced this commit before the report finished.",
		})
		return
	}
	if stopped, ok := errors.AsType[*connector.RedactedSourceError](err); ok {
		log.Info("pull request impact: no report for a project with redaction rules", "error", err)
		complete("neutral", redactedPROutput(stopped))
		return
	}
	if err != nil {
		log.Warn("pull request impact: the report failed", "error", err)
		complete("neutral", forge.CheckRunOutput{
			Title:   "Content impact not available",
			Summary: "Bowrain could not read this pull request. The next push tries again.",
		})
		return
	}
	complete(rep.Conclusion(), rep.CheckOutput())
	s.updatePRComment(ctx, cfg, ev, rep)
	log.Info("pull request impact: reported", "conclusion", rep.Conclusion(), "check", checkID != 0)
}

// redactedPROutput is the check of a pull request the server did not read
// because of its redaction rules. Everybody who can read the pull request reads
// it, so it quotes nothing of a kapi.yaml that does not parse.
func redactedPROutput(stopped *connector.RedactedSourceError) forge.CheckRunOutput {
	manifest := primpact.Escape(stopped.Manifest)
	why := manifest + " has redaction rules, and Bowrain does not read the content of a project that has them."
	if stopped.Unread != nil {
		why = "Bowrain cannot read the redaction setting in " + manifest + ", so it did not read the content of this pull request."
	}
	return forge.CheckRunOutput{Title: "Content impact not available", Summary: why}
}

// startPRCheck creates the in-progress check and returns its id, or 0 when
// the installation may not write checks. A 403 is logged once per
// installation; the comment then carries the report alone.
func (s *Server) startPRCheck(ctx context.Context, ev forge.PullRequestEvent, projectURL string) int64 {
	id, err := s.GitHubApp.CreateCheckRun(ctx, ev.InstallationID, ev.RepoPath, forge.CheckRun{
		Name:       primpact.CheckName,
		HeadSHA:    ev.HeadSHA,
		Status:     "in_progress",
		DetailsURL: projectURL,
		ExternalID: "pr-impact:" + strconv.Itoa(ev.Number),
	})
	if err == nil {
		return id
	}
	if forge.IsForbidden(err) {
		if _, seen := s.prImpact.checksDenied.LoadOrStore(ev.InstallationID, struct{}{}); !seen {
			slog.WarnContext(ctx, "pull request impact: the GitHub App installation may not write checks; grant it Checks: write. The report goes to the comment only",
				"installation", ev.InstallationID, "repo", ev.RepoPath)
		}
		return 0
	}
	slog.WarnContext(ctx, "pull request impact: creating the check failed",
		"repo", ev.RepoPath, "pr", ev.Number, "error", err)
	return 0
}

// updatePRComment keeps the one report comment in step with the comment
// setting. Under the default setting a comment that exists when the report
// turns green is edited to a one-line note rather than deleted, so the
// conversation keeps its place.
//
// The comment edited is the one this server created, by the id recorded when
// it was written. When no id is recorded (the row was lost, or the pull
// request was closed and reopened) the comment is looked up by its marker
// among the App's own comments only. A comment someone else wrote is never
// edited, whatever it carries.
func (s *Server) updatePRComment(ctx context.Context, cfg bstore.ConnectorConfig, ev forge.PullRequestEvent, rep primpact.Report) {
	mode := primpact.ParseCommentMode(cfg.Config[primpact.ConfigKey])
	if mode == primpact.CommentNever {
		return
	}
	existing, found, err := s.ownPRComment(ctx, ev)
	if err != nil {
		slog.WarnContext(ctx, "pull request impact: reading the comments failed",
			"repo", ev.RepoPath, "pr", ev.Number, "error", err)
		return
	}
	var body string
	switch {
	case mode == primpact.CommentAlways || rep.Flagged():
		body = rep.Comment()
	case found:
		body = primpact.GreenComment(ev.HeadSHA)
	default:
		return
	}
	app := s.GitHubApp
	if found {
		if existing.Body != body {
			err = app.UpdateIssueComment(ctx, ev.InstallationID, ev.RepoPath, existing.ID, body)
		}
	} else {
		existing.ID, err = app.CreateIssueComment(ctx, ev.InstallationID, ev.RepoPath, ev.Number, body)
	}
	if err != nil {
		slog.WarnContext(ctx, "pull request impact: writing the comment failed",
			"repo", ev.RepoPath, "pr", ev.Number, "forbidden", forge.IsForbidden(err), "error", err)
		return
	}
	if s.PRImpactHeads != nil && existing.ID != 0 {
		if err := s.PRImpactHeads.SetComment(ctx, ev.RepoPath, ev.Number, existing.ID); err != nil {
			slog.WarnContext(ctx, "pull request impact: recording the comment failed",
				"repo", ev.RepoPath, "pr", ev.Number, "error", err)
		}
	}
}

// ownPRComment finds the report comment this server wrote on a pull request:
// first by the recorded id, then by the marker among the App's own comments.
func (s *Server) ownPRComment(ctx context.Context, ev forge.PullRequestEvent) (forge.IssueComment, bool, error) {
	app := s.GitHubApp
	if s.PRImpactHeads != nil {
		id, err := s.PRImpactHeads.Comment(ctx, ev.RepoPath, ev.Number)
		if err == nil && id != 0 {
			c, err := app.GetIssueComment(ctx, ev.InstallationID, ev.RepoPath, id)
			switch {
			case err == nil && app.WrittenBy(c):
				return c, true, nil
			case err != nil && !forge.IsNotFound(err):
				return forge.IssueComment{}, false, err
			}
			// Deleted on GitHub, or no longer ours: look again below.
		}
	}
	return app.FindIssueComment(ctx, ev.InstallationID, ev.RepoPath, ev.Number, primpact.Marker)
}

// prImpactProject reads the connector's project and confirms it belongs to
// the connector's workspace. A connector row naming another workspace's
// project gets no report at all: no check, no comment, no read of the
// project's content.
func (s *Server) prImpactProject(ctx context.Context, cfg bstore.ConnectorConfig) (*platstore.Project, bool) {
	projectID := cfg.Config["project_id"]
	if projectID == "" || s.ContentStore == nil {
		slog.WarnContext(ctx, "pull request impact: the connector names no project", "connector", cfg.ID)
		return nil, false
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "pull request impact: reading the connector's project failed",
			"connector", cfg.ID, "project", projectID, "error", err)
		return nil, false
	}
	if proj.WorkspaceID != cfg.WorkspaceID {
		slog.ErrorContext(ctx, "pull request impact: refused, the connector names a project in another workspace",
			"connector", cfg.ID, "connector_workspace", cfg.WorkspaceID,
			"project", projectID, "project_workspace", proj.WorkspaceID)
		return nil, false
	}
	return proj, true
}

// prProjectURL links the project's default stream in the web app, or "" when
// this deployment does not know its own origin.
func (s *Server) prProjectURL(ctx context.Context, proj *platstore.Project) string {
	return s.absoluteAppURL(applink.Project(s.workspaceSlugOf(ctx, proj.WorkspaceID), proj.ID, proj.DefaultStream))
}

func (s *Server) workspaceSlugOf(ctx context.Context, workspaceID string) string {
	if workspaceID == "" || s.AuthStore == nil {
		return ""
	}
	ws, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if err != nil || ws == nil {
		return ""
	}
	return ws.Slug
}

// buildPRImpact reads the pull request's changed files and diffs each against
// the base stream. Reads are bounded to the changed files: the stream is read
// one item at a time, never whole.
func (s *Server) buildPRImpact(ctx context.Context, cfg bstore.ConnectorConfig, proj *platstore.Project, ev forge.PullRequestEvent, projectURL string) (primpact.Report, error) {
	rep := primpact.Report{HeadSHA: ev.HeadSHA, ProjectURL: projectURL, ProjectName: proj.Name}
	projectID := proj.ID

	files, truncated, err := s.GitHubApp.PullRequestFiles(ctx, ev.InstallationID, ev.RepoPath, ev.Number, prImpactMaxFiles)
	if err != nil {
		return rep, fmt.Errorf("list changed files: %w", err)
	}
	rep.Truncated = truncated

	items, err := s.ContentStore.ListItems(ctx, projectID, "main")
	if err != nil {
		return rep, fmt.Errorf("list items: %w", err)
	}
	byName := make(map[string]*platstore.Item, len(items))
	generatedFrom := map[string]bool{} // a source file the project builds items from
	dirCollections := map[string]map[string]bool{}
	for _, it := range items {
		byName[it.Name] = it
		if src := it.Properties[platstore.ItemPropSourcePath]; src != "" && src != it.Name {
			generatedFrom[src] = true
		}
		dir := path.Dir(it.Name)
		if dirCollections[dir] == nil {
			dirCollections[dir] = map[string]bool{}
		}
		dirCollections[dir][it.CollectionID] = true
	}

	patterns := forge.DefaultContentPatterns()
	if p := strings.TrimSpace(cfg.Config["patterns"]); p != "" {
		patterns = strings.Split(p, ",")
	}
	targets := map[string]bool{}
	for _, l := range proj.TargetLanguages {
		targets[strings.ToLower(string(l))] = true
		targets[strings.ToLower(strings.ReplaceAll(string(l), "-", "_"))] = true
	}

	names := map[string]string{}
	collectionName := func(id string) string {
		if id == "" {
			return ""
		}
		if n, ok := names[id]; ok {
			return n
		}
		n := id
		if c, err := s.ContentStore.GetCollection(ctx, projectID, id); err == nil && c != nil && c.Name != "" {
			n = c.Name
		}
		names[id] = n
		return n
	}

	redaction := s.newPRRedaction(ev, files, truncated)
	rows := map[string]*primpact.CollectionImpact{}
	slug := s.workspaceSlugOf(ctx, proj.WorkspaceID)
	open := func(at passage.Address) string {
		return s.absoluteAppURL(applink.Passage(slug, projectID, passage.MainStream, at))
	}
	var toTranslate []*model.Block
	var heldAt []string // the document the project holds each of them in, or ""
	reads := 0
	for _, f := range files {
		p := f.Filename
		baseName := p
		if f.PreviousFilename != "" {
			baseName = f.PreviousFilename
		}
		item := byName[baseName]
		if item == nil {
			item = byName[p]
		}

		var collectionID string
		switch {
		case item != nil:
			collectionID = item.CollectionID
		case generatedFrom[p]:
			rep.NotRead = append(rep.NotRead, primpact.NotRead{Path: p,
				Reason: "the project builds content from this file, which needs the project's own build"})
			continue
		default:
			// A file the stream does not hold is new content only when it is
			// a content file beside content the project already holds.
			if f.Status == "removed" || !forge.MatchesContentPatterns(patterns, p) || looksLikeTargetFile(p, targets) {
				continue
			}
			ids := dirCollections[path.Dir(p)]
			if len(ids) == 0 {
				continue
			}
			if len(ids) == 1 {
				for id := range ids {
					collectionID = id
				}
			}
		}

		var base []*model.Block
		held := map[*model.Block]passage.Address{}
		doc, docURL := "", ""
		if item != nil {
			doc, docURL = item.Name, open(passage.At(item.Name, "", model.EditionKey{}))
			sbs, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: "main", ItemName: item.Name})
			if err != nil {
				return rep, fmt.Errorf("read blocks of %s: %w", item.Name, err)
			}
			for _, sb := range sbs {
				if sb != nil && sb.Block != nil {
					base = append(base, sb.Block)
					held[sb.Block] = passage.At(item.Name, cmp.Or(sb.SourceID, sb.Block.ID), model.EditionKey{})
				}
			}
		}
		var head []*model.Block
		if f.Status != "removed" {
			if f.Status == "added" {
				why, err := redaction.checkRemoved(ctx)
				if err != nil {
					return rep, err
				}
				if why != "" {
					rep.NotRead = append(rep.NotRead, primpact.NotRead{Path: p, Reason: why})
					continue
				}
			}
			if reads >= prImpactMaxReads {
				rep.Truncated = true
				continue
			}
			reads++
			at, err := redaction.head.Find(ctx, p)
			if errors.Is(err, forge.ErrLink) || err == nil && at.Path != p {
				rep.NotRead = append(rep.NotRead, primpact.NotRead{Path: p, Reason: "it is a link"})
				continue
			}
			if err != nil {
				return rep, err
			}
			if err := redaction.check(ctx, f); err != nil {
				return rep, err
			}
			raw, err := redaction.head.Read(ctx, at)
			if err != nil {
				rep.NotRead = append(rep.NotRead, primpact.NotRead{Path: p, Reason: "the GitHub App could not read it"})
				continue
			}
			head, err = s.readPRFile(ctx, p, raw)
			if err != nil {
				rep.NotRead = append(rep.NotRead, primpact.NotRead{Path: p, Reason: "the server has no reader for it"})
				continue
			}
		}

		d := primpact.Diff(base, head)
		name := collectionName(collectionID)
		row := rows[name]
		if row == nil {
			row = &primpact.CollectionImpact{Name: name}
			rows[name] = row
		}
		row.Add(d)
		for _, w := range d.Written {
			text := primpact.Text{Text: model.RunsDisplayText(w.Head.SourceRuns()), New: w.Base == nil, Path: p, FileURL: docURL}
			if w.Base != nil {
				text.URL = open(held[w.Base])
			}
			rep.Texts = append(rep.Texts, text)
			toTranslate, heldAt = append(toTranslate, w.Head), append(heldAt, doc)
		}
	}
	for _, row := range rows {
		rep.Collections = append(rep.Collections, *row)
	}

	// Content memory belongs to the workspace and holds the texts of its other
	// projects too. The report on a pull request from a fork in a public repository
	// leaves out what it covers, and nothing is looked up.
	rep.MemoryLeftOut = ev.Fork() && !ev.Private
	switch {
	case len(toTranslate) == 0:
	case rep.MemoryLeftOut:
		for _, loc := range proj.TargetLanguages {
			rep.Languages = append(rep.Languages, primpact.LanguageImpact{Locale: string(loc), NeedsWork: len(toTranslate)})
		}
	default:
		tm, tb := s.prImpactMemory(ctx, cfg, proj)
		for _, loc := range proj.TargetLanguages {
			covered, err := jobs.MemoryCoverage(ctx, tm, tb, proj, toTranslate, loc)
			if err != nil {
				slog.WarnContext(ctx, "pull request impact: content memory lookup failed; reporting no coverage",
					"project", projectID, "locale", string(loc), "error", err)
				covered = make([]bool, len(toTranslate))
			}
			row := primpact.LanguageImpact{Locale: string(loc), NeedsWork: len(toTranslate)}
			for i, is := range covered {
				if is {
					row.Covered++
				} else {
					rep.Texts[i].Languages = append(rep.Texts[i].Languages, string(loc))
				}
			}
			rep.Languages = append(rep.Languages, row)
		}
	}
	// Whoever reads the pull request reads the report. The project's rules are not
	// in the repository, so a public one does not show which words they rule out.
	if ev.Private {
		if err := s.markAvoidedWords(ctx, slug, proj, heldAt, toTranslate, rep.Texts); err != nil {
			slog.WarnContext(ctx, "pull request impact: the terms cannot be read; no word is marked",
				"project", projectID, "error", err)
			rep.TermsNotRead = true
		}
	}
	return rep, nil
}

// prRedaction checks the redaction rules of the files a report reads. The rules
// of the base branch apply until the merge, and those of the head apply after it.
type prRedaction struct {
	head, base *forge.RepoFiles
	files      []forge.PullRequestFile // the changed files, not all of them when cut is set
	cut        bool
	checked    map[prManifest]bool // the manifests looked at
	removedOK  bool                // the removed files are checked
}

type prManifest struct {
	in *forge.RepoFiles
	at string
}

func (s *Server) newPRRedaction(ev forge.PullRequestEvent, files []forge.PullRequestFile, cut bool) *prRedaction {
	return &prRedaction{
		files:   files,
		cut:     cut,
		head:    s.GitHubApp.Files(ev.InstallationID, ev.RepoPath, ev.HeadSHA),
		base:    s.GitHubApp.Files(ev.InstallationID, ev.RepoPath, ev.BaseRef),
		checked: map[prManifest]bool{},
	}
}

// check returns a *connector.RedactedSourceError when a kapi.yaml that applies
// to a changed file has redaction rules: at the head for the path of the file,
// and on the base branch for that path and the one the file had there.
func (r *prRedaction) check(ctx context.Context, f forge.PullRequestFile) error {
	if err := r.checkAbove(ctx, r.head, f.Filename); err != nil {
		return err
	}
	return r.checkAbove(ctx, r.base, f.Filename, f.PreviousFilename)
}

// checkRemoved checks the rules of the base branch for every file the pull
// request removes, and runs before an added file is read. GitHub lists a file
// that moved as removed and added, with nothing that connects the two, when its
// text changed a lot. It returns the reason not to read an added file when the
// removed files cannot all be checked.
func (r *prRedaction) checkRemoved(ctx context.Context) (notRead string, err error) {
	if r.removedOK {
		return "", nil
	}
	if r.cut {
		return fmt.Sprintf("the pull request changes more than %d files, so no added file is read", prImpactMaxFiles), nil
	}
	var removed []string
	folders := map[string]bool{}
	for _, f := range r.files {
		if f.Status != "removed" {
			continue
		}
		removed = append(removed, f.Filename)
		for dir := path.Dir(f.Filename); dir != "." && !folders[dir]; dir = path.Dir(dir) {
			folders[dir] = true
		}
	}
	if len(folders) > prImpactMaxFolders {
		return fmt.Sprintf("the pull request removes files from more than %d folders, so no added file is read", prImpactMaxFolders), nil
	}
	if err := r.checkAbove(ctx, r.base, removed...); err != nil {
		return "", err
	}
	r.removedOK = true
	return "", nil
}

// checkAbove checks each kapi.yaml above the paths, and above the places their
// links lead to, as a sync of the repository does. It does not use the list of
// changed files, which is not complete for a large pull request.
func (r *prRedaction) checkAbove(ctx context.Context, in *forge.RepoFiles, paths ...string) error {
	var places []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		places = append(places, p)
		at, err := in.Find(ctx, p)
		if err != nil && !errors.Is(err, forge.ErrLink) {
			return err
		}
		if err == nil {
			places = append(places, at.Path)
		}
	}
	for _, manifest := range connector.ManifestsOf(places) {
		key := prManifest{in: in, at: manifest}
		if r.checked[key] {
			continue
		}
		at, err := in.Find(ctx, manifest)
		if errors.Is(err, forge.ErrLink) {
			return &connector.RedactedSourceError{Manifest: manifest, Unread: err}
		}
		if err != nil {
			return err
		}
		if at.Exists() {
			content, err := in.Read(ctx, at)
			if err != nil {
				return fmt.Errorf("read %s: %w", manifest, err)
			}
			if err := connector.CheckManifest(manifest, content); err != nil {
				return err
			}
		}
		r.checked[key] = true
	}
	return nil
}

// markAvoidedWords names, for the texts the report shows, the words in each that
// a term rule in force in its document says not to use. A file the project does
// not hold is judged by the rules of the whole project.
func (s *Server) markAvoidedWords(ctx context.Context, slug string, proj *platstore.Project, docs []string, blocks []*model.Block, texts []primpact.Text) error {
	if slug == "" {
		return errors.New("the workspace cannot be read")
	}
	at := map[string]jobs.PointChecks{}
	for i, b := range blocks[:min(len(blocks), primpact.TextsShown)] {
		checks, known := at[docs[i]]
		if !known {
			var err error
			if checks, err = s.checksAtPoint(ctx, proj.ID, passage.MainStream, docs[i], proj.WorkspaceID, slug, proj.DefaultSourceLanguage); err != nil {
				return err
			}
			at[docs[i]] = checks
		}
		found, err := jobs.WordFindings(ctx, b, checks)
		if err != nil {
			return err
		}
		for _, f := range found {
			if f.Fails && !f.Suggested && !slices.Contains(texts[i].Avoided, f.OriginalText) {
				texts[i].Avoided = append(texts[i].Avoided, f.OriginalText)
			}
		}
	}
	return nil
}

// prImpactMemory resolves the workspace's content memory and the project's
// terms, either of which may be absent.
func (s *Server) prImpactMemory(ctx context.Context, cfg bstore.ConnectorConfig, proj *platstore.Project) (memory.Store, terms.Terminology) {
	if s.wsStores == nil {
		return nil, nil
	}
	var tm memory.Store
	var tb terms.Terminology
	if m, err := s.wsStores.memoryOf(ctx, cfg.WorkspaceID); err == nil {
		tm = m
	}
	if t, err := s.projectTermsByID(ctx, cfg.WorkspaceID, proj.ID); err == nil && t != nil {
		tb = t
	}
	return tm, tb
}

// readPRFile extracts a file's blocks with the reader a forge ingest uses:
// the file connector over a scratch directory holding the one file.
func (s *Server) readPRFile(ctx context.Context, rel string, raw []byte) ([]*model.Block, error) {
	dir, err := os.MkdirTemp("", "bowrain-pr-impact-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	clean := path.Clean("/" + rel)[1:]
	if clean == "" || clean != rel {
		return nil, fmt.Errorf("unsafe path %q", rel)
	}
	abs := filepath.Join(dir, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(abs, raw, 0o600); err != nil {
		return nil, err
	}
	fc, err := connector.NewFileConnector(s.FormatRegistry, map[string]string{"path": dir})
	if err != nil {
		return nil, err
	}
	items, err := fc.Fetch(ctx, platconn.FetchOptions{Paths: []string{clean}})
	if err != nil {
		return nil, err
	}
	var blocks []*model.Block
	for _, it := range items {
		blocks = append(blocks, it.Blocks...)
	}
	return blocks, nil
}

// looksLikeTargetFile reports whether a path names one of the project's
// target languages as a file name or directory, such as locales/fr.json or
// docs/fr/intro.md. Such a file holds translations, not source.
func looksLikeTargetFile(p string, targets map[string]bool) bool {
	for seg := range strings.SplitSeq(strings.ToLower(p), "/") {
		stem := strings.TrimSuffix(seg, path.Ext(seg))
		if targets[seg] || targets[stem] {
			return true
		}
	}
	return false
}

// prCommentRequest is the body of PUT /:ws/connectors/:id/pull-request-comment.
type prCommentRequest struct {
	Mode string `json:"mode"`
}

// HandleSetPRComment stores when a repository connection's pull request
// report comments: always, not_green (the default) or never. It is a team
// setting of the connection, kept with the connector rather than in the
// repository's recipe.
func (s *Server) HandleSetPRComment(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageConnectors); err != nil {
		return err
	}
	if s.ConnectorConfigStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "connector persistence not configured"})
	}
	var req prCommentRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if !primpact.ValidCommentMode(req.Mode) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "mode must be always, not_green or never"})
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()
	if err := s.connectorInView(c, wsID, connectorIDParam(c), "connector not found"); err != nil {
		return err
	}
	existing, err := s.ConnectorConfigStore.Get(ctx, wsID, connectorIDParam(c), bstore.WithRedactedSecrets())
	if err != nil {
		if errors.Is(err, bstore.ErrConnectorConfigNotFound) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "connector not found"})
		}
		return serverErr(c, err)
	}
	if existing.Type != "forge" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "only a repository connection has a pull request comment setting"})
	}
	// The setting governs what is posted about the connection's project, so
	// it takes the caller's rights on that project, as binding it does.
	if err := s.requireConnectorProjects(c, wsID, existing.Config["project_id"], ""); err != nil {
		return err
	}
	cfg := maps.Clone(existing.Config)
	if cfg == nil {
		cfg = map[string]string{}
	}
	cfg[primpact.ConfigKey] = req.Mode
	existing.Config = cfg
	if _, err := s.ConnectorConfigStore.Upsert(ctx, &existing); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"mode": req.Mode})
}
