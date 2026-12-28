package host

import (
	"context"
	"io"
)

// RecycleOptions are the knobs of RecycleExactMatches.
type RecycleOptions struct {
	// NoExtract skips the pass's block-store drift check and auto-extract,
	// for a caller that has just brought the store current itself.
	NoExtract bool
	// LogWriter receives the pass's log lines. Discarded when nil.
	LogWriter io.Writer
}

// RecycleResult is what a recycle-only pass filled.
type RecycleResult struct {
	// Blocks counts the new translations from the content memory, over every
	// locale: those written to a file, and those newly kept for review. One that
	// was there before is not counted, and neither is one that a ship gate
	// withholds from an existing file.
	Blocks int `json:"blocks"`
	// ByLocale splits Blocks by target locale.
	ByLocale map[string]int `json:"by_locale,omitempty"`
}

// RecycleExactMatches fills every target the project's content memory
// answers with an exact match or a cosmetic edit of an approved source,
// through one recycle-only pass (RecycleOnlyFlowSpec), and calls no provider.
// Any other change, and the work no match answers, are left for a full
// convergence run. Target files are written under the recipe's
// materialize policy, as `kapi up` writes them.
//
// It runs nothing and returns a zero result when the plan counts no such
// match, and for a project that converges on its server, whose content
// memory is the server's. Any surface may call it; the caller decides when.
func (a *App) RecycleExactMatches(ctx context.Context, projectPath, sourceLang string, opts RecycleOptions) (RecycleResult, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)
	plan, err := a.UpPlan(ctx, projectPath, sourceLang)
	if err != nil || plan.Totals.MemoryExact == 0 {
		return RecycleResult{}, err
	}
	if _, connected := recipeServerBinding(projectPath); connected {
		return RecycleResult{}, nil
	}

	out, err := a.RunUp(ctx, projectPath, sourceLang, UpOptions{
		MaxPasses:   1,
		NoExtract:   opts.NoExtract,
		RecycleOnly: true,
		LogWriter:   opts.LogWriter,
	})
	if err != nil {
		return RecycleResult{}, err
	}
	var res RecycleResult
	for _, lc := range out.Locales {
		n := lc.Produced + lc.Kept
		if n == 0 {
			continue
		}
		if res.ByLocale == nil {
			res.ByLocale = map[string]int{}
		}
		res.ByLocale[lc.Locale] = n
		res.Blocks += n
	}
	return res, nil
}
