package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The server's half of the content-model epoch — see core/venue.ContentModelEpoch
// for what the epoch is and when it moves.
//
// The stream records the highest generation its content has received. A push
// from a lower one is refused at init, before anything is uploaded, because
// applying it would flatten structure a richer kapi wrote and the loss is not
// recoverable from the server side. The worker records it with the content it
// applies (store.PushApplier.RaiseContentModel).

// ContentModelConflict is what a push from an older model generation is told.
// It names both generations, because "upgrade kapi" without a version is advice
// nobody can act on.
type ContentModelConflict struct {
	Stated   int
	Recorded int
}

func (e *ContentModelConflict) Error() string {
	return fmt.Sprintf(
		"this stream holds content from a newer kapi (content model %d); this one writes %d. "+
			"Upgrade kapi, or push --force to overwrite it with what this version can read",
		e.Recorded, e.Stated)
}

// CheckContentModelEpoch refuses a push that would downgrade the stream's
// content model.
//
// A producer that states nothing reads as generation 0 — it predates the
// mechanism, so it cannot be assumed to write what the stream already holds.
//
// Any error but a *ContentModelConflict says that the generation could not be
// read, so the push cannot be judged.
func (d *DiffEngine) CheckContentModelEpoch(
	ctx context.Context,
	projectID, stream string,
	stated int,
) error {
	recorded, err := d.recordedEpoch(ctx, projectID, stream)
	if err != nil {
		return err
	}
	if stated < recorded {
		return &ContentModelConflict{Stated: stated, Recorded: recorded}
	}
	return nil
}

// recordedEpoch reads the generation of what the push would overwrite. The first
// push to a new stream starts from what main holds, so it is judged by main's.
func (d *DiffEngine) recordedEpoch(ctx context.Context, projectID, stream string) (int, error) {
	s, err := d.contentStore.GetStream(ctx, projectID, stream)
	if errors.Is(err, sql.ErrNoRows) && stream != "main" {
		s, err = d.contentStore.GetStream(ctx, projectID, "main")
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil // no push has recorded one
	}
	if err != nil {
		return 0, fmt.Errorf("read the content model epoch: %w", err)
	}
	return s.ContentModel(), nil
}
