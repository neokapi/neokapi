package server

// The Overview and the Reader on the server, in the shapes the desktop draws them
// (host/screens). The Overview counts what the stores hold and reads no block. The
// Reader reads one item's blocks and checks them at the source language, as
// the project-wide check does item by item.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/screens"
	"github.com/neokapi/neokapi/terms"
)

// readerTermsLimit caps the word rules the Reader lists for an item, as the
// desktop's Reader caps them (host.DefaultContextTermsLimit).
const readerTermsLimit = 25

// registerOverviewReaderRoutes adds the Overview and Reader routes under the project
// group /:ws. The stream is the :ref segment, as the item routes take it.
func (s *Server) registerOverviewReaderRoutes(g *echo.Group) {
	g.GET("/:id/map/:ref", s.HandleOverviewSummary)
	g.POST("/:id/map/:ref/check", s.HandleCheckProject)
	g.GET("/:id/reader/:ref", s.HandleReaderFile)
}

// HandleOverviewSummary answers GET /:ws/:id/map/:ref with the Overview of the
// project's stream (screentypes.OverviewSummaryDTO). Files are the stream's items,
// each with its translatable block count and the findings its tally holds;
// the rules are those in force at the project's own point; the suggestions
// are the ledger's, as Decide reads them. Findings is nil, and CheckedAt
// empty, until a project-wide check has recorded a tally.
func (s *Server) HandleOverviewSummary(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	out := screentypes.OverviewSummaryDTO{
		ProjectKey:      string(st.key),
		TargetLanguages: []string{},
		FileRows:        []screentypes.OverviewFileDTO{},
		Suggestions:     []screentypes.MapSuggestionDTO{},
	}
	for _, l := range st.project.TargetLanguages {
		out.TargetLanguages = append(out.TargetLanguages, string(l))
	}

	tallied := map[string]platstore.ItemCheckTally{}
	if ts, ok := platstore.ItemCheckTallies(s.ContentStore); ok {
		list, err := ts.ListItemCheckTallies(ctx, st.project.ID, st.stream)
		if err != nil {
			return serverErr(c, err)
		}
		// Only the tallies of the items the stream lists count: an item
		// deleted since the check took its findings with it.
		listed := make(map[string]bool, len(st.items))
		for _, it := range st.items {
			listed[it.ID] = true
		}
		var checkedAt time.Time
		findings, counted := 0, 0
		for _, t := range list {
			if !listed[t.ItemID] {
				continue
			}
			tallied[t.ItemID] = t
			findings += t.Findings
			counted++
			if t.CheckedAt.After(checkedAt) {
				checkedAt = t.CheckedAt
			}
		}
		if counted > 0 {
			out.Findings = &findings
			out.CheckedAt = checkedAt.UTC().Format(time.RFC3339Nano)
		}
	}

	translatable := true
	for _, it := range st.items {
		counts, err := s.ContentStore.CountBlocks(ctx, platstore.BlockQuery{
			ProjectID: st.project.ID, Stream: st.stream, ItemName: it.Name, Translatable: &translatable,
		})
		if err != nil {
			return serverErr(c, err)
		}
		path := itemSourcePath(it)
		row := screentypes.OverviewFileDTO{
			// The server knows an item by its name, which the Reader takes.
			Path:       it.Name,
			Relative:   path,
			Format:     it.Format,
			Collection: st.collectionOf[path],
			Blocks:     counts.Translatable,
			Findings:   tallied[it.ID].Findings,
		}
		if row.Blocks > 0 {
			out.ReadFiles++
		}
		out.Blocks += row.Blocks
		out.FileRows = append(out.FileRows, row)
	}
	out.Files = len(out.FileRows)
	screens.SortOverviewFiles(out.FileRows)

	if out.Rules, err = s.mapRuleCount(ctx, c, st); err != nil {
		return serverErr(c, err)
	}

	if st.key != "" {
		digest := rulesview.BuildDigest(rulesview.AllAsAsked(st.records, st.language()), st.key, time.Time{}, time.Now().UTC(), st.collectionFor(), st.waiting)
		evidence := make(map[string][]optypes.Evidence, len(st.records))
		for _, r := range st.records {
			evidence[r.ID] = r.Evidence
		}
		conflicts := make([]screentypes.DigestConflict, len(digest.Conflicts))
		for i, cf := range digest.Conflicts {
			conflicts[i] = screens.DigestConflictFrom(cf)
		}
		rows := screens.MapSuggestionRows(conflicts, screens.DigestSuggestedItems(digest.Suggested), evidence)
		out.Suggestions = rows.Rows
		out.Conflicts, out.Suggested = rows.Conflicts, rows.Suggested
		out.Awaiting = out.Conflicts + out.Suggested
	}
	return c.JSON(http.StatusOK, out)
}

