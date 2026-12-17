package po_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/formats/po"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReadMalformed checks that the reader recovers from damaged entries
// or signals an error through Open or PartResult.Error. Neither path may panic.
func TestReadMalformed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
	}{
		{
			// msgid value opens a quote that is never closed. unquotePO
			// treats a string lacking its trailing quote as a literal,
			// so the entry is parsed best-effort without panicking.
			name:  "truncated msgid quote",
			input: "msgid \"hello\nmsgstr \"bonjour\"\n",
		},
		{
			// msgstr opens a quote with no closing quote at all.
			name:  "truncated msgstr quote",
			input: "msgid \"key\"\nmsgstr \"unterminated\n",
		},
		{
			// The file ends inside a continuation line.
			name:  "unterminated multiline string",
			input: "msgid \"\"\n\"line one\\n\"\n\"line two with no close\nmsgstr \"x\"\n",
		},
		{
			// A bare quote continuation with no preceding keyword line:
			// currentField is fieldNone and current may be nil, so the
			// continuation must be ignored rather than dereferenced.
			name:  "dangling continuation line",
			input: "\"orphaned continuation\"\nmsgid \"k\"\nmsgstr \"v\"\n",
		},
		{
			name:  "lone msgstr open bracket no index",
			input: "msgid \"k\"\nmsgstr[\n",
		},
		{
			name:  "msgstr bracket non-numeric index",
			input: "msgid \"k\"\nmsgid_plural \"ks\"\nmsgstr[x] \"v\"\n",
		},
		{
			// There is no keyword to start an entry.
			name:  "garbage text",
			input: "definitely not a po file :: {[<>]} \x07\n\tmore junk\n",
		},
		{
			// A header declaring a plural-forms expression the reader cannot
			// fully parse, followed by a plural entry.
			name:  "broken plural-forms header",
			input: "msgid \"\"\nmsgstr \"Plural-Forms: nplurals=; plural=(\\n\"\n\nmsgid \"k\"\nmsgid_plural \"ks\"\nmsgstr[0] \"a\"\n",
		},
		{
			// Open and Read must accept an empty file.
			name:  "empty input",
			input: "",
		},
		{
			// Only whitespace.
			name:  "whitespace only",
			input: "   \n\t\n   \n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			reader := po.NewReader()

			var openErr error
			require.NotPanics(t, func() {
				openErr = reader.Open(ctx, testutil.RawDocFromString(tt.input, model.LocaleEnglish))
			})
			t.Cleanup(func() { reader.Close() })

			// If Open failed, there is no channel to drain.
			if openErr != nil {
				return
			}

			// Draining must never panic, and any error must surface on the
			// channel (PartResult.Error) rather than being swallowed.
			require.NotPanics(t, func() {
				for result := range reader.Read(ctx) {
					if result.Error != nil {
						// An error here is acceptable; the point is that it is
						// surfaced, not hidden. Stop once we see one.
						return
					}
				}
			})
		})
	}
}

// TestReadGarbageBinary feeds raw binary/garbage bytes (including a NUL byte
// and high bytes that defeat UTF-8 detection). Either Open rejects the input
// while transcoding, or Read drains cleanly. Neither may panic.
func TestReadGarbageBinary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := po.NewReader()

	// Bytes that are not valid UTF-8 and contain a NUL and control bytes.
	garbage := []byte{0x00, 0xFF, 0xFE, 0x01, 'm', 's', 'g', 'i', 'd', 0x00, 0x80, 0x90, '\n', 0xC0, 0xC1}
	doc := testutil.RawDocFromReader(bytes.NewReader(garbage), "test://garbage", model.LocaleEnglish)

	var openErr error
	require.NotPanics(t, func() {
		openErr = reader.Open(ctx, doc)
	})
	t.Cleanup(func() { reader.Close() })
	if openErr != nil {
		// Open reported a transcoding error.
		return
	}

	require.NotPanics(t, func() {
		for result := range reader.Read(ctx) {
			if result.Error != nil {
				return
			}
		}
	})
}

// TestReadNilReader verifies Open rejects a document whose Reader is nil
// (a RawDocument missing its underlying stream) without panicking.
func TestReadNilReader(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := po.NewReader()
	doc := &model.RawDocument{
		URI:          "test://no-reader",
		SourceLocale: model.LocaleEnglish,
		Encoding:     "UTF-8",
		Reader:       nil,
	}
	var err error
	require.NotPanics(t, func() {
		err = reader.Open(ctx, doc)
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "po:")
}

func TestMalformedPluralIndexKeepsValidTranslations(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"msgstr[x]", "msgstr[0x]", "msgstr[]", "msgstr[", "msgstr[-0]", "msgstr[999999999999999999999]"} {
		t.Run(field, func(t *testing.T) {
			input := `msgid ""
msgstr ""
"Language: fr\n"

msgid "cat"
msgid_plural "cats"
msgstr[0] "chat"
` + field + ` "invalid"
" continuation"
msgstr[1] "chats"
`
			blocks := translatableBlocks(readDefault(t, input))
			require.Len(t, blocks, 2)
			assert.Equal(t, "chat", blocks[0].TargetText(model.LocaleFrench))
			assert.Equal(t, "chats", blocks[1].TargetText(model.LocaleFrench))
			assert.Equal(t, input, skeletonRoundtrip(t, input))

			var targets []string
			output := noLocaleRoundtrip(t, input, func(b *model.Block) {
				targets = append(targets, b.TargetText(model.LocaleFrench))
				if b.Properties["plural-form"] == "singular" {
					b.SetTargetText(model.LocaleFrench, "un chat")
				}
			})
			assert.Equal(t, []string{"chat", "chats"}, targets)
			assert.Equal(t, strings.Replace(input, `msgstr[0] "chat"`, `msgstr[0] "un chat"`, 1), output)
		})
	}
}
