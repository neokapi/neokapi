package termslog

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The server's log, read through the review gate. Every reader of a project's
// log on the server reads it through ReadProjectLog and Gate.Admit: the terms
// read model, the governing context it resolves, the decision context, impact
// and navigation. A store write its pusher could not make is applied nowhere.
// It is a suggestion, listed beside the log, or nothing.

// Entry is one operation of a project's log with where the server accepted
// it (admission.Entry).
type Entry = admission.Entry

// ObjectReader reads a project's context objects (admission.ObjectReader).
type ObjectReader = admission.ObjectReader

// ReadProjectLog reads a project's log (admission.ReadProjectLog).
func ReadProjectLog(ctx context.Context, r ObjectReader, projectID string, key workspace.ProjectKey) ([]Entry, error) {
	return admission.ReadProjectLog(ctx, r, projectID, key)
}

// Gate applies what admission recorded to a project's log (admission.Gate).
type Gate = admission.Gate

// GatedReader is a project's log as the gate admitted it
// (admission.GatedReader).
func GatedReader(r ObjectReader, projectID string, admitted []Entry) projector.LogReader {
	return admission.GatedReader(r, projectID, admitted)
}
