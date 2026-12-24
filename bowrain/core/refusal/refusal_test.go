package refusal_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

func TestOf(t *testing.T) {
	gone := errors.New("the row is gone")
	expired := refusal.New("invite expired")

	tests := []struct {
		name string
		err  error
		text string
		is   error
	}{
		{"a refusal", expired, "invite expired", expired},
		{"wrapped", fmt.Errorf("accept invite: %w", expired), "invite expired", expired},
		{"formatted", refusal.Newf("language %q is not one of the project's", "xx"), `language "xx" is not one of the project's`, nil},
		{"formatted around a sentinel", refusal.Newf("tag %q: %w", "v1", gone), `tag "v1": the row is gone`, gone},
		{"made of a check's error", refusal.From(gone), "the row is gone", gone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, ok := refusal.Of(tt.err)
			require.True(t, ok)
			assert.Equal(t, tt.text, r.Error())
			if tt.is != nil {
				require.ErrorIs(t, tt.err, tt.is)
			}
		})
	}

	_, ok := refusal.Of(fmt.Errorf("read the invite: %w", gone))
	assert.False(t, ok, "a failed read refuses nothing")
	_, ok = refusal.Of(nil)
	assert.False(t, ok)
	assert.NoError(t, refusal.From(nil))
}
