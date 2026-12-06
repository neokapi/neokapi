package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/project"
)

// ErrGovernanceMoved refuses a push whose governance document was authorized
// against a document the stream no longer holds.
var ErrGovernanceMoved = errors.New("governance: the project's governance document changed after this push was checked; push again")

// applyPushGovernance replaces the stream's governance document with the one
// a push carried, on the push's transaction, so the governance the server
// resolves from changes with the content and the collections it governs. A
// push that carries none leaves the stream's document as it is.
//
// The replacement is a compare-and-swap: from is the digest of the document
// the commit handler authorized the replacement against, and the transaction
// reads the stream's document under a lock and refuses the push when it holds
// another one.
func applyPushGovernance(ctx context.Context, tx store.PushApplier, projectID, stream, actorID string, doc json.RawMessage, from string) error {
	if len(doc) == 0 || string(doc) == "null" {
		return nil
	}
	w, ok := tx.(store.GovernanceWriter)
	if !ok {
		return errors.New("governance: this content store keeps no governance document")
	}
	held, err := w.LockProjectGovernance(ctx, projectID, stream)
	if err != nil {
		return err
	}
	if held != from {
		return ErrGovernanceMoved
	}
	// The commit handler read the document; reading it again here keeps a
	// manifest written by another route from storing one nothing can resolve.
	if _, err := project.DecodeGovernance(doc); err != nil {
		return fmt.Errorf("governance: %w", err)
	}
	return w.PutProjectGovernance(ctx, &store.ProjectGovernance{
		ProjectID: projectID,
		Stream:    stream,
		Digest:    project.GovernanceDigest(doc),
		Document:  doc,
		PushedBy:  actorID,
	})
}
