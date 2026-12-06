package governing

import (
	"context"
	"fmt"
	"slices"
	"strings"

	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// ProfileReader is what resolving a voice reads of a voice store.
// profile.Store satisfies it.
type ProfileReader interface {
	GetProfile(ctx context.Context, id string) (*coreprofile.VoiceProfile, error)
	ListProfiles(ctx context.Context, scope string) ([]*coreprofile.VoiceProfile, error)
}

// Profiles is a voice store held in memory, by profile id: the profiles a
// venue folded out of an operation log (core/projector.VoiceProfilesAsOf).
type Profiles map[string]*coreprofile.VoiceProfile

// GetProfile implements ProfileReader.
func (p Profiles) GetProfile(_ context.Context, id string) (*coreprofile.VoiceProfile, error) {
	if prof, ok := p[id]; ok {
		return prof, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrVoiceProfileNotFound, id)
}

// ListProfiles implements ProfileReader, in id order.
func (p Profiles) ListProfiles(context.Context, string) ([]*coreprofile.VoiceProfile, error) {
	out := make([]*coreprofile.VoiceProfile, 0, len(p))
	for _, prof := range p {
		out = append(out, prof)
	}
	slices.SortFunc(out, func(a, b *coreprofile.VoiceProfile) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}
