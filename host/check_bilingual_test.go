package host

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

// xliff2Fixture is an XLIFF 2 document with one unit per check family, in
// French. The size restriction on "limit" is the hard limit the XLIFF 2 reader
// reads from the Size and Length Restriction module, and "pending" has no
// translation yet.
const xliff2Fixture = `<?xml version="1.0" encoding="UTF-8"?>
<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" xmlns:slr="urn:oasis:names:tc:xliff:sizerestriction:2.0" version="2.0" srcLang="en" trgLang="fr">
  <file id="f1">
    <slr:profiles generalProfile="xliff:codepoints"/>
    <unit id="limit" slr:sizeRestriction="12">
      <segment>
        <source>Hello  there!</source>
        <target>Bonjour à vous tous et à toutes</target>
      </segment>
    </unit>
    <unit id="ph">
      <segment>
        <source>Open <ph id="1" equiv="{count}"/> files</source>
        <target>Ouvrir des fichiers</target>
      </segment>
    </unit>
    <unit id="words">
      <segment>
        <source>TODO log in to open the dashboard.</source>
        <target>TODO connectez-vous pour ouvrir le panneau.</target>
      </segment>
    </unit>
    <unit id="same">
      <segment>
        <source>Settings</source>
        <target>Settings</target>
      </segment>
    </unit>
    <unit id="pending">
      <segment>
        <source>Not translated yet</source>
      </segment>
    </unit>
  </file>
</xliff>
`

// findingsAt maps each rule the report holds to the blocks it is reported at.
func findingsAt(report check.Report) map[string][]string {
	out := map[string][]string{}
	for _, d := range report.Findings {
		out[d.Rule] = append(out[d.Rule], d.Location.Block)
	}
	return out
}

// TestCheckXLIFF2ChecksEachFamily checks an XLIFF 2 file the way `kapi check
// FILE` does. Its blocks were never read: a .xlf was handed to the XLIFF 1.2
// reader by its extension, which finds no <trans-unit> in an XLIFF 2 document,
// so every family checked nothing. Each family is held to the source and to
// the translation the file carries.
func TestCheckXLIFF2ChecksEachFamily(t *testing.T) {
	isolateCheckExecution(t)
	dir := t.TempDir()
	src := writeCheckInput(t, dir, "app.xlf", xliff2Fixture)
	store := filepath.Join(dir, "terms.db")
	writeNamedTermsStore(t, store,
		termtypes.Concept{ID: "dashboard", Terms: []termtypes.Term{
			{Text: "dashboard", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "tableau de bord", Locale: model.LocaleFrench, Status: model.TermPreferred},
		}},
		termtypes.Concept{ID: "sign-in", Terms: []termtypes.Term{
			{Text: "sign in", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "log in", Locale: model.LocaleEnglish, Status: model.TermForbidden},
		}},
	)
	voice := writeCheckInput(t, dir, "voice.yaml", "id: v\nname: V\nstyle:\n  prohibited_patterns:\n    - regex: '(?i)\\bopen the\\b'\n")

	cmd := executionCommand(t)
	cmd.Flags().StringSlice("forbid", []string{`\bTODO\b`}, "")
	cmd.Flags().String("termstore", store, "")
	cmd.Flags().String("profile-file", voice, "")
	report, err := (&App{SourceLang: "en"}).ComputeCheck(cmd, []string{src})
	require.NoError(t, err)
	assert.Equal(t, 5, report.Target.Blocks, "every unit is a block")
	assert.Equal(t, check.VerdictFailed, report.Verdict)

	at := findingsAt(report)
	for _, family := range []struct {
		name, rule string
		blocks     []string
	}{
		{"hygiene", "hygiene.double-spaces", []string{"f1/limit"}},
		// The size restriction holds the source and the translation (#4161).
		{"length", "length.max-chars-exceeded", []string{"f1/limit", "f1/limit"}},
		{"pattern", "pattern.forbidden-pattern", []string{"f1/words"}},
		{"terms on the source", "terms.vocabulary", []string{"f1/words"}},
		{"terms on the translation", "terms.terminology", []string{"f1/words"}},
		{"placeholder", "placeholder.placeholder", []string{"f1/ph"}},
		{"untranslated", "qa.target-same-as-source", []string{"f1/same"}},
	} {
		t.Run(family.name, func(t *testing.T) {
			assert.Equal(t, family.blocks, at[family.rule], "%s at %v", family.rule, at)
		})
	}
	t.Run("voice", func(t *testing.T) {
		var blocks []string
		for rule, at := range at {
			if strings.HasPrefix(rule, "voice.") {
				blocks = append(blocks, at...)
			}
		}
		assert.Equal(t, []string{"f1/words"}, blocks)
	})
	t.Run("length messages name the source and the translation", func(t *testing.T) {
		var messages []string
		for _, d := range report.Findings {
			if d.Rule == "length.max-chars-exceeded" {
				messages = append(messages, d.Message)
			}
		}
		require.Len(t, messages, 2)
		assert.Contains(t, messages[0], "Source has 13 characters")
		assert.Contains(t, messages[1], "Translation (fr) has 31 characters")
	})
	t.Run("a unit with no translation is pending work, not a finding", func(t *testing.T) {
		for _, d := range report.Findings {
			assert.NotEqual(t, "f1/pending", d.Location.Block, d.Rule)
		}
	})
	t.Run("every family ran on the file", func(t *testing.T) {
		ran := map[string]bool{}
		for _, run := range report.Execution.Analyzers {
			if run.Status == check.AnalyzerPassed || run.Status == check.AnalyzerFindings {
				ran[run.ID] = true
			}
		}
		for _, id := range []string{"hygiene", "length", "pattern", "terms", "voice.rules", "placeholder", "terms.target", "length.target", "checks.target"} {
			assert.True(t, ran[id], "%s ran", id)
		}
	})
}

