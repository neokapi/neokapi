package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A decision record sent under the path a file had, in the push that moves the
// file, is judged at the path the file moves to, with the record of who wrote
// the translation there. The writer's own approval is refused and a
// colleague's is accepted.
func TestARecordUnderTheOldPathIsJudgedWhereTheFileMoves(t *testing.T) {
	const writer, colleague = "u-writer", "u-colleague"
	for _, approver := range []string{writer, colleague} {
		t.Run(approver, func(t *testing.T) {
			p := newMovedProject(t)
			holding := func(path string) map[string][]*model.Block {
				return map[string][]*model.Block{path: {hello("Salut", model.TargetStatusTranslated), bye()}}
			}
			p.push(t, treePush{actor: colleague, mayReview: true, files: holding(beforeMov), send: []string{beforeMov}})
			p.push(t, treePush{actor: writer, mayReview: true, files: holding(beforeMov), writes: []venue.EditionWrite{{
				ItemName: beforeMov, Unit: "hello", Variant: "fr", Revision: frRevision("Salut"),
				Basis: srcRevision("Hello"), Writer: venue.WriterPerson, Origin: "apply"}}})
			require.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))

			report := p.push(t, treePush{actor: approver, mayReview: true, mode: platauth.SoDBlock, files: holding(afterMov),
				decisions: []venue.UnitDecision{helloRecord(beforeMov, "Salut", model.TargetStatusEstablished, laterAt)}})
			assert.Empty(t, p.status(t, beforeMov, "hello"), "the file moved")
			assert.Empty(t, p.recorded(t, beforeMov), "no record is left at the path the file left")
			if approver == writer {
				requireOneRefusal(t, report, venue.VerdictApproval)
				assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
				assert.Equal(t, model.TargetStatusTranslated, p.status(t, afterMov, "hello"))
				return
			}
			assert.Empty(t, report.Refusals)
			assert.Equal(t, model.TargetStatusEstablished, p.recorded(t, afterMov))
			assert.Equal(t, model.TargetStatusEstablished, p.status(t, afterMov, "hello"))
		})
	}
}

// A review made on the web while a push holds the stream waits for the push,
// and is then made against what the push left: the reviewer's verdict names
// the wording the push wrote, and is recorded after it.
func TestAReviewDuringAPushIsMadeAgainstWhatThePushLeft(t *testing.T) {
	for _, verdict := range []string{venue.ReviewStateApproved, venue.ReviewStateRejected} {
		t.Run(verdict, func(t *testing.T) {
			f := newApprovedFile(t)
			row := f.row(t, "hello")
			db := f.deps.ContentStore.(*bstore.PostgresStore).DB()
			reviews := f.deps.ContentStore.(store.BlockReviewStore)

			var seen string
			reviewed := make(chan error, 1)
			review := func() {
				_, err := reviews.ReviewBlock(context.WithoutCancel(t.Context()), f.pid, "main", row.ID, approvedLocale,
					func(sb *venue.StoredBlock, _ *venue.UnitDecision) (store.BlockReview, error) {
						seen = sb.Block.TargetText(approvedLocale)
						status := model.TargetStatusEstablished
						if verdict == venue.ReviewStateRejected {
							status = model.TargetStatusTranslated
						}
						sb.Block.SetEditionStatus(model.Variant(approvedLocale), model.Status(status))
						return store.BlockReview{Decisions: []venue.UnitDecision{{
							ItemName: sb.ItemName, Unit: sb.SourceID, Variant: approvedLocale,
							Status: string(status), ReviewState: verdict, DecidedBy: "u-web",
							Revision: frRevision(seen), Basis: srcRevision("Hello"), Updated: "2026-12-05T10:00:00Z",
						}}}, nil
					})
				reviewed <- err
			}

			// The push's transition starts the review once it holds the
			// stream, and commits only when the review is waiting for the
			// stream's lock.
			f.deps.PushTransition = func(ctx context.Context, fn func(PushStores) error) error {
				return f.deps.ContentStore.(store.PushApplyStore).ApplyPush(ctx, func(tx store.PushApplier) error {
					if err := fn(PushStores{Content: tx}); err != nil {
						return err
					}
					go review()
					for {
						var waiting int
						if err := db.QueryRowContext(ctx,
							`SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND NOT granted
							   AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`).Scan(&waiting); err != nil {
							return err
						}
						if waiting > 0 {
							return nil
						}
						select {
						case err := <-reviewed:
							t.Errorf("the review did not wait for the push: %v", err)
							return nil
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(10 * time.Millisecond):
						}
					}
				})
			}
			report := f.push(t, true, governedPush{blocks: []*model.Block{
				reviewedBlock("hello", "Hello", approvedLocale, "Salut", model.TargetStatusTranslated)}})
			assert.Empty(t, report.Refusals)
			require.NoError(t, <-reviewed)

			assert.Equal(t, "Salut", seen, "the review read the push's wording")
			d, ok := heldDecision(t, f.deps, f.pid, "hello", approvedLocale)
			require.True(t, ok)
			assert.Equal(t, verdict, d.ReviewState)
			assert.Equal(t, frRevision("Salut"), d.Revision, "the verdict names the wording the push wrote")
			got := f.row(t, "hello")
			assert.Equal(t, "Salut", got.Block.TargetText(approvedLocale))
			want := model.TargetStatusEstablished
			if verdict == venue.ReviewStateRejected {
				want = model.TargetStatusTranslated
			}
			assert.Equal(t, want, f.status(t, "hello"))

			// The block history has the push's write of the wording before
			// the review's record.
			rows, err := db.QueryContext(t.Context(),
				`SELECT change_type FROM block_history WHERE project_id=$1 AND block_id=$2 AND locale=$3 ORDER BY id`,
				f.pid, row.ID, approvedLocale)
			require.NoError(t, err)
			var kinds []string
			for rows.Next() {
				var k string
				require.NoError(t, rows.Scan(&k))
				kinds = append(kinds, k)
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
			require.GreaterOrEqual(t, len(kinds), 2)
			assert.Equal(t, []string{"target_modified", "decision"}, kinds[len(kinds)-2:], "the review is recorded after the push's write")
		})
	}
}
