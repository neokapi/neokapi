package server

import (
	"context"
	"log/slog"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// An item and language whose drafts left it owing work MaxDraftAttempts times
// against one source needs a person (#4398). The worker counts the drafts
// (jobs.draftAttempt) and drafts such an item no more. A run queues no job
// for it and leaves its targets out of the checks, but still counts what it
// lacks, so the language reports its real coverage. A run that stops making
// progress with such items left parks with StallNeedsPerson. A source change
// to the item returns it to the runs, and so does a person's translation that
// leaves it owing no draft (needsPerson).

// StallNeedsPerson is the reason a run parks when what keeps it from
// converging is items whose drafts kept leaving them owing work. A person
// translates them, or changes their source. The wire value is fixed: it is
// carried on run events and persisted on run rows.
const StallNeedsPerson convergence.StallReason = "needs_person"

// needsPersonSet is the stream's items that need a person, by language.
type needsPersonSet map[string]map[string]bool

// skip reports whether the item needs a person in the language.
func (n needsPersonSet) skip(item string, loc model.LocaleID) bool {
	return n[string(loc)][item]
}

// needsPerson reads the stream's items that need a person. An item that owes
// no draft any more, because a person translated it or it left the stream, is
// resolved: its row goes, and runs treat it as any other item. A store that
// cannot be read leaves every item to the runs.
func (o *convergenceOrchestrator) needsPerson(ctx context.Context, projectID, stream string, stats *platstore.TranslationDashboardStats, basis basisRollup) needsPersonSet {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return nil
	}
	rows, err := runs.NeedsPerson(ctx, projectID, runStream(stream))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the work that needs a person failed", "project", projectID, "error", err)
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	held := map[string]map[string]platstore.LocaleTranslationStats{}
	for _, it := range stats.ItemStats {
		for _, ls := range it.Locales {
			if rows[ls.Locale][it.ItemName] {
				if held[it.ItemName] == nil {
					held[it.ItemName] = map[string]platstore.LocaleTranslationStats{}
				}
				held[it.ItemName][ls.Locale] = ls
			}
		}
	}
	out := needsPersonSet{}
	for locale, items := range rows {
		for item := range items {
			ls, ok := held[item][locale]
			answered := !ok || (ls.TranslatedBlocks >= ls.TotalBlocks && basis.forItem(item, locale).owed() == 0)
			if answered {
				if err := runs.ResolveNeedsPerson(ctx, projectID, runStream(stream), item, locale); err != nil {
					slog.WarnContext(ctx, "convergence: resolving work a person answered failed",
						"project", projectID, "item", item, "locale", locale, "error", err)
				}
				continue
			}
			if out[locale] == nil {
				out[locale] = map[string]bool{}
			}
			out[locale][item] = true
		}
	}
	return out
}

// withoutNeedsPerson drops the items that need a person in the language from
// the items a production pass queues jobs for.
func (o *convergenceOrchestrator) withoutNeedsPerson(ctx context.Context, projectID, stream, locale string, items []string) []string {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return items
	}
	rows, err := runs.NeedsPerson(ctx, projectID, runStream(stream))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the work that needs a person failed", "project", projectID, "error", err)
		return items
	}
	if len(rows[locale]) == 0 {
		return items
	}
	kept := make([]string, 0, len(items))
	for _, it := range items {
		if !rows[locale][it] {
			kept = append(kept, it)
		}
	}
	return kept
}

// streamNeedsPerson reports whether any item of the stream needs a person.
func (o *convergenceOrchestrator) streamNeedsPerson(ctx context.Context, projectID, stream string) bool {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return false
	}
	rows, err := runs.NeedsPerson(ctx, projectID, runStream(stream))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the work that needs a person failed", "project", projectID, "error", err)
		return false
	}
	return len(rows) > 0
}