// mapRuleCount counts the rules in force across the project's places, as
// `kapi explain` and the desktop's Overview count them (rulesview.RuleTally).
// Each place is the project's own point or a collection's. It adds the word
// rules of the terms, the voice's file and the ledger's established term
// rules, the notes kept there and the patterns of the voice bound there.
func (s *Server) mapRuleCount(ctx context.Context, c *echo.Context, st *decideState) (int, error) {
	now := time.Now().UTC()
	var tally rulesview.RuleTally
	// The project's own point first, then one item from each collection.
	type place struct{ item, path string }
	places := []place{{}}
	seen := map[string]bool{}
	for _, it := range st.items {
		path := itemSourcePath(it)
		if col := st.collectionOf[path]; !seen[col] {
			seen[col] = true
			places = append(places, place{item: it.Name, path: path})
		}
	}
	for _, pl := range places {
		checks, err := jobs.ResolvePointChecks(ctx, s.checkBinding(c.Param("ws")), st.project.ID, st.stream, pl.item, st.project.WorkspaceID, st.project.DefaultSourceLanguage)
		if err != nil {
			return 0, err
		}
		concepts, err := conceptsOf(ctx, checks.Terms)
		if err != nil {
			return 0, err
		}
		var held []string
		for _, cpt := range concepts {
			for _, t := range cpt.Terms {
				held = append(held, t.Text)
			}
		}
		var point map[string]string
		if pl.item != "" {
			point = st.coordinates[pl.path]
		}
		resolved := contextop.Resolve(st.records, nil, contextop.ResolveRequest{
			Project: st.key, Coordinates: point, Held: held, Space: st.places.Space, At: now,
		})
		hits, _ := rulesview.TermsInForce(concepts, "", now, 0)
		words, _ := rulesview.SayThisNotThat(hits, resolved.Binding, checks.Voice, st.partOfSpeechAt(pl.path), 1<<16)
		tally.AddWordRules(words)
		for _, r := range st.established() {
			if r.Subject.Kind != optypes.SubjectNote || r.Kind != contextop.KindObserve {
				continue
			}
			if r.Scope.Level != contextop.LevelWorkspace && !r.Scope.CoversIn(st.places.Space, point) {
				continue
			}
			tally.AddNote(r.ID)
		}
		tally.AddVoice(checks.Voice)
	}
	return tally.Len(), nil
}

// conceptsOf reads every concept of a terms store; none when no store is
// bound.
func conceptsOf(ctx context.Context, tb terms.Terminology) ([]termtypes.Concept, error) {
	if tb == nil {
		return nil, nil
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the terms: %w", err)
	}
	return concepts, nil
}

// notInTerms keeps the established records a concept of the terms store does
// not already state: every note, and each term rule whose wording no concept
// holds. A kept term rule is recorded in the ledger and filed as a concept,
// and the concept is what counts it.
func notInTerms(records []contextop.Record, concepts []termtypes.Concept) []contextop.Record {
	held := map[string]bool{}
	for _, c := range concepts {
		for _, t := range c.Terms {
			held[rulesview.FoldWording(t.Text)] = true
		}
	}
	var out []contextop.Record
	for _, r := range records {
		if rule, ok := r.Subject.Rule(); ok &&
			(held[rulesview.FoldWording(rule.Term)] || (rule.Replacement != "" && held[rulesview.FoldWording(rule.Replacement)])) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// projectCheckStarted is the body POST /:ws/:id/map/:ref/check answers with:
// the job to follow at GET /:ws/jobs/:id.
type projectCheckStarted struct {
	JobID string `json:"job_id"`
}

// HandleCheckProject answers POST /:ws/:id/map/:ref/check: it enqueues a
// project-wide check of the stream (jobs.NewProjectCheckJob), which checks
// every item at the source language and records each one's tally for the
// Map. The job's progress counts items. A check of the stream already queued
// or running is answered with its own id, and no second job is enqueued. It
// needs the permission reviewing needs, since the job writes the tallies
// every member's Overview reads.
func (s *Server) HandleCheckProject(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}
	if s.JobStore == nil || s.JobQueue == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "job system not configured"})
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content store not configured"})
	}
	ctx := c.Request().Context()
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	stream := streamParamWithProject(c, proj)
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	id, _, err := s.startProjectCheck(ctx, jobs.NewProjectCheckJob(wsID, c.Param("ws"), proj.ID, stream, userID))
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusAccepted, projectCheckStarted{JobID: id})
}

