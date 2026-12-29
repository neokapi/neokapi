package event

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

var _ store.WordingReader = (*EventEmittingStore)(nil)

// HadWordings forwards the optional WordingReader capability.
func (s *EventEmittingStore) HadWordings(ctx context.Context, projectID, stream, language string, asked []venue.AskedWording) ([]bool, error) {
	r, ok := s.inner.(store.WordingReader)
	if !ok {
		return nil, fmt.Errorf("content store %T cannot say which wordings it has had", s.inner)
	}
	return r.HadWordings(ctx, projectID, stream, language, asked)
}

// EachWording forwards the optional WordingReader capability.
func (s *EventEmittingStore) EachWording(ctx context.Context, projectID, language string, fn func(text string) error) error {
	r, ok := s.inner.(store.WordingReader)
	if !ok {
		return fmt.Errorf("content store %T cannot say which wordings it has had", s.inner)
	}
	return r.EachWording(ctx, projectID, language, fn)
}
