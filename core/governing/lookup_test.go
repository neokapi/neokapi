package governing

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// voices is a store that answers a read of one profile, or of all of them, with
// an error of its own.
type voices struct {
	held      []*coreprofile.VoiceProfile
	one, list error
}

func (v voices) GetProfile(_ context.Context, id string) (*coreprofile.VoiceProfile, error) {
	for _, p := range v.held {
		if p.ID == id {
			return p, nil
		}
	}
	return nil, v.one
}

func (v voices) ListProfiles(context.Context, string) ([]*coreprofile.VoiceProfile, error) {
	return v.held, v.list
}

func TestLookupProfile(t *testing.T) {
	house := &coreprofile.VoiceProfile{ID: "house-style", Name: "House Style"}
	named := &coreprofile.VoiceProfile{ID: "bp-1", Name: "Formal"}
	broken := errors.New("connection reset")
	for name, tc := range map[string]struct {
		store ProfileReader
		ask   string
		want  *coreprofile.VoiceProfile
		err   error
	}{
		"by id":                        {voices{held: []*coreprofile.VoiceProfile{house}}, "house-style", house, nil},
		"by slug":                      {voices{held: []*coreprofile.VoiceProfile{house}, one: ErrVoiceProfileNotFound}, "House Style", house, nil},
		"by name, whatever the case":   {voices{held: []*coreprofile.VoiceProfile{house, named}, one: ErrVoiceProfileNotFound}, "FORMAL", named, nil},
		"held by nobody":               {voices{one: ErrVoiceProfileNotFound}, "formal", nil, ErrVoiceProfileNotFound},
		"held by nobody, and no error": {voices{}, "formal", nil, ErrVoiceProfileNotFound},
		"no store":                     {nil, "formal", nil, ErrVoiceProfileNotFound},
		"a profile that is not read":   {voices{held: []*coreprofile.VoiceProfile{named}, one: broken}, "formal", nil, broken},
		"a list that is not read":      {voices{one: ErrVoiceProfileNotFound, list: broken}, "formal", nil, broken},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := LookupProfile(t.Context(), tc.store, tc.ask)
			assert.Same(t, tc.want, got)
			if tc.err == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.err)
			if errors.Is(tc.err, broken) {
				assert.NotErrorIs(t, err, ErrVoiceProfileNotFound, "nothing says that the store holds no such profile")
			}
		})
	}
}
