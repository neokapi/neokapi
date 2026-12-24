package cli

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/host"
)

// A suggested change to a voice is accepted or left, and one that cannot be
// accepted says why and asks again.
func TestAskRuleAboutAVoice(t *testing.T) {
	tests := []struct {
		name, refused, typed, want string
	}{
		{"a change that can be accepted", "", "l\n", "k accept, n leave the voice as it is, l later, q quit"},
		{"a change that cannot", "It came without its full text.", "k\nl\n", "n leave the voice as it is, l later, q quit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := host.RuleDecision{
				ID: "0wrdc6tg5z00000000000000", Short: "0wrdc6tg5z", Kind: host.RuleDecisionVoice,
				Question: `Accept this change to the voice "Docs"?`,
				Voice:    &rulesview.VoiceQuestion{Name: "Docs", Refused: tt.refused},
			}
			var out bytes.Buffer
			var tally rulesTally
			in := bufio.NewReader(strings.NewReader(tt.typed))
			require.NoError(t, askRule(&out, in, &App{}, nil, "", &host.RulesDecideView{}, d, "", &tally))
			assert.Contains(t, out.String(), "\n"+tt.want)
			assert.NotContains(t, out.String(), "not a rule")
			assert.Equal(t, rulesTally{later: 1}, tally)
			if tt.refused != "" {
				assert.Contains(t, out.String(), "  "+tt.refused+"\n")
				assert.NotContains(t, out.String(), "k accept")
			}
		})
	}
}
