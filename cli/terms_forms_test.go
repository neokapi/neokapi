package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTermsBundle(t *testing.T, concepts []termtypes.Concept) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "glossary.terms.json")
	data, err := ktb.Marshal(ktb.FromConcepts(concepts))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
	return path
}

func runTermsCmd(t *testing.T, a *App, args ...string) (string, error) {
	t.Helper()
	t.Setenv("KAPI_NO_PROJECT", "1") // no upward walk into a real recipe
	root := NewTermsCmd(a)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestTermsValidate_WarnsAboutTargetTermsWithoutForms(t *testing.T) {
	path := writeTermsBundle(t, []termtypes.Concept{{ID: "alert", Terms: []termtypes.Term{
		{Text: "alert", Locale: "en", Status: model.TermPreferred},
		{Text: "varsel", Locale: "nb", Status: model.TermPreferred},
		{Text: "Alarm", Locale: "de", Status: model.TermPreferred, Forms: []string{"Alarme"}},
	}}})

	out, err := runTermsCmd(t, &App{}, "validate", path, "-s", "en")
	require.NoError(t, err, "warnings do not fail the command")
	assert.Contains(t, out, "VALID")
	assert.Contains(t, out, `alert nb "varsel": no forms declared in nb`)

	out, err = runTermsCmd(t, &App{}, "validate", path, "-s", "en", "--json")
	require.NoError(t, err)
	var res output.TermsValidateOutput
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.True(t, res.Valid)
	assert.Equal(t, 1, res.Concepts)
	require.Len(t, res.Problems, 1)
	assert.True(t, res.Problems[0].Warning)
}

// englishConcept is a concept whose rule asks for word and against each avoided word.
func englishConcept(word string, avoided ...string) termtypes.Concept {
	c := termtypes.Concept{ID: word, Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermPreferred}}}
	for _, w := range avoided {
		c.Terms = append(c.Terms, termtypes.Term{Text: w, Locale: "en", Status: model.TermForbidden})
	}
	return c
}

// One line covers the English terms with other forms, and --all lists each.
func TestTermsValidate_SummarizesEnglishForms(t *testing.T) {
	path := writeTermsBundle(t, []termtypes.Concept{englishConcept("guest", "client"), englishConcept("directory", "folder"), englishConcept("use", "utilize")})
	out, err := runTermsCmd(t, &App{}, "validate", path, "-s", "en")
	require.NoError(t, err, "a warning does not fail the command")
	assert.Contains(t, out, "(3 concepts)\n4 English terms have other forms that a check does not find: directory, folder, client and 1 more. Add them with: kapi terms expand --locale en\n")

	out, err = runTermsCmd(t, &App{}, "validate", path, "-s", "en", "--all")
	require.NoError(t, err)
	assert.Contains(t, out, "4 warning(s):\n")
	assert.Contains(t, out, `  - use en "utilize": a check does not find the other forms of this term: utilizes, utilized, utilizing`)
	assert.NotContains(t, out, "guests", "a check finds the plural of a word to write")
}

func TestTermsExpand_EnglishBySpelling(t *testing.T) {
	path := writeTermsBundle(t, []termtypes.Concept{englishConcept("guest", "client"), englishConcept("adult", "child"), englishConcept("simple")})
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	// No provider is configured, and none is needed.
	out, err := runTermsCmd(t, &App{}, "expand", path, "--locale", "en", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, out, "client                       + clients\n")
	assert.Contains(t, out, "guest                        + guests\n", "a fix writes it for clients")
	assert.Contains(t, out, "3 term(s) would gain forms")
	assert.Contains(t, out, "The spelling does not give the plural of child. A model can: kapi terms expand --locale en --provider <provider>\n")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	out, err = runTermsCmd(t, &App{}, "expand", path, "--locale", "en", "--json")
	require.NoError(t, err)
	var res output.TermsExpandOutput
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.True(t, res.Written)
	assert.Equal(t, []string{"child"}, res.Irregular)
	written, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(written), `"clients"`)

	// Nothing is left but the irregular word.
	out, err = runTermsCmd(t, &App{}, "expand", path, "--locale", "en")
	require.NoError(t, err)
	assert.Equal(t, "No terms to expand by their spelling.\nThe spelling does not give the plural of child. A model can: kapi terms expand --locale en --provider <provider>\n", out)

	_, err = runTermsCmd(t, &App{}, "expand", path, "--locale", "en", "--overwrite")
	require.ErrorContains(t, err, "give --provider")
}

func TestTermsValidate_FailsOnErrors(t *testing.T) {
	path := writeTermsBundle(t, []termtypes.Concept{{ID: "berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: "retired"}}}})
	out, err := runTermsCmd(t, &App{}, "validate", path, "-s", "en")
	require.ErrorIs(t, err, ErrSilentExit)
	assert.Contains(t, out, "INVALID")
	assert.Contains(t, out, `unknown status "retired"`)
}

func TestTermsExpand_NothingToAskNeedsNoModel(t *testing.T) {
	path := writeTermsBundle(t, []termtypes.Concept{{ID: "alert", Terms: []termtypes.Term{
		{Text: "alert", Locale: "en"},
		{Text: "varsel", Locale: "nb", Forms: []string{"varsler"}},
	}}})
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	// No provider is configured: a run with every target term already expanded
	// must finish without building one.
	out, err := runTermsCmd(t, &App{}, "expand", path, "-s", "en")
	require.NoError(t, err)
	assert.Contains(t, out, "No terms to expand")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	_, err = runTermsCmd(t, &App{}, "expand", filepath.Join(t.TempDir(), "terms.csv"))
	assert.ErrorContains(t, err, "is not a terms bundle")
}
