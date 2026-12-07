package termslog

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// BackfillJudgements judges, once, every governed operation of every bound
// project that no judgement names: the operations accepted before the server
// recorded judgements. Each project's operations are judged by the gate of
// its workspace as it stands now, and the judgement and the verdict are
// recorded on a transaction of the project's own (RecordVerdicts). Until it
// runs, such an operation folds as a suggestion (Gate.Admit).
//
// It is idempotent: an operation a judgement names is not judged again, so a
// second run records nothing. gate returns the review gate of a workspace.
func BackfillJudgements(ctx context.Context, db *storage.PgDB, gate func(workspaceID string) *Gate) error {
	projects, err := bstore.LedgerReadsAt(db).ListProjects(ctx)
	if err != nil {
		return err
	}
	judged := 0
	for _, p := range projects {
		if p == nil || p.WorkspaceID == "" {
			continue
		}
		var n int
		err := db.Transition(ctx, func(tx storage.Runner) error {
			reads := bstore.LedgerReadsAt(tx)
			raw, err := reads.ContextKey(ctx, p.ID)
			if err != nil || raw == "" {
				return err
			}
			entries, err := ReadProjectLog(ctx, reads, p.ID, workspace.ProjectKey(raw))
			if err != nil {
				return err
			}
			held, err := ReadJudged(ctx, reads, p.ID)
			if err != nil {
				return err
			}
			var ids []string
			for _, e := range entries {
				if needsJudgement(e) && !held[e.Op.ID] {
					ids = append(ids, e.Op.ID)
				}
			}
			if len(ids) == 0 {
				return nil
			}
			n = len(ids)
			_, err = RecordVerdicts(ctx, tx, gate(p.WorkspaceID), p.ID, ids)
			return err
		})
		if err != nil {
			return fmt.Errorf("termslog: judge the operations of project %s: %w", p.ID, err)
		}
		judged += n
	}
	if judged > 0 {
		slog.InfoContext(ctx, "termslog: judged the operations accepted before judgements were recorded", "operations", judged)
	}
	return nil
}
