package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/memory"
)

// Navigation over the local project's context graph (the context retrieval AD). The questions are
// answered by core/contextnav; this file assembles the sources a local project
// offers them, once, for the CLI verbs, the MCP tools and the desktop alike.
// The server assembles its own sources over its stores and asks the same
// functions, so both venues give one answer.

// ContextNavSources assembles the local project's navigation sources: the
// block cache, the context graph, the decision ledger and the recipe's
// placements. The returned function releases them.
func (a *App) ContextNavSources(ctx context.Context, cmd Command) (contextnav.Sources, func(), error) {
	done := func() {}
	recipe, err := ResolveProjectPath(cmd)
	if err != nil {
		return contextnav.Sources{}, done, err
	}
	if recipe == "" {
		return contextnav.Sources{}, done, errors.New("navigation needs a project: run it inside one, or give one with --project")
	}
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return contextnav.Sources{}, done, fmt.Errorf("load project %s: %w", DisplayName(recipe), err)
	}

	root := filepath.Dir(recipe)
	db, err := a.ProjectDB(ctx, root)
	if err != nil {
		return contextnav.Sources{}, done, err
	}
	// The surface profiles and the allowance the context store holds, which
	// the limits at a block's place read.
	a.AttachContextAssets(ctx, root, proj)
	history := &navHistory{a: a, cmd: cmd, proj: proj, root: root, recipe: recipe}
	done = history.close
	src := contextnav.Sources{
		Scope:      ProjectScope(proj),
		Placements: RecipePlacements(proj),
		Trace:      proj,
		At:         a.GovernanceInstant(),
		History:    history,
		Venue:      "this project",
		Governance: impactResolver{app: a, cmd: cmd, root: root, before: proj},

		SourceLocale: proj.Defaults.SourceLanguage,
		Constraints:  contextnav.RecipeConstraints{Project: proj},
		Coordinates:  contextnav.NewRecipeCoordinates(proj, ""),
		Axes:         proj.AxisSpace(),
		Voices:       navVoices{h: history},
		Drafting:     a.navDrafting(proj, recipe),
	}
	// The project's terms store, read for a concept's label and status.
	if w, werr := a.Projector(ctx, root); werr == nil {
		if t := termsWriter(w); t != nil {
			src.Concepts = t
		}
	}
	// Bring the term uses up to the terms first. A rebuild that fails leaves
	// the edges the last one wrote, which is what this read would otherwise
	// answer from, and the next read tries again.
	_, _ = a.RefreshContextGraph(ctx, root, proj)
	if db != nil {
		// Autocommit: a navigation read must never take the write permit.
		src.Blocks = db.BlocksAutocommit()
		// The blocks over a limit, as the last project check counted them.
		src.OverLimits = checkOverLimitIndex(root, src.Blocks)
		src.CoordinateIndex = db.Coordinates()
		// The terms the graph's term uses are computed from.
		if tb := projector.TermsView(db); tb != nil {
			src.Terms = tb
		}
		if w := db.Work(); w != nil {
			src.Decisions = ledgerIndex{work: w}
			src.Approvals = ledgerTallies{work: w, proj: proj}
			// Grading joins the ledger to the block cache's revision columns,
			// which a cache written by an earlier extraction does not fill.
			if db.BlockStoreStale(ctx) {
				src.HealthUnavailable = "the block cache predates this kapi; run `kapi up` to re-extract it."
			} else {
				src.Health = cacheHealth{db: db}
			}
		}
		if g, gerr := a.ProjectGraph(ctx, root); gerr == nil {
			src.Graph = g
			src.TermUses = g
		}
		if w := db.Work(); w != nil {
			src.DecisionTallies = ledgerIndex{work: w}
		}
		if tm := projector.MemoryView(db); tm != nil {
			versions := a.newTextVersions(recipe, tm)
			src.Recorded = func(ctx context.Context, b *blockstore.Block) ([]memory.Version, error) {
				return versions.inEveryLanguage(ctx, b.Properties.File, b.ID)
			}
		}
	}
	return src, done, nil
}

// RecipePlacements resolves where each collection the recipe declares sits
// (contextnav.RecipePlacements).
func RecipePlacements(proj *project.KapiProject) []contextnav.Placement {
	return contextnav.RecipePlacements(proj)
}

// cacheHealth grades the local project's decisions per file, live, through
// one join of the ledger and the block history with the block cache
// (projectdb.DB.DecisionHealth).
type cacheHealth struct{ db *projectdb.DB }

