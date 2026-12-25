package tmx_test

import (
	"bytes"
	"fmt"
	"os"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/tmx"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func snippetRoundtripWithSkeleton(t *testing.T, input string) string {
	t.Helper()
	ctx := t.Context()

	reader := tmx.NewReader()
	writer := tmx.NewWriter()

	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)

	err = reader.Open(ctx, testutil.RawDocFromString(input, model.LocaleEnglish))
	require.NoError(t, err)
	parts := testutil.CollectParts(t, reader.Read(ctx))
	reader.Close()

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))

	ch := testutil.PartsToChannel(parts)
	require.NoError(t, writer.Write(ctx, ch))
	writer.Close()

	return buf.String()
}

func TestSkeletonStore_ByteExact_SimpleTMX(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header creationtool="test" srclang="en" datatype="plaintext"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg>Hello World</seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	output := snippetRoundtripWithSkeleton(t, input)
	assert.Equal(t, input, output, "simple TMX roundtrip should be byte-exact")
}

func TestSkeletonStore_ByteExact_BilingualTMX(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header creationtool="neokapi" creationtoolversion="1.0" segtype="sentence" o-tmf="unknown" adminlang="en" srclang="en" datatype="plaintext"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg>Hello World</seg>
      </tuv>
      <tuv xml:lang="fr">
        <seg>Bonjour le monde</seg>
      </tuv>
    </tu>
    <tu tuid="tu2">
      <tuv xml:lang="en">
        <seg>Goodbye</seg>
      </tuv>
      <tuv xml:lang="fr">
        <seg>Au revoir</seg>
      </tuv>
      <tuv xml:lang="de">
        <seg>Auf Wiedersehen</seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	output := snippetRoundtripWithSkeleton(t, input)
	assert.Equal(t, input, output, "bilingual TMX roundtrip should be byte-exact")
}

func TestSkeletonStore_ByteExact_SimpleFile(t *testing.T) {
	data, err := os.ReadFile("testdata/simple.tmx")
	require.NoError(t, err)
	input := string(data)
	output := snippetRoundtripWithSkeleton(t, input)
	assert.Equal(t, input, output, "simple.tmx file roundtrip should be byte-exact")
}

func TestSkeletonStore_ByteExact_EmptySeg(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header srclang="en"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg></seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	output := snippetRoundtripWithSkeleton(t, input)
	assert.Equal(t, input, output, "TMX with empty seg should be byte-exact")
}

func TestSkeletonStore_WithTranslation(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header srclang="en" datatype="plaintext"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg>Hello</seg>
      </tuv>
      <tuv xml:lang="fr">
        <seg>Bonjour</seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	ctx := t.Context()

	reader := tmx.NewReader()
	writer := tmx.NewWriter()

	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)

	err = reader.Open(ctx, testutil.RawDocFromString(input, model.LocaleEnglish))
	require.NoError(t, err)
	parts := testutil.CollectParts(t, reader.Read(ctx))
	reader.Close()

	// Modify the French translation
	for _, p := range parts {
		if p.Type == model.PartBlock {
			b := p.Resource.(*model.Block)
			if b.SourceText() == "Hello" {
				b.SetTargetRuns(model.LocaleID("fr"), []model.Run{{Text: &model.TextRun{Text: "Salut"}}})
			}
		}
	}

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))

	ch := testutil.PartsToChannel(parts)
	require.NoError(t, writer.Write(ctx, ch))
	writer.Close()

	expected := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header srclang="en" datatype="plaintext"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg>Hello</seg>
      </tuv>
      <tuv xml:lang="fr">
        <seg>Salut</seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	assert.Equal(t, expected, buf.String())
}

func TestSkeletonStore_WithTranslation_Escaping(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header srclang="en"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg>Hello</seg>
      </tuv>
      <tuv xml:lang="fr">
        <seg>Bonjour</seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	ctx := t.Context()

	reader := tmx.NewReader()
	writer := tmx.NewWriter()

	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)

	err = reader.Open(ctx, testutil.RawDocFromString(input, model.LocaleEnglish))
	require.NoError(t, err)
	parts := testutil.CollectParts(t, reader.Read(ctx))
	reader.Close()

	// Set a translation with XML special characters
	for _, p := range parts {
		if p.Type == model.PartBlock {
			b := p.Resource.(*model.Block)
			b.SetTargetRuns(model.LocaleID("fr"), []model.Run{{Text: &model.TextRun{Text: "A & B < C"}}})
		}
	}

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))

	ch := testutil.PartsToChannel(parts)
	require.NoError(t, writer.Write(ctx, ch))
	writer.Close()

	assert.Contains(t, buf.String(), "<seg>A &amp; B &lt; C</seg>")
}

