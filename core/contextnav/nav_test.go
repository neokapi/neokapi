package contextnav

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRef(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Ref
	}{
		{"block:k1_abc", Ref{Kind: KindBlock, ID: "k1_abc"}},
		{"term:c-memory", Ref{Kind: KindConcept, ID: "c-memory"}},
		{"concept:c-memory", Ref{Kind: KindConcept, ID: "c-memory"}},
		{"point:support/docs", Ref{Kind: KindPoint, ID: "support/docs"}},
		{"point:", Ref{Kind: KindPoint}},
		{"decision:docs/a.md|p1|nb", Ref{Kind: KindDecision, ID: "docs/a.md|p1|nb"}},
		{"person:", Ref{Kind: KindPerson}},
		{" Voice:Fjordline ", Ref{Kind: KindVoice, ID: "Fjordline"}},
	} {
		got, err := ParseRef(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
	for _, bad := range []string{"k1_abc", "block:", "planet:mars", "collection:"} {
		_, err := ParseRef(bad)
		assert.Error(t, err, bad)
	}
}

func TestDecisionRefIDRoundTrips(t *testing.T) {
	for _, parts := range [][3]string{
		{"docs/a.md", "p1", "nb"},
		{"a|b", "c~d", "nb;tone=formal"},
		{"a", "b|c", "nb"},
	} {
		id := DecisionRefID(parts[0], parts[1], parts[2])
		d, u, v, err := ParseDecisionRefID(id)
		require.NoError(t, err, id)
		assert.Equal(t, parts, [3]string{d, u, v}, id)
	}
	assert.Equal(t, "docs/a.md|p1|nb", DecisionRefID("docs/a.md", "p1", "nb"), "an ordinary id reads plainly")
	assert.NotEqual(t, DecisionRefID("a|b", "c", "nb"), DecisionRefID("a", "b|c", "nb"))
}

func TestPointKey(t *testing.T) {
	assert.Equal(t, "", PointKey("", ""))
	assert.Equal(t, "support", PointKey("support", ""))
	assert.Equal(t, "docs", PointKey("", "docs"))
	assert.Equal(t, "support/docs", PointKey("support", "docs"))
}

func TestDistinctiveWordsTakesTheLongestOnce(t *testing.T) {
	got := distinctiveWords("Reuse comes from the content memory, the content memory!", 3)
	assert.Equal(t, []string{"content", "memory", "comes"}, got)
	assert.Empty(t, distinctiveWords("a an the", 3), "short words identify nothing")
}

func TestSnippetCapsLongText(t *testing.T) {
	long := ""
	for range 50 {
		long += "word "
	}
	s := snippet(long)
	assert.LessOrEqual(t, len([]rune(s)), snippetRunes)
	assert.Equal(t, "a b", snippet("  a \n b "))
}