func (h cacheHealth) FileHealth(ctx context.Context) ([]contextnav.FileHealth, error) {
	rows, err := h.db.DecisionHealth(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]contextnav.FileHealth, 0, len(rows))
	for _, r := range rows {
		out = append(out, contextnav.FileHealth{
			Collection: r.Collection, Document: r.Document,
			Stale: r.Stale, AwaitingReview: r.AwaitingReview,
		})
	}
	return out, nil
}

// ledgerIndex reads the local decision ledger for navigation.
type ledgerIndex struct{ work *state.WorkStore }

// documentKey turns a file path into the key the ledger records decisions
// under, leaving a value that is already a key as it is.
func (l ledgerIndex) documentKey(ctx context.Context, document string) string {
	if key, ok, err := l.work.DocumentKey(ctx, document); err == nil && ok {
		return key
	}
	return document
}

func (l ledgerIndex) DecisionsOn(ctx context.Context, document, unit string) ([]contextnav.Decision, error) {
	entries, err := l.work.UnitDecisions(ctx, l.documentKey(ctx, document), unit)
	if err != nil {
		return nil, err
	}
	paths, err := l.work.DocumentPaths(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]contextnav.Decision, 0, len(entries))
	for _, e := range entries {
		out = append(out, decisionOf(e, paths))
	}
	return out, nil
}

func (l ledgerIndex) DecisionsBy(ctx context.Context, actor string, limit int) ([]contextnav.Decision, int, error) {
	entries, total, err := l.work.EntriesBy(ctx, actor, limit)
	if err != nil {
		return nil, 0, err
	}
	paths, err := l.work.DocumentPaths(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := make([]contextnav.Decision, 0, len(entries))
	for _, e := range entries {
		out = append(out, decisionOf(e, paths))
	}
	return out, total, nil
}

// decisionOf describes a ledger entry. paths turns the document key the entry
// is recorded under into the file it names in this checkout.
func decisionOf(e state.Entry, paths map[string]string) contextnav.Decision {
	variant, _ := e.State.Variant.MarshalText()
	return contextnav.Decision{
		Document:    e.State.Scope,
		Path:        paths[e.State.Scope],
		Unit:        e.State.Unit,
		Variant:     string(variant),
		Status:      string(e.State.Status),
		ReviewState: e.State.Decision.ReviewState,
		Actor:       e.Actor,
		At:          e.Recorded,

		GoverningFingerprint: e.State.GoverningFingerprint,
	}
}

// ContextNeighbours answers what one node links to, in the local project.
func (a *App) ContextNeighbours(ctx context.Context, cmd Command, req contextnav.NeighboursRequest) (*contextnav.NeighboursAnswer, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	return contextnav.Neighbours(ctx, src, req)
}

// ContextSimilar answers which blocks are like one block, in the local
// project.
func (a *App) ContextSimilar(ctx context.Context, cmd Command, req contextnav.SimilarRequest) (*contextnav.SimilarAnswer, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	return contextnav.Similar(ctx, src, req)
}

// ContextMap answers how the local project's content sits on its points.
func (a *App) ContextMap(ctx context.Context, cmd Command, req contextnav.MapRequest) (*contextnav.MapSummary, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	return contextnav.MapSummaryOf(ctx, src, req)
}

// ContextExplain answers how governance resolved for a block or a file, in the
// local project.
func (a *App) ContextExplain(ctx context.Context, cmd Command, req contextnav.ExplainRequest) (*contextnav.ExplainAnswer, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	if req.Path != "" && filepath.IsAbs(req.Path) {
		if recipe, rerr := ResolveProjectPath(cmd); rerr == nil && recipe != "" {
			if rel, ok := projectRelPath(filepath.Dir(recipe), req.Path); ok {
				req.Path = rel
			}
		}
	}
	req.Path = filepath.ToSlash(req.Path)
	return contextnav.Explain(ctx, src, req)
}

// ContextDecisionContext answers what governed a decision when it was
// recorded and what differs now, in the local project.
func (a *App) ContextDecisionContext(ctx context.Context, cmd Command, req contextnav.DecisionContextRequest) (*contextnav.DecisionContextAnswer, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	return contextnav.DecisionContext(ctx, src, req)
}

// DecisionArg reads a decision argument written as decision:<id> or as the
// bare id.
func DecisionArg(s string) (string, error) {
	s = strings.TrimSpace(s)
	if ref, err := contextnav.ParseRef(s); err == nil && ref.Kind == contextnav.KindDecision {
		return ref.ID, nil
	}
	if _, _, _, err := contextnav.ParseDecisionRefID(s); err != nil {
		return "", errors.New("name a decision, as decision:<document|unit|variant>")
	}
	return s, nil
}
