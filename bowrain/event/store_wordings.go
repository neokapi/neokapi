package event

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

var _ store.WordingReader = (*EventEmittingStore)(nil)

// NeverHadWordings forwards the optional WordingReader capability.
func (s *EventEmittingStore) NeverHadWordings(ctx context.Context, projectID, language string, asked []venue.AskedWording) ([]bool, error) {
	r, ok := s.inner.(store.WordingReader)
	if !ok {
		return nil, fmt.Errorf("content store %T cannot say which wordings it has had", s.inner)
	}
	return r.NeverHadWordings(ctx, projectID, language, asked)
}