func TestSkeletonStore_ByteExact_XmlEntities(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header srclang="en"/>
  <body>
    <tu tuid="tu1">
      <tuv xml:lang="en">
        <seg>A &amp; B &lt; C</seg>
      </tuv>
    </tu>
  </body>
</tmx>
`
	output := snippetRoundtripWithSkeleton(t, input)
	assert.Equal(t, input, output, "TMX with XML entities should be byte-exact")
}

// A unit gets a tuv for each language it has none of, in the order of their
// codes, and a language the file spells another way isn't one of them.
func TestSkeletonStore_AddsLanguagesInOrder(t *testing.T) {
	const unit = `<tmx version="1.4"><header srclang="en"/><body><tu><tuv xml:lang="en"><seg>Hello</seg></tuv><tuv xml:lang="fr_FR"><seg>Bonjour</seg></tuv>%s</tu></body></tmx>`
	for range 10 {
		reader, writer := tmx.NewReader(), tmx.NewWriter()
		store, err := format.NewSkeletonStore()
		require.NoError(t, err)
		defer store.Close()
		reader.SetSkeletonStore(store)
		writer.SetSkeletonStore(store)
		require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(fmt.Sprintf(unit, ""), model.LocaleEnglish)))
		parts := testutil.CollectParts(t, reader.Read(t.Context()))
		reader.Close()
		for _, b := range testutil.FilterBlocks(parts) {
			for language, words := range map[model.LocaleID]string{"nb": "Hei", "de": "Hallo", "es": "Hola", "da": "Hej"} {
				b.SetTargetRuns(language, []model.Run{model.TextR(words)})
			}
		}
		var buf bytes.Buffer
		require.NoError(t, writer.SetOutputWriter(&buf))
		require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
		writer.Close()
		assert.Equal(t, fmt.Sprintf(unit, `<tuv xml:lang="da"><seg>Hej</seg></tuv><tuv xml:lang="de"><seg>Hallo</seg></tuv><tuv xml:lang="es"><seg>Hola</seg></tuv><tuv xml:lang="nb"><seg>Hei</seg></tuv>`), buf.String())
	}
}

// Each variant of a unit keeps its own text: an empty one stays empty, and so
// does each further one in a language the unit has already.
func TestSkeletonStore_KeepsEveryVariant(t *testing.T) {
	const doc = `<tmx version="1.4"><header srclang="%s"/><body>` +
		`<tu tuid="1"><tuv xml:lang="en"><seg>%s</seg></tuv>%s</tu>` +
		`</body></tmx>`
	for name, tc := range map[string]struct {
		variants string
		targets  map[model.LocaleID]string
	}{
		"empty":            {`<tuv xml:lang="de"><seg></seg></tuv><tuv xml:lang="fr"><seg>Bonjour</seg></tuv>`, map[model.LocaleID]string{"de": "", "fr": "Bonjour"}},
		"empty tag":        {`<tuv xml:lang="de"><seg /></tuv>`, map[model.LocaleID]string{"de": ""}},
		"spaced end tag":   {`<tuv xml:lang="de"><seg>Hallo</seg ></tuv>`, map[model.LocaleID]string{"de": "Hallo"}},
		"two in one":       {`<tuv xml:lang="de"><seg>Hallo</seg></tuv><tuv xml:lang="DE"><seg>Guten Tag</seg></tuv>`, map[model.LocaleID]string{"de": "Hallo"}},
		"source region":    {`<tuv xml:lang="en-GB"><seg>Hullo</seg></tuv>`, map[model.LocaleID]string{"en-GB": "Hullo"}},
		"second source":    {`<tuv xml:lang="en"><seg>Hi</seg></tuv><tuv xml:lang="de"><seg>Hallo</seg></tuv>`, map[model.LocaleID]string{"de": "Hallo"}},
		"without language": {`<tuv><seg>Bonjour</seg></tuv>`, nil},
	} {
		for _, srclang := range []string{"en", "*all*"} {
			t.Run(name+" "+srclang, func(t *testing.T) {
				reader, writer := tmx.NewReader(), tmx.NewWriter()
				store, err := format.NewSkeletonStore()
				require.NoError(t, err)
				defer store.Close()
				reader.SetSkeletonStore(store)
				writer.SetSkeletonStore(store)
				require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(fmt.Sprintf(doc, srclang, "Hello", tc.variants), model.LocaleEnglish)))
				parts := testutil.CollectParts(t, reader.Read(t.Context()))
				reader.Close()
				block := testutil.FilterBlocks(parts)[0]
				assert.Equal(t, "Hello", block.SourceText())
				assert.Len(t, block.TargetLocales(), len(tc.targets))
				for loc, want := range tc.targets {
					assert.Equal(t, want, block.TargetText(loc), loc)
				}
				block.SetSourceRuns([]model.Run{model.TextR("Hello there")})

				var buf bytes.Buffer
				require.NoError(t, writer.SetOutputWriter(&buf))
				require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
				writer.Close()
				assert.Equal(t, fmt.Sprintf(doc, srclang, "Hello there", tc.variants), buf.String())
			})
		}
	}
}

// A translation goes into the empty segment the unit has for its language, and
// a removed one leaves an empty segment.
func TestSkeletonStore_FillsAndEmptiesASegment(t *testing.T) {
	const doc = `<tmx version="1.4"><header srclang="en"/><body><tu><tuv xml:lang="en"><seg>Hello</seg></tuv><tuv xml:lang="de">%s</tuv><tuv xml:lang="fr">%s</tuv></tu></body></tmx>`
	reader, writer := tmx.NewReader(), tmx.NewWriter()
	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(fmt.Sprintf(doc, `<seg/>`, `<seg>Bonjour</seg>`), model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	reader.Close()
	block := testutil.FilterBlocks(parts)[0]
	block.SetTargetRuns("de", []model.Run{model.TextR("Hallo")})
	block.RemoveEdition(model.Variant("fr"))

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	writer.Close()
	assert.Equal(t, fmt.Sprintf(doc, `<seg>Hallo</seg>`, `<seg></seg>`), buf.String())
}
