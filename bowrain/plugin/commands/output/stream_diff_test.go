package output

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamDiffOutput_FormatText(t *testing.T) {
	differ := StreamDiffOutput{
		Stream: "autumn", Parent: "main", Added: 2, Modified: 2, Removed: 1,
		Changes: []DiffChangeEntry{
			{ChangeType: "modified", Document: "tickets.md", Block: "title", Source: "Tickets and passes", Was: "Tickets"},
			{ChangeType: "added", Document: "tickets.md", Block: "title", Locale: "fr", Source: "Tickets and passes", Text: "Billets et abonnements"},
			{ChangeType: "modified", Document: "tickets.md", Block: "hours", Locale: "nb", Source: "Open daily", Text: "Åpent hver dag", Was: "Daglig åpent"},
			{ChangeType: "removed", Document: "tickets.md", Block: "old", Source: "Closed\x1b[2J on Mondays"},
			{ChangeType: "added", Document: "ui/en.json", Block: "icon", Source: " "},
		},
	}
	for _, tc := range []struct {
		name string
		out  func(StreamDiffOutput) StreamDiffOutput
		want string
	}{
		{"each difference under its document and its text", func(o StreamDiffOutput) StreamDiffOutput { return o }, `autumn compared with main: 5 differences (2 only in autumn, 2 different, 1 only in main)

tickets.md
  ~ Tickets and passes
      was: Tickets
      + fr  Billets et abonnements
    Open daily
      ~ nb  Åpent hver dag
          was: Daglig åpent
  - Closed [2J on Mondays

ui/en.json
  + (no words)
`},
		{"a long list says what it leaves out", func(o StreamDiffOutput) StreamDiffOutput { o.TextLimit = 1; return o }, `autumn compared with main: 5 differences (2 only in autumn, 2 different, 1 only in main)

tickets.md
  ~ Tickets and passes
      was: Tickets

4 more differences not shown. Add --all to list every one, or --json for the complete report.
`},
		{"no difference", func(StreamDiffOutput) StreamDiffOutput { return StreamDiffOutput{Stream: "autumn", Parent: "main"} }, "autumn has the same content as main.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			require.NoError(t, tc.out(differ).FormatText(&b))
			assert.Equal(t, tc.want, b.String())
		})
	}
}
