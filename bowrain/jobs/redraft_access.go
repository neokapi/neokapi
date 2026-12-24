package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// errRedraftAccess fails a re-draft whose block no longer has the access state
// its request was permitted at (TranslationJob.RedraftAccess). The person who
// asked is told with the job's failure.
var errRedraftAccess = errors.New(changes.ErrAccessMoved.Message)

// permittedAccess is the access state a re-draft was permitted at. A job that
// names none was judged by no state, so it may write to an open block only.
func (j *TranslationJob) permittedAccess() string {
	if j.RedraftAccess == "" {
		return bstore.BlockAccessOpen
	}
	return j.RedraftAccess
}

// holdRedraftAccess has the producer write the job's re-drafted block only at
// the access state its request was permitted at.
func holdRedraftAccess(p *changes.Producer, job *TranslationJob) {
	if job.RedraftBlock != "" {
		p.AtAccess(job.RedraftBlock, job.permittedAccess())
	}
}

// checkRedraftAccess stops a re-draft of a block that has another access state
// by now before a provider is called for it. The write asks again.
func checkRedraftAccess(ctx context.Context, cs store.ContentStore, job *TranslationJob, stream string) error {
	as, ok := store.Capability[store.BlockAccessStore](cs)
	if job.RedraftBlock == "" || !ok {
		return nil
	}
	state, _, err := as.GetBlockAccess(ctx, job.ProjectID, stream, job.RedraftBlock)
	if err != nil {
		return fmt.Errorf("read who may edit the text to draft again: %w", err)
	}
	if state != job.permittedAccess() {
		return errRedraftAccess
	}
	return nil
}
