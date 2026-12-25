package schema

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAssetSize(t *testing.T) {
	for text, want := range map[string]int64{
		"100MB": 100_000_000, "5 mb": 5_000_000, "1.5GB": 1_500_000_000, "250kB": 250_000, "2MiB": 2 << 20, "1 GiB": 1 << 30,
		"3M": 3_000_000, "900": 900, "900 B": 900, " 7 KB ": 7_000,
	} {
		got, err := ParseAssetSize(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, got, text)
	}
	for _, text := range []string{"", "MB", "5 potatoes", "-5MB", "5,5MB", "1e9", "0", "0MB", "0.1", "99999999999999999GB", "NaN", "5MB 6MB"} {
		_, err := ParseAssetSize(text)
		assert.Error(t, err, text)
	}
}

func TestAssetsSpec_Validate(t *testing.T) {
	for name, tc := range map[string]struct {
		spec *AssetsSpec
		ok   bool
	}{
		"none":              {nil, true},
		"patterns":          {&AssetsSpec{Exclude: []string{"*.png", "ppt/media/**", "{a,b}.mp4"}, MaxSize: "5MB"}, true},
		"an open bracket":   {&AssetsSpec{Exclude: []string{"*.png", "[a"}}, false},
		"an empty pattern":  {&AssetsSpec{Exclude: []string{""}}, false},
		"a size of nothing": {&AssetsSpec{MaxSize: "0"}, false},
		"no size":           {&AssetsSpec{MaxSize: "small"}, false},
	} {
		assert.Equal(t, tc.ok, tc.spec.Validate() == nil, name)
	}
}
