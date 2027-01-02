package output

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
)

func TestPushOutput_Merges(t *testing.T) {
	unit := func(item, key string) venue.MergedUnit { return venue.MergedUnit{Item: item, Unit: key} }
	conflict := func(item, key, field string) venue.ConflictUnit {
		return venue.ConflictUnit{MergedUnit: unit(item, key), ID: "c-" + key, Field: field}
	}
	for name, tc := range map[string]struct {
		in   *venue.PushMerges
		want string
	}{
		"none": {},
		"one correction": {
			in: &venue.PushMerges{Kept: 1, KeptUnits: []venue.MergedUnit{unit("guide.md", "u1")}},
			want: "Kept 1 original that somebody corrected on the server: guide.md\n" +
				"  Your file still has the earlier text. Make the correction there too\n",
		},
		"several corrections name each file once": {
			in: &venue.PushMerges{Kept: 3, KeptUnits: []venue.MergedUnit{unit("guide.md", "u1"), unit("guide.md", "u2"), unit("app.json", "u3")}},
			want: "Kept 3 originals that somebody corrected on the server: guide.md, app.json\n" +
				"  Your files still have the earlier texts. Make the corrections there too\n",
		},
		"a conflict": {
			in: &venue.PushMerges{Conflicts: 1, ConflictUnits: []venue.ConflictUnit{conflict("app.json", "u1", "source")}},
			want: "1 original was changed on the server and in your files: app.json\n" +
				"  The server keeps its text until somebody decides under Conflicts in Review\n",
		},
		"a changed and a removed block": {
			in: &venue.PushMerges{Conflicts: 3, ConflictUnits: []venue.ConflictUnit{
				conflict("app.json", "u1", "source"), conflict("guide.md", "u2", "source"), conflict("old.md", "u3", "removed")}},
			want: "2 originals were changed on the server and in your files: app.json, guide.md\n" +
				"Kept 1 block that is no longer in your files, because somebody corrected the text on the server: old.md\n" +
				"  The server keeps its text until somebody decides under Conflicts in Review\n",
		},
		"more blocks than the server lists": {
			in: &venue.PushMerges{Kept: 1200, KeptUnits: []venue.MergedUnit{unit("guide.md", "u1")}},
			want: "Kept 1200 originals that somebody corrected on the server: guide.md and others\n" +
				"  Your files still have the earlier texts. Make the corrections there too\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			require.NoError(t, PushOutput{Ingest: "applied", Merges: tc.in}.FormatText(&out))
			_, after, _ := strings.Cut(out.String(), "\n")
			assert.Equal(t, tc.want, after)
		})
	}
	raw, err := json.Marshal(PushOutput{Merges: &venue.PushMerges{Kept: 1, KeptUnits: []venue.MergedUnit{unit("guide.md", "u1")}}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"merges":{"kept":1,"kept_units":[{"item":"guide.md","unit":"u1"}]}`)
	raw, err = json.Marshal(PushOutput{})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "merges")
}
