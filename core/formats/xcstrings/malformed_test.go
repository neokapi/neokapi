package xcstrings_test

import (
	"fmt"
	"testing"

	xcstrings "github.com/neokapi/neokapi/core/formats/xcstrings"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReadInvalidCatalog feeds malformed input and asserts that the read gives an
// error and does not panic.
func TestReadInvalidCatalog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
	}{
		{
			// Not JSON at all.
			name:  "non-json blob",
			input: "this is not json {[<",
		},
		{
			// Valid JSON, but the top-level value is an array and no object.
			name:  "json array not object",
			input: `["a", "b", "c"]`,
		},
		{
			// Valid JSON object, but truncated mid-value (unterminated string).
			name:  "truncated object",
			input: `{"sourceLanguage": "en", "strings": {"key`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			reader := xcstrings.NewReader()
			// Open should succeed (it only validates the document/reader);
			// the parse error surfaces during Read.
			require.NotPanics(t, func() {
				err := reader.Open(ctx, testutil.RawDocFromString(tt.input, model.LocaleEnglish))
				require.NoError(t, err)
			})
			defer reader.Close()

			var foundError bool
			require.NotPanics(t, func() {
				for result := range reader.Read(ctx) {
					if result.Error != nil {
						foundError = true
					}
				}
			})
			assert.True(t, foundError, "expected a clean error for malformed catalog input")
		})
	}
}

// A catalog with something else where an object or a value belongs is one Xcode
// does not open. The error names the string and what is wrong in it.
func TestReadNamesWhatIsWrongInAnEntry(t *testing.T) {
	for entry, want := range map[string]string{
		`[]`:                           "its entry is not an object",
		`null`:                         "its entry is not an object",
		`{"localizations":[]}`:         "localizations is not an object",
		`{"localizations":{"de":"x"}}`: "de is not an object",
		`{"localizations":{"de":{"stringUnit":"x"}}}`:                        "the stringUnit of de has no value",
		`{"localizations":{"de":{"stringUnit":{"state":"new"}}}}`:            "the stringUnit of de has no value",
		`{"localizations":{"de":{"variations":[]}}}`:                         "variations is not an object",
		`{"localizations":{"de":{"variations":{"plural":3}}}}`:               "plural is not an object",
		`{"localizations":{"de":{"variations":{"plural":{"other":"x"}}}}}`:   "de/other is not an object",
		`{"localizations":{"de":{"substitutions":{"n":{"variations":""}}}}}`: "variations is not an object",
	} {
		reader := xcstrings.NewReader()
		in := fmt.Sprintf(`{"sourceLanguage":"en","strings":{"a":{},"Hi there":%s},"version":"1.0"}`, entry)
		require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(in, model.LocaleEnglish)))
		var got error
		for res := range reader.Read(t.Context()) {
			if res.Error != nil {
				got = res.Error
			}
		}
		require.EqualError(t, got, `xcstrings: the string "Hi there": `+want, entry)
		require.NoError(t, reader.Close())
	}
}

// TestReadNilDocument verifies Open rejects a nil document without panicking.
func TestReadNilDocument(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := xcstrings.NewReader()
	err := reader.Open(ctx, nil)
	require.Error(t, err)
}

// TestReaderSignature asserts the reader advertises the .xcstrings extension and
// JSON MIME type for detection.
func TestReaderSignature(t *testing.T) {
	t.Parallel()
	reader := xcstrings.NewReader()
	sig := reader.Signature()
	assert.Contains(t, sig.Extensions, ".xcstrings")
	assert.Contains(t, sig.MIMETypes, "application/json")
}

// TestReaderMetadata asserts the reader's name and display name.
func TestReaderMetadata(t *testing.T) {
	t.Parallel()
	reader := xcstrings.NewReader()
	assert.Equal(t, "xcstrings", reader.Name())
	assert.Equal(t, "Apple String Catalog", reader.DisplayName())
}
