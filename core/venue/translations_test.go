package venue

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
)

// A translation arrives as it was sent, with its codes, its plural forms and
// the source text it stands beside.
func TestTranslationRoundTrip(t *testing.T) {
	for name, edition := range map[string]model.Edition{
		"text": {Runs: []model.Run{{Text: &model.TextRun{Text: "Hei"}}}, Derived: &model.Derivation{Rev: "r:1"}},
		"codes": {Runs: []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "**"}},
			{Text: &model.TextRun{Text: "Hei "}},
			{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "**"}},
			{Ph: &model.PlaceholderRun{ID: "2", Type: "code:variable", Data: "{name}", Equiv: "{name}"}},
		}, Status: model.Status(model.TargetStatusEstablished)},
		"plural": {Runs: []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne: {{Text: &model.TextRun{Text: "én"}}}, model.PluralOther: {{Text: &model.TextRun{Text: "flere"}}},
		}}}}},
		"empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			want := FileTranslation{Item: "en/app.json", Unit: "u-1", Key: model.EditionKey{Locale: "nb", Tone: "formal"}, Edition: edition}
			sent, err := TranslationToProto(want)
			require.NoError(t, err)
			raw, err := proto.Marshal(sent)
			require.NoError(t, err)
			var got pb.SyncTranslation
			require.NoError(t, proto.Unmarshal(raw, &got))
			back, err := ProtoToTranslation(&got)
			require.NoError(t, err)
			assert.Equal(t, want, back)
		})
	}
}

// A translation that names no document, no text or no language has nowhere to
// land.
func TestProtoToTranslation_Refuses(t *testing.T) {
	for name, p := range map[string]*pb.SyncTranslation{
		"no item":     {Unit: "u-1", Variant: "nb"},
		"no unit":     {ItemName: "a.json", Variant: "nb"},
		"no language": {ItemName: "a.json", Unit: "u-1"},
		"nothing":     nil,
	} {
		_, err := ProtoToTranslation(p)
		assert.Error(t, err, name)
	}
}

func TestStretches(t *testing.T) {
	for _, tc := range []struct{ positions, want []int }{
		{nil, nil},
		{[]int{4}, []int{4, 4}},
		{[]int{0, 1, 2, 5, 7, 8}, []int{0, 2, 5, 5, 7, 8}},
	} {
		got := Stretches(tc.positions)
		assert.Equal(t, tc.want, got)
		for p := range 10 {
			var held bool
			for _, q := range tc.positions {
				held = held || p == q
			}
			assert.Equal(t, held, inStretches(got, p), "%v holds %d", got, p)
		}
	}
}

// What a tree says of gaps travels as JSON, and a tree that says nothing has no
// such field: an older producer reads the tree it always read.
func TestTreeItemLacksOnTheWire(t *testing.T) {
	raw, err := json.Marshal(TreeItem{Path: "a.json", Keys: []string{"x", "y"}, Lacks: map[string][]int{"nb": {0, 1}}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"lacks":{"nb":[0,1]}`)
	raw, err = json.Marshal(TreeItem{Path: "a.json"})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "lacks")
}

func TestPushTranslations_Empty(t *testing.T) {
	var none *PushTranslations
	assert.True(t, none.Empty())
	assert.True(t, (&PushTranslations{Taken: map[string]int{}, Refused: map[string]int{}}).Empty())
	assert.False(t, (&PushTranslations{Refused: map[string]int{"fr": 1}}).Empty())
	assert.False(t, PushParts{Translations: &PushTranslations{Taken: map[string]int{"fr": 1}}}.Empty())
	assert.Equal(t, 5, CountTranslations(map[string]int{"fr": 2, "nb": 3}))
}
