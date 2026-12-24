package xml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/spec"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// The reader puts a reference to a block in place of a translatable attribute
// value, between two characters XML 1.0 forbids. A comment can hold them all
// the same. Inside text the writer refuses them as it refuses any character no
// XML document can hold, and it never puts another block's text there.
// Outside text the comment is written as it is.
func TestReferenceCharactersOfTheDocument(t *testing.T) {
	const ref = "\x01REF:tu1\x02"
	write := func(t *testing.T, doc string) (string, error) {
		t.Helper()
		reader, writer := NewReader(), NewWriter()
		store, err := format.NewWiredSkeleton(reader, writer)
		require.NoError(t, err)
		defer store.Close()
		parts, err := spec.ReadParts(reader, []byte(doc))
		require.NoError(t, err)
		out, err := spec.WriteParts(writer, parts, []byte(doc))
		return string(out), err
	}
	for name, doc := range map[string]string{
		"comment":                "<doc><p>one <!--" + ref + "--> two</p><p>three</p></doc>",
		"processing instruction": "<doc><p>one <?x " + ref + "?> two</p><p>three</p></doc>",
		"two paragraphs":         "<doc><p>one <!--\x01REF:tu2\x02--> two</p><p>three <!--" + ref + "--></p></doc>",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := write(t, doc)
			var charErr *xmlesc.UnrepresentableCharError
			require.ErrorAs(t, err, &charErr)
			assert.Equal(t, '\x01', charErr.Rune)
		})
	}
	t.Run("outside text", func(t *testing.T) {
		doc := "<doc><p>one two</p><!--" + ref + "--><p>three</p></doc>"
		out, err := write(t, doc)
		require.NoError(t, err)
		assert.Equal(t, doc, out)
	})
}
