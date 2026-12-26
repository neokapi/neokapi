package output

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Somebody else may have named the folder, and the person who reads this
// decides what the project may run and copies the command from it.
func TestTrustOutputPrintsThePathAsText(t *testing.T) {
	const path = "/src/it's;id\n/kapi.yaml"
	const shown = `"/src/it's;id\n/kapi.yaml"`
	const quoted = `$'/src/it\x27s;id\x0a/kapi.yaml'`
	for _, tt := range []struct {
		name string
		out  interface{ FormatText(io.Writer) error }
		want []string
	}{
		{"declined", TrustShowOutput{Path: path, Status: TrustShowDeclined, Recorded: &TrustRecorded{}},
			[]string{shown + " runs no commands", "kapi trust revoke " + quoted + " withdraws it"}},
		{"undecided", TrustShowOutput{Path: path, Status: TrustShowUndecided, Sites: []TrustSite{{}}},
			[]string{shown + " runs commands", "or approve it now with kapi trust allow -p " + quoted + "\n"}},
		{"allowed", TrustAllowOutput{Path: path, Recorded: true},
			[]string{"Recorded: " + shown + " may run", "kapi trust revoke " + quoted + " withdraws it."}},
		{"not recorded", TrustAllowOutput{Path: path}, []string{"Nothing recorded for " + shown}},
		{"withdrawn", TrustRevokeOutput{Path: path, Removed: true}, []string{"recorded for " + shown}},
		{"nothing to withdraw", TrustRevokeOutput{Path: path}, []string{"No decision recorded for " + shown}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			require.NoError(t, tt.out.FormatText(&b))
			for _, want := range tt.want {
				assert.Contains(t, b.String(), want)
			}
		})
	}
}
