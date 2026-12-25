package xcstrings_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	xcstrings "github.com/neokapi/neokapi/core/formats/xcstrings"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/require"
)

// fuzzRead reads a catalog, and reports whether it is one.
func fuzzRead(t *testing.T, data []byte) ([]*model.Part, bool) {
	reader := xcstrings.NewReader()
	defer reader.Close()
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(string(data), model.LocaleEnglish)))
	var parts []*model.Part
	ok := true
	for res := range reader.Read(t.Context()) {
		if res.Error != nil {
			ok = false
			continue
		}
		parts = append(parts, res.Part)
	}
	return parts, ok
}

func fuzzWrite(t *testing.T, parts []*model.Part) ([]byte, error) {
	ch := make(chan *model.Part, len(parts))
	for _, p := range parts {
		ch <- p
	}
	close(ch)
	var out bytes.Buffer
	w := xcstrings.NewWriter()
	require.NoError(t, w.SetOutputWriter(&out))
	err := w.Write(t.Context(), ch)
	return out.Bytes(), err
}

// FuzzTranslateXCStrings writes any catalog back byte for byte, and then with a
// translation of every text into one more language. The writer refuses the
// translation or the catalog holds it.
func FuzzTranslateXCStrings(f *testing.F) {
	for _, dir := range []string{"testdata", filepath.Join("testdata", "corpus")} {
		files, err := filepath.Glob(filepath.Join(dir, "*.xcstrings"))
		require.NoError(f, err)
		for _, name := range files {
			if data, err := os.ReadFile(name); err == nil && len(data) < 8<<10 {
				f.Add(data)
			}
		}
	}
	f.Add([]byte(untouched))
	f.Add([]byte(`{"strings":{"a":{"localizations":{"fr":{"variations":{"device":{"mac":{"variations":{"plural":{"one":{"stringUnit":{"value":"x"}}}}}}}},"en":null}}}}`))

	// A repeated key where the first entry has no text, and bytes that are no
	// UTF-8 in front of a quote.
	f.Add([]byte(`{"strings":{"":{},"":{"localizations":{"fr":{"stringUnit":{"value":"x"}}}}}}`))
	f.Add([]byte("{\"strings\":{\"a\":{\"dev\xea\":{\"b\":\"c\"}}}}"))

	f.Fuzz(func(t *testing.T, data []byte) {
		parts, ok := fuzzRead(t, data)
		if !ok {
			return
		}
		same, err := fuzzWrite(t, parts)
		require.NoError(t, err)
		require.Equal(t, string(data), string(same))

		const lang = model.LocaleID("nb")
		given := map[string]int{}
		for _, b := range testutil.FilterBlocks(parts) {
			if b.Translatable {
				b.SetTargetText(lang, "Hei")
				given[b.Name]++
			}
		}
		out, err := fuzzWrite(t, parts)
		if err != nil {
			return
		}
		again, ok := fuzzRead(t, out)
		require.True(t, ok, "%s", out)
		for _, b := range testutil.FilterBlocks(again) {
			if given[b.Name] == 1 {
				require.Equal(t, "Hei", b.TargetText(lang), "%s\n%s", b.Name, out)
				given[b.Name]--
			}
		}
		for name, left := range given {
			require.NotEqual(t, 1, left, "%s is not in the file\n%s", name, out)
		}
	})
}