// TestCheckBilingualFormatsCheckEachTranslation checks a file of each
// bilingual format with a translation that drops its source's placeholder and
// a unit with no translation. The source and every translation are checked,
// and the untranslated unit reports nothing.
func TestCheckBilingualFormatsCheckEachTranslation(t *testing.T) {
	for _, tc := range []struct {
		name, file, content string
		// locales are the translations the file carries.
		locales []string
	}{
		{
			name: "XLIFF 1.2", file: "app.xlf",
			content: `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="app" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="ph"><source>Open <x id="1" equiv-text="{count}"/>  files</source><target>Ouvrir des fichiers</target></trans-unit>
      <trans-unit id="pending"><source>Not translated yet</source></trans-unit>
    </body>
  </file>
</xliff>
`,
			locales: []string{"fr"},
		},
		{
			name: "XLIFF 2", file: "app.xliff",
			content: `<?xml version="1.0" encoding="UTF-8"?>
<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en" trgLang="fr">
  <file id="f1">
    <unit id="ph"><segment><source>Open <ph id="1" equiv="{count}"/>  files</source><target>Ouvrir des fichiers</target></segment></unit>
    <unit id="pending"><segment><source>Not translated yet</source></segment></unit>
  </file>
</xliff>
`,
			locales: []string{"fr"},
		},
		{
			name: "PO", file: "fr.po",
			content: "msgid \"\"\nmsgstr \"\"\n\"Language: fr\\n\"\n\n#, c-format\nmsgid \"Open %d  files\"\nmsgstr \"Ouvrir des fichiers\"\n\nmsgid \"Not translated yet\"\nmsgstr \"\"\n",
			locales: []string{"fr"},
		},
		{
			name: "TMX", file: "memory.tmx",
			content: `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4">
  <header creationtool="t" creationtoolversion="1" segtype="sentence" o-tmf="x" adminlang="en" srclang="en" datatype="plaintext"/>
  <body>
    <tu tuid="ph">
      <tuv xml:lang="en"><seg>Open <ph x="1">{count}</ph>  files</seg></tuv>
      <tuv xml:lang="fr"><seg>Ouvrir des fichiers</seg></tuv>
      <tuv xml:lang="de"><seg>Dateien öffnen</seg></tuv>
    </tu>
    <tu tuid="pending">
      <tuv xml:lang="en"><seg>Not translated yet</seg></tuv>
    </tu>
  </body>
</tmx>
`,
			locales: []string{"de", "fr"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCheckExecution(t)
			src := writeCheckInput(t, t.TempDir(), tc.file, tc.content)
			report, err := (&App{SourceLang: "en"}).ComputeCheck(executionCommand(t), []string{src})
			require.NoError(t, err)
			assert.Equal(t, 2, report.Target.Blocks)
			assert.Equal(t, check.VerdictFailed, report.Verdict)

			var hygiene int
			var dropped []string
			for _, d := range report.Findings {
				switch d.Rule {
				case "hygiene.double-spaces":
					hygiene++
				case "placeholder.placeholder":
					dropped = append(dropped, d.Message)
				}
			}
			assert.Equal(t, 1, hygiene, "the source is checked")
			require.Len(t, dropped, len(tc.locales), "each translation is checked: %v", dropped)
			for i, loc := range tc.locales {
				assert.Contains(t, dropped[i], "from the "+loc+" target")
			}

			var targets []string
			for _, run := range report.Execution.Analyzers {
				if run.ID == "placeholder" {
					targets = append(targets, run.ID)
				}
			}
			assert.Len(t, targets, len(tc.locales), "the placeholder analyzer ran once per translation")
		})
	}
}
