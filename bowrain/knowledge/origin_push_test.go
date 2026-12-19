package knowledge

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPushOriginOf_ReadsWhatPushOriginWrote(t *testing.T) {
	for _, tc := range []struct{ project, author, onBehalf string }{
		{"p1", "ada", ""},
		{"p/2", "tool:ci bot", "ben"},
	} {
		p, a, o, ok := PushOriginOf(PushOrigin(tc.project, tc.author, tc.onBehalf))
		assert.True(t, ok)
		assert.Equal(t, []string{tc.project, tc.author, tc.onBehalf}, []string{p, a, o})
	}
	for _, other := range []string{LegacyPushOrigin, "context-deck/retire/c1", "kapi-push/concepts/p1"} {
		_, _, _, ok := PushOriginOf(other)
		assert.False(t, ok, other)
	}
}