// errNoItem reports an item the stream does not hold.
var errNoItem = errors.New("item not found")

// errOwnerUnread reports an item whose source's owner could not be read.
var errOwnerUnread = errors.New("the source's owner could not be read")

// readItem reads one item of the stream for the Reader: its translatable
// blocks with the findings of the checks at the source language on each,
// and the rules that hold at the item for text in language. A finding names its
// fix where the stream takes an edit of the item's source.
func (s *Server) readItem(c *echo.Context, st *decideState, name string, language model.LocaleID) (*screentypes.ReaderFileDTO, error) {
	ctx := c.Request().Context()
	item := itemFor(st.items, name)
	if item == nil {
		return nil, errNoItem
	}
	coll, err := s.collectionOf(ctx, st.project.ID, item)
	if err != nil {
		return nil, err
	}
	owner, err := s.sourceSyncedFrom(ctx, st.project.WorkspaceID, st.project.ID, coll)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errOwnerUnread, err)
	}
	synced := owner != nil
	var blocks []*model.Block
	var findings []screens.CheckedFinding
	// The fixes name the item by its name, as a change set to the stream does.
	binding := s.itemCheckBinding(c.Param("ws"), st.project.WorkspaceID, st.project.ID)
	checks, err := jobs.CheckItemSource(ctx, binding, jobs.ItemCheck{
		ProjectID: st.project.ID, Stream: st.stream, WorkspaceID: st.project.WorkspaceID, Item: item.Name,
	}, func(sb *venue.StoredBlock, found []jobs.ItemFinding) error {
		// The Reader names a block as the format's reader named it, as the
		// check on the desktop does.
		view := *sb.Block
		if sb.SourceID != "" {
			view.ID = sb.SourceID
		}
		blocks = append(blocks, &view)
		for _, f := range found {
			findings = append(findings, checkedFinding(&view, f, st.project.DefaultSourceLanguage))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	screens.SortCheckedFindings(findings)
	placed := screens.PlaceFindings(blocks, findings)
	if synced {
		for _, b := range placed.Blocks {
			for i := range b.Findings {
				b.Findings[i].Fix = nil
			}
		}
	}
	verdict := string(check.VerdictPassed)
	switch {
	case slices.ContainsFunc(findings, func(f screens.CheckedFinding) bool { return f.Fails }):
		verdict = string(check.VerdictFailed)
	case checks.Voice == nil:
		// At the source language the terms and the voice check the wording.
		// With neither, nothing was checked.
		concepts, err := conceptsOf(ctx, checks.Terms)
		if err != nil {
			return nil, err
		}
		if len(concepts) == 0 {
			verdict = string(check.VerdictDidNotRun)
		}
	}
	path := itemSourcePath(item)
	out := &screentypes.ReaderFileDTO{
		Path:      path,
		Format:    item.Format,
		Blocks:    placed.Blocks,
		Document:  placed.Document,
		Findings:  len(findings),
		Fixable:   placed.Fixable,
		Verdict:   verdict,
		Attention: []string{},
		Refused:   []screentypes.ReaderRefusalDTO{},
	}
	out.Rules, out.RulesTotal, err = s.readerRules(ctx, st, checks, path, language)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// checkedFinding is a finding of the checks at the source language, as the
// Reader places it.
func checkedFinding(b *model.Block, f jobs.ItemFinding, source model.LocaleID) screens.CheckedFinding {
	cf := screens.CheckedFinding{
		BlockID:      b.ID,
		Field:        "source",
		Locale:       string(source),
		Check:        f.Family,
		Category:     f.Finding.Category,
		Rule:         screens.FindingRule(f.Finding),
		OriginalText: f.Finding.OriginalText,
		Message:      f.Finding.Message,
		Fails:        f.Finding.Fails && !f.Finding.Suggested,
		Suggested:    f.Finding.Suggested,
		Position:     f.Finding.Position,
	}
	if f.Finding.Metadata != nil {
		cf.Replacement = f.Finding.Metadata["replacement"]
		cf.Term = f.Finding.Metadata["term"]
	}
	if f.Fix != nil {
		if raw, err := json.Marshal(f.Fix); err == nil {
			cf.Fix = string(raw)
		}
	}
	return cf
}

// partOfSpeechAt reports whether each check of text in a language at a path takes the
// part of speech of a word rule into account, so that the rules can give it.
func (st *decideState) partOfSpeechAt(path string) func(language string) bool {
	return func(language string) bool {
		return st.settings.ComparesPartOfSpeech(st.collectionOf[path], model.LocaleID(language))
	}
}

// readerRules lists the rules that hold at an item for text in language, in the
// order `kapi context <path> --locale` lists them. The voice bound at its point
// comes first. The word rules of the terms and of the voice's own file follow
// (rulesview.SayThisNotThat), capped at readerTermsLimit. Last come the term
// rules and notes the ledger holds established at the item's point, each with
// who recorded it and when. The total counts every rule.
func (s *Server) readerRules(ctx context.Context, st *decideState, checks jobs.PointChecks, path string, language model.LocaleID) ([]screentypes.ReaderRuleDTO, int, error) {
	out := []screentypes.ReaderRuleDTO{}
	if row, ok := screens.ReaderToneRule(coreprofile.BriefOf(checks.Voice)); ok {
		out = append(out, row)
	}
	concepts, err := conceptsOf(ctx, checks.Terms)
	if err != nil {
		return nil, 0, err
	}
	hits, _ := rulesview.TermsInForce(concepts, model.NormalizeLocale(language), time.Now().UTC(), 0)
	words, wordsTotal := rulesview.SayThisNotThat(hits, nil, checks.Voice, st.partOfSpeechAt(path), readerTermsLimit)
	for _, r := range words {
		out = append(out, screens.ReaderWordRule(r))
	}
	extra := wordsTotal - len(words)

	point := st.coordinates[path]
	// A term rule the terms store holds is already listed among the words.
	for _, r := range notInTerms(st.established(), concepts) {
		if r.Scope.Level != contextop.LevelWorkspace && !r.Scope.CoversIn(st.places.Space, point) {
			continue
		}
		out = append(out, screentypes.ReaderRuleDTO{
			Kind:   keptKind(r.Subject),
			Rule:   rulesview.Sentence(r.Subject),
			Status: "established",
			From:   keptFrom(r),
			By:     r.Actor.Name,
			At:     r.At.UTC().Format(time.RFC3339),
		})
	}
	return out, len(out) + extra, nil
}

// readerError answers an error reading an item for the Reader.
func readerError(c *echo.Context, err error) error {
	switch {
	case errors.Is(err, errNoProject):
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: errNoProject.Error()})
	case errors.Is(err, errNoItem):
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "item not found"})
	case errors.Is(err, errOwnerUnread):
		return ownerUnavailable(c, err)
	}
	return serverErr(c, err)
}

// HandleReaderFile answers GET /:ws/:id/reader/:ref?item=<name> with one
// item as the Reader draws it (screentypes.ReaderFileDTO). The rules are those
// for text in the source language, or in the one language= names. It writes
// nothing, so Refused is always empty.
func (s *Server) HandleReaderFile(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	name := c.QueryParam("item")
	if name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "item is required"})
	}
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	language := cmp.Or(model.LocaleID(c.QueryParam("language")), st.project.DefaultSourceLanguage)
	out, err := s.readItem(c, st, name, language)
	if err != nil {
		return readerError(c, err)
	}
	return c.JSON(http.StatusOK, out)
}
