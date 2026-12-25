package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/connector"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// The tests here take a document the whole way: a repository's file is fetched
// into the project, translated there, and delivered into the repository as it
// stands by then. A directory stands for the repository. The git and pull
// request half of a delivery is tested in bowrain/connector.

// directoryForge is a repository connector over a directory.
type directoryForge struct {
	*connector.FileConnector
	id string
}

func (d directoryForge) ID() string { return d.id }

// deliveryProject is a project with one or more repositories bound to it. It
// ships every committed translation, and French only.
type deliveryProject struct {
	*Server
	repos map[string]string
}

// newDeliveryProject binds a repository of each name to one project.
func newDeliveryProject(t *testing.T, repos ...string) deliveryProject {
	t.Helper()
	s, _ := newForgeTestServer(t, "stub", "elsewhere", "s3cret")
	require.NoError(t, s.ConnectorConfigStore.Delete(t.Context(), "ws1", "stub"))
	return deliveryProjectOn(t, s, repos...)
}

// deliveryProjectOn creates the project on a server that has none.
func deliveryProjectOn(t *testing.T, s *Server, repos ...string) deliveryProject {
	t.Helper()
	p := deliveryProject{Server: s, repos: map[string]string{}}
	formatReg := registry.NewFormatRegistry()
	formats.RegisterAll(formatReg)
	s.ConnectorReg.Register("forge", venueconn.CategoryCode, func(config map[string]string) (platconn.IntegrationConnector, error) {
		c, err := connector.NewFileConnector(formatReg, map[string]string{"path": p.repos[config["id"]]})
		if err != nil {
			return nil, err
		}
		return directoryForge{c, config["id"]}, nil
	})
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "proj1", Name: "Site", DefaultSourceLanguage: "en", WorkspaceID: "ws1",
		TargetLanguages: []model.LocaleID{"fr"}, Properties: map[string]string{"workflow_enabled": "false"},
	}))
	for _, id := range repos {
		p.repos[id] = t.TempDir()
		_, err := s.ConnectorConfigStore.Upsert(t.Context(), &bstore.ConnectorConfig{
			ID: id, WorkspaceID: "ws1", Type: "forge", Name: id,
			Config: map[string]string{"id": id, "repo": "https://github.com/acme/" + id + ".git", "project_id": "proj1"},
		})
		require.NoError(t, err)
		_, err = s.Services.Connector.AddConnector("ws1", "forge", map[string]string{"id": id})
		require.NoError(t, err)
	}
	return p
}

func (p deliveryProject) write(t *testing.T, repo, path, body string) {
	t.Helper()
	file := filepath.Join(p.repos[repo], filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o644))
}

func (p deliveryProject) remove(t *testing.T, repo, path string) {
	t.Helper()
	require.NoError(t, os.Remove(filepath.Join(p.repos[repo], filepath.FromSlash(path))))
}

func (p deliveryProject) read(t *testing.T, repo, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.repos[repo], filepath.FromSlash(path)))
	require.NoError(t, err)
	return string(b)
}

// files are the paths of a repository's files.
func (p deliveryProject) files(t *testing.T, repo string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(p.repos[repo], func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(p.repos[repo], path)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	}))
	return out
}

func (p deliveryProject) fetch(t *testing.T, repo string) {
	t.Helper()
	_, err := p.Services.Connector.Fetch(t.Context(), "ws1", repo, "proj1", platconn.FetchOptions{})
	require.NoError(t, err)
}

// texts are the stored texts of an item in the order its document reads.
func (p deliveryProject) texts(t *testing.T, item string) []*venue.StoredBlock {
	t.Helper()
	rows, err := p.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{
		ProjectID: "proj1", Stream: "main", ItemName: item, Order: platstore.BlockOrderDocument,
	})
	require.NoError(t, err)
	require.NotEmpty(t, rows, "%s is not in the project", item)
	return rows
}

// translate stores French for the texts of an item that fr names, by the words
// of the text. A text that occurs twice takes its translations in order. "|"
// stands between the runs of text an inline code separates.
func (p deliveryProject) translate(t *testing.T, item string, fr map[string][]string) {
	t.Helper()
	seen := map[string]int{}
	var changed []*model.Block
	for _, row := range p.texts(t, item) {
		text := row.Block.SourceText()
		n := seen[text]
		seen[text]++
		if n >= len(fr[text]) {
			continue
		}
		parts := strings.Split(fr[text][n], "|")
		runs := model.CloneRuns(row.Block.SourceRuns())
		for i := range runs {
			if runs[i].Text != nil {
				require.NotEmpty(t, parts, "%q has more runs than its translation", text)
				runs[i].Text.Text, parts = parts[0], parts[1:]
			}
		}
		require.Empty(t, parts, "the translation of %q has more runs than the text", text)
		row.Block.SetTargetRuns("fr", runs)
		row.Block.SetDerivation(model.Variant("fr"), &model.Derivation{
			From: model.Variant("en"), Rev: row.SourceRevision,
		})
		changed = append(changed, row.Block)
	}
	for text, translations := range fr {
		require.Len(t, translations, seen[text], "%q in %s", text, item)
	}
	require.NoError(t, p.ContentStore.StoreBlocks(t.Context(), "proj1", "main", changed))
}

func (p deliveryProject) deliver(t *testing.T) {
	t.Helper()
	require.NoError(t, p.deliverToForges(t.Context(), platev.Event{
		Type: platev.EventConvergenceActivitySummarized, ProjectID: "proj1",
		Data: map[string]string{"stream": "main", "deliver": "true", "languages_passed": "fr"},
	}))
}

// last is what a repository's connector records of its last delivery.
func (p deliveryProject) last(t *testing.T, repo string) bstore.ConnectorLastDelivery {
	t.Helper()
	cfg, err := p.ConnectorConfigStore.Get(context.Background(), "ws1", repo)
	require.NoError(t, err)
	require.NotNil(t, cfg.LastDelivery)
	assert.False(t, cfg.LastDelivery.At.IsZero())
	return *cfg.LastDelivery
}

func TestDelivery_ADocumentIsItsSourceWithTheTranslations(t *testing.T) {
	for _, tc := range []struct {
		name         string
		source, path string
		body         string
		fr           map[string][]string
		// changed turns the body into what the branch holds at delivery.
		changed *strings.Replacer
		want    string
	}{
		{
			name:   "Markdown",
			source: "docs/guide.md", path: "docs/guide.fr.md",
			body: "# Hello\n\nPress **Start** to begin.\n\n* Save often\n* Save often\n\n" +
				"Nobody translated this.\n\nThis line will change.\n\n" +
				"```sh\nmake   build\n```\n\n| Key | Use |\n|:----|----:|\n| F5  | Run |\n",
			fr: map[string][]string{
				"Hello":                  {"Bonjour"},
				"Press Start to begin.":  {"Appuyez sur |Démarrer| pour commencer."},
				"Save often":             {"Enregistrez souvent", "Enregistrez encore"},
				"This line will change.": {"Cette ligne changera."},
				"Run":                    {"Exécuter"},
			},
			changed: strings.NewReplacer("This line will change.", "This line has changed."),
			want: "# Bonjour\n\nAppuyez sur **Démarrer** pour commencer.\n\n* Enregistrez souvent\n* Enregistrez encore\n\n" +
				"Nobody translated this.\n\nThis line has changed.\n\n" +
				"```sh\nmake   build\n```\n\n| Key | Use |\n|:----|----:|\n| F5  | Exécuter |\n",
		},
		{
			name:   "HTML",
			source: "en/page.html", path: "fr/page.html",
			body: "<!DOCTYPE html>\n<html lang=\"en\">\n<body class=doc>\n<!-- the header -->\n<h1>Hello</h1>\n" +
				"<p>Press <b class=\"key\">Start</b> to begin.</p>\n<ul><li>Save often</li><li>Save often</li></ul>\n" +
				"<p>Nobody translated this.</p>\n<p>This line will change.</p>\n<script>run( 1 )</script>\n</body></html>\n",
			fr: map[string][]string{
				"Hello":                  {"Bonjour"},
				"Press Start to begin.":  {"Appuyez sur |Démarrer| pour commencer."},
				"Save often":             {"Enregistrez souvent", "Enregistrez encore"},
				"This line will change.": {"Cette ligne changera."},
			},
			changed: strings.NewReplacer("This line will change.", "This line has changed."),
			want: "<!DOCTYPE html>\n<html lang=\"fr\">\n<body class=doc>\n<!-- the header -->\n<h1>Bonjour</h1>\n" +
				"<p>Appuyez sur <b class=\"key\">Démarrer</b> pour commencer.</p>\n<ul><li>Enregistrez souvent</li><li>Enregistrez encore</li></ul>\n" +
				"<p>Nobody translated this.</p>\n<p>This line has changed.</p>\n<script>run( 1 )</script>\n</body></html>\n",
		},
		{
			name:   "Android XML",
			source: "app/res/en/strings.xml", path: "app/res/fr/strings.xml",
			body: "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<resources>\n    <!-- greetings -->\n" +
				"    <string name=\"hello\">Hello</string>\n    <string name=\"save\">Save</string>\n    <string name=\"save_as\">Save</string>\n" +
				"    <string name=\"brand\" translatable=\"false\">Acme</string>\n    <string name=\"open\">Nobody translated this</string>\n" +
				"    <string name=\"later\">Later</string>\n</resources>\n",
			fr: map[string][]string{
				"Hello": {"Bonjour"}, "Save": {"Enregistrer", "Sauver"}, "Later": {"Plus tard"},
			},
			changed: strings.NewReplacer(">Later<", ">Not now<"),
			want: "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<resources>\n    <!-- greetings -->\n" +
				"    <string name=\"hello\">Bonjour</string>\n    <string name=\"save\">Enregistrer</string>\n    <string name=\"save_as\">Sauver</string>\n" +
				"    <string name=\"brand\" translatable=\"false\">Acme</string>\n    <string name=\"open\">Nobody translated this</string>\n" +
				"    <string name=\"later\">Not now</string>\n</resources>\n",
		},
		{
			name:   "JSON",
			source: "locales/en/app.json", path: "locales/fr/app.json",
			body: "{\n    \"hello\": \"Hello\",\n    \"menu\": { \"save\": \"Save\", \"save_as\": \"Save\" },\n" +
				"    \"limit\": 10,\n    \"open\": \"Nobody translated this\",\n    \"later\": \"Later\"\n}\n",
			fr: map[string][]string{
				"Hello": {"Bonjour"}, "Save": {"Enregistrer", "Sauver"}, "Later": {"Plus tard"},
			},
			changed: strings.NewReplacer("\"Later\"", "\"Not now\""),
			want: "{\n    \"hello\": \"Bonjour\",\n    \"menu\": { \"save\": \"Enregistrer\", \"save_as\": \"Sauver\" },\n" +
				"    \"limit\": 10,\n    \"open\": \"Nobody translated this\",\n    \"later\": \"Not now\"\n}\n",
		},
		{
			name:   "PO",
			source: "po/en/app.po", path: "po/fr/app.po",
			body: "# The app\nmsgid \"\"\nmsgstr \"\"\n\"Language: en\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\n" +
				"#: src/a.c:1\nmsgid \"Hello\"\nmsgstr \"\"\n\nmsgctxt \"menu\"\nmsgid \"Save\"\nmsgstr \"\"\n\nmsgctxt \"dialog\"\nmsgid \"Save\"\nmsgstr \"\"\n\n" +
				"msgid \"Nobody translated this\"\nmsgstr \"\"\n\nmsgid \"Later\"\nmsgstr \"\"\n",
			fr: map[string][]string{
				"Hello": {"Bonjour"}, "Save": {"Enregistrer", "Sauver"}, "Later": {"Plus tard"},
			},
			changed: strings.NewReplacer("msgid \"Later\"", "msgid \"Not now\""),
			want: "# The app\nmsgid \"\"\nmsgstr \"\"\n\"Language: fr\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\n" +
				"#: src/a.c:1\nmsgid \"Hello\"\nmsgstr \"Bonjour\"\n\nmsgctxt \"menu\"\nmsgid \"Save\"\nmsgstr \"Enregistrer\"\n\nmsgctxt \"dialog\"\nmsgid \"Save\"\nmsgstr \"Sauver\"\n\n" +
				"msgid \"Nobody translated this\"\nmsgstr \"\"\n\nmsgid \"Not now\"\nmsgstr \"\"\n",
		},
		{
			name:   "XLIFF",
			source: "x/app.xlf", path: "x/app.fr.xlf",
			body: "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<xliff version=\"1.2\" xmlns=\"urn:oasis:names:tc:xliff:document:1.2\">\n" +
				"  <file original=\"app.c\" source-language=\"en\" datatype=\"plaintext\">\n    <body>\n" +
				"      <trans-unit id=\"1\"><source>Hello</source></trans-unit>\n" +
				"      <trans-unit id=\"2\"><source>Save</source><note>menu</note></trans-unit>\n" +
				"      <trans-unit id=\"3\"><source>Save</source></trans-unit>\n" +
				"      <trans-unit id=\"4\"><source>Nobody translated this</source></trans-unit>\n" +
				"      <trans-unit id=\"5\"><source>Later</source></trans-unit>\n    </body>\n  </file>\n</xliff>\n",
			fr: map[string][]string{
				"Hello": {"Bonjour"}, "Save": {"Enregistrer", "Sauver"}, "Later": {"Plus tard"},
			},
			changed: strings.NewReplacer(">Later<", ">Not now<"),
			want: "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<xliff version=\"1.2\" xmlns=\"urn:oasis:names:tc:xliff:document:1.2\">\n" +
				"  <file original=\"app.c\" source-language=\"en\" datatype=\"plaintext\" target-language=\"fr\">\n    <body>\n" +
				"      <trans-unit id=\"1\"><source>Hello</source><target xml:lang=\"fr\">Bonjour</target>\n</trans-unit>\n" +
				"      <trans-unit id=\"2\"><source>Save</source><target xml:lang=\"fr\">Enregistrer</target>\n<note>menu</note></trans-unit>\n" +
				"      <trans-unit id=\"3\"><source>Save</source><target xml:lang=\"fr\">Sauver</target>\n</trans-unit>\n" +
				"      <trans-unit id=\"4\"><source>Nobody translated this</source></trans-unit>\n" +
				"      <trans-unit id=\"5\"><source>Not now</source></trans-unit>\n    </body>\n  </file>\n</xliff>\n",
		},
		{
			// A file of the same language keeps its spelling of it, and the
			// translations the project has nothing for.
			name: "XLIFF with translations", source: "app.xlf", path: "app.fr.xlf",
			body: "<?xml version=\"1.0\"?>\n<xliff version=\"1.2\" xmlns=\"urn:oasis:names:tc:xliff:document:1.2\"><file original=\"a\" source-language=\"en\" target-language=\"fr-FR\" datatype=\"plaintext\"><body>" +
				"<trans-unit id=\"1\"><source>Hello</source><target>Salut</target></trans-unit><trans-unit id=\"2\"><source>Bye</source><target>Salut</target></trans-unit></body></file></xliff>\n",
			fr: map[string][]string{"Hello": {"Bonjour"}},
			want: "<?xml version=\"1.0\"?>\n<xliff version=\"1.2\" xmlns=\"urn:oasis:names:tc:xliff:document:1.2\"><file original=\"a\" source-language=\"en\" target-language=\"fr-FR\" datatype=\"plaintext\"><body>" +
				"<trans-unit id=\"1\"><source>Hello</source><target>Bonjour</target></trans-unit><trans-unit id=\"2\"><source>Bye</source><target>Salut</target></trans-unit></body></file></xliff>\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDeliveryProject(t, "site")
			p.write(t, "site", tc.source, tc.body)
			p.fetch(t, "site")
			p.translate(t, tc.source, tc.fr)
			branch := tc.body
			if tc.changed != nil {
				branch = tc.changed.Replace(tc.body)
				require.NotEqual(t, tc.body, branch)
				p.write(t, "site", tc.source, branch)
			}

			p.deliver(t)
			assert.Equal(t, tc.want, p.read(t, "site", tc.path))
			assert.Equal(t, branch, p.read(t, "site", tc.source), "the source is left alone")
			last := p.last(t, "site")
			assert.Equal(t, 1, last.Files)
			assert.Zero(t, last.LeftOut)
		})
	}
}

// A team may generate the source and commit only the translations. A catalog
// whose keys are the file's own is updated in place by key: a text gets its
// translation when the project's record says it was made for the present text,
// and an entry the project has nothing for keeps what the file holds. A key the
// file does not have is counted and not added.
func TestDelivery_ACatalogWithoutItsSourceIsUpdatedByKey(t *testing.T) {
	for _, tc := range []struct {
		name         string
		source, path string
		body         string
		fr           map[string][]string
		moved        *strings.Replacer
		held, want   string
		left         int
	}{
		{
			name:   "JSON",
			source: "locales/en/app.json", path: "locales/fr/app.json",
			body: "{\"hello\": \"Hello\", \"menu\": {\"save\": \"Save\", \"save_as\": \"Save\"}, \"later\": \"Later\", \"new\": \"New\", \"open\": \"Open\"}\n",
			fr: map[string][]string{
				"Hello": {"Bonjour"}, "Save": {"Enregistrer", "Enregistrer sous"}, "Later": {"Plus tard"}, "New": {"Nouveau"},
			},
			moved: strings.NewReplacer("\"Later\"", "\"Not now\""),
			held: "{\n    \"hello\": \"Salut\",\n    \"menu\": { \"save\": \"Sauver\", \"save_as\": \"Sauver\" },\n" +
				"    \"later\": \"Ensuite\",\n    \"open\": \"Ouvrir\",\n    \"own\": \"À nous\"\n}\n",
			want: "{\n    \"hello\": \"Bonjour\",\n    \"menu\": { \"save\": \"Enregistrer\", \"save_as\": \"Enregistrer sous\" },\n" +
				"    \"later\": \"Ensuite\",\n    \"open\": \"Ouvrir\",\n    \"own\": \"À nous\"\n}\n",
			left: 2,
		},
		{
			name:   "PO",
			source: "po/en/app.po", path: "po/fr/app.po",
			body: "msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Hello\"\nmsgstr \"\"\n\n" +
				"msgctxt \"menu\"\nmsgid \"Save\"\nmsgstr \"\"\n\nmsgctxt \"dialog\"\nmsgid \"Save\"\nmsgstr \"\"\n\nmsgid \"New\"\nmsgstr \"\"\n",
			fr: map[string][]string{"Hello": {"Bonjour"}, "Save": {"Enregistrer", "Enregistrer sous"}, "New": {"Nouveau"}},
			held: "msgid \"\"\nmsgstr \"\"\n\"Language: fr_FR\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\n" +
				"# ours\nmsgid \"Hello\"\nmsgstr \"Salut\"\n\nmsgctxt \"menu\"\nmsgid \"Save\"\nmsgstr \"\"\n\nmsgctxt \"dialog\"\nmsgid \"Save\"\nmsgstr \"Sauver\"\n\n" +
				"msgid \"Own\"\nmsgstr \"À nous\"\n",
			want: "msgid \"\"\nmsgstr \"\"\n\"Language: fr_FR\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\n" +
				"# ours\nmsgid \"Hello\"\nmsgstr \"Bonjour\"\n\nmsgctxt \"menu\"\nmsgid \"Save\"\nmsgstr \"Enregistrer\"\n\nmsgctxt \"dialog\"\nmsgid \"Save\"\nmsgstr \"Enregistrer sous\"\n\n" +
				"msgid \"Own\"\nmsgstr \"À nous\"\n",
			left: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDeliveryProject(t, "site")
			p.write(t, "site", tc.source, tc.body)
			p.fetch(t, "site")
			p.translate(t, tc.source, tc.fr)
			if tc.moved != nil {
				p.write(t, "site", tc.source, tc.moved.Replace(tc.body))
				p.fetch(t, "site")
			}
			p.remove(t, "site", tc.source)
			p.write(t, "site", tc.path, tc.held)

			p.deliver(t)
			assert.Equal(t, tc.want, p.read(t, "site", tc.path))
			assert.Equal(t, []string{tc.path}, p.files(t, "site"), "the source is not put back")
			last := p.last(t, "site")
			assert.Equal(t, 1, last.Files)
			assert.Equal(t, 1, last.LeftOut, "%d texts of the file were left as they are", tc.left)
			assert.Equal(t, []string{tc.path}, last.LeftOutPaths)
		})
	}
}

// The file a translation goes to can be there already and spell its language in
// its own way, which it keeps. One in another language stays as it is, and the
// status names it.
func TestDelivery_TheFileThereNamesItsLanguage(t *testing.T) {
	xliff2 := func(language, translation string) string {
		return "<?xml version=\"1.0\"?>\n<xliff xmlns=\"urn:oasis:names:tc:xliff:document:2.0\" version=\"2.0\" srcLang=\"en\"" + language + "><file id=\"f\">" +
			"<unit id=\"1\"><segment><source>Hello</source>" + translation + "</segment></unit></file></xliff>\n"
	}
	po := func(language, translation string) string {
		return "msgid \"\"\nmsgstr \"\"\n" + language + "\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Hello\"\nmsgstr \"" + translation + "\"\n"
	}
	for _, tc := range []struct {
		name, source, path, body, there, want string
	}{
		{
			name: "XLIFF 2 in another spelling", source: "x/app.xlf", path: "x/app.fr.xlf", body: xliff2("", ""),
			there: xliff2(" trgLang='fr-FR'", "<target>Salut</target>"),
			want:  xliff2(" trgLang=\"fr-FR\"", "<target>Bonjour</target>"),
		},
		{
			name: "XLIFF 2 in another language", source: "x/app.xlf", path: "x/app.fr.xlf", body: xliff2("", ""),
			there: xliff2(" trgLang=\"fr-CA\"", "<target>Allô</target>"),
		},
		{
			name: "PO in another spelling", source: "po/en/app.po", path: "po/fr/app.po", body: po("", ""),
			there: po("\"Language: fr_FR\\n\"\n", "Salut"),
			want:  "fr_FR",
		},
		{
			name: "PO in another language", source: "po/en/app.po", path: "po/fr/app.po", body: po("", ""),
			there: po("\"Language: fr_CA\\n\"\n", "Allô"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDeliveryProject(t, "site")
			p.write(t, "site", tc.source, tc.body)
			p.fetch(t, "site")
			p.translate(t, tc.source, map[string][]string{"Hello": {"Bonjour"}})
			p.write(t, "site", tc.path, tc.there)

			p.deliver(t)
			got, last := p.read(t, "site", tc.path), p.last(t, "site")
			if tc.want == "" {
				assert.Equal(t, tc.there, got)
				assert.Equal(t, []string{tc.path}, last.LeftOutPaths)
				return
			}
			assert.Contains(t, got, tc.want)
			assert.Contains(t, got, "Bonjour")
			assert.Zero(t, last.LeftOut)

			p.deliver(t)
			assert.Equal(t, got, p.read(t, "site", tc.path), "a second delivery changes nothing")
		})
	}
}

// Two repositories feed one project. Each gets the translations of its own
// documents. The status names a file neither of them took, and says nothing of
// the ones the other got.
func TestDelivery_ARepositoryGetsItsOwnDocuments(t *testing.T) {
	p := newDeliveryProject(t, "app", "docs")
	p.write(t, "app", "locales/en/app.json", "{\"hello\": \"Hello\"}\n")
	p.write(t, "docs", "guide.md", "# Hello\n")
	p.fetch(t, "app")
	p.fetch(t, "docs")
	p.translate(t, "locales/en/app.json", map[string][]string{"Hello": {"Bonjour"}})
	p.translate(t, "guide.md", map[string][]string{"Hello": {"Bonjour"}})

	p.deliver(t)
	assert.Equal(t, []string{"locales/en/app.json", "locales/fr/app.json"}, p.files(t, "app"))
	assert.Equal(t, []string{"guide.fr.md", "guide.md"}, p.files(t, "docs"))
	app, docs := p.last(t, "app"), p.last(t, "docs")
	assert.Zero(t, app.LeftOut)
	assert.Zero(t, docs.LeftOut)

	p.remove(t, "docs", "guide.md")
	p.remove(t, "docs", "guide.fr.md")
	p.deliver(t)
	app, docs = p.last(t, "app"), p.last(t, "docs")
	assert.Equal(t, []string{"guide.fr.md"}, app.LeftOutPaths)
	assert.Equal(t, []string{"guide.fr.md"}, docs.LeftOutPaths)
}

// What a repository gets is decided on the branch as it stands at the delivery.
// A document deleted or renamed since the fetch gets no translation and is not
// put back, and the project says so when nothing else was delivered.
func TestDelivery_ADocumentTheBranchNoLongerHolds(t *testing.T) {
	p := newDeliveryProject(t, "site")
	p.write(t, "site", "docs/old.md", "# Hello\n")
	p.write(t, "site", "docs/named.md", "# Bye\n")
	p.fetch(t, "site")
	p.translate(t, "docs/old.md", map[string][]string{"Hello": {"Bonjour"}})
	p.translate(t, "docs/named.md", map[string][]string{"Bye": {"Au revoir"}})
	p.remove(t, "site", "docs/old.md")
	p.remove(t, "site", "docs/named.md")
	p.write(t, "site", "docs/renamed.md", "# Bye\n")

	p.deliver(t)
	assert.Equal(t, []string{"docs/renamed.md"}, p.files(t, "site"))
	last := p.last(t, "site")
	assert.Equal(t, "unchanged", last.Outcome)
	assert.Zero(t, last.Files)
	assert.Equal(t, 2, last.LeftOut)
	assert.Equal(t, []string{"docs/named.fr.md", "docs/old.fr.md"}, last.LeftOutPaths)
}

// A translation is written into its document or not at all. The file the
// repository has stays as it is where nothing says how the translation goes
// into it.
func TestDelivery_LeavesOutWhatHasNoDocument(t *testing.T) {
	const unit = "<?xml version=\"1.0\"?>\n<xliff version=\"1.2\" xmlns=\"urn:oasis:names:tc:xliff:document:1.2\"><file original=\"a\" source-language=\"en\"%s datatype=\"plaintext\"><body><trans-unit id=\"1\"><source>Hello</source></trans-unit></body></file></xliff>\n"
	for _, tc := range []struct {
		name, source, path, body string
		// branch is what the branch holds at the delivery.
		branch map[string]string
	}{
		{
			name: "a bilingual file is there without its source", source: "app.xlf", path: "app.fr.xlf", body: fmt.Sprintf(unit, ""),
			branch: map[string]string{"app.fr.xlf": fmt.Sprintf(unit, " target-language=\"fr\"")},
		},
		{
			name: "a translated page is there without its source", source: "page.md", path: "page.fr.md", body: "# Hello\n",
			branch: map[string]string{"page.fr.md": "# Salut\n"},
		},
		{
			name: "the source is for another language", source: "app.xlf", path: "app.fr.xlf", body: fmt.Sprintf(unit, ""),
			branch: map[string]string{"app.xlf": fmt.Sprintf(unit, " target-language=\"de\"")},
		},
		{
			name: "the source holds other texts", source: "page.md", path: "page.fr.md", body: "# Hello\n",
			branch: map[string]string{"page.md": "# Welcome\n"},
		},
		{
			name: "the source can't be read", source: "en/app.json", path: "fr/app.json", body: "{\"a\": \"Hello\"}\n",
			branch: map[string]string{"en/app.json": "{\"a\": \"Hello\"\n", "fr/app.json": "{\"a\": \"Salut\"}\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDeliveryProject(t, "site")
			p.write(t, "site", tc.source, tc.body)
			p.fetch(t, "site")
			p.translate(t, tc.source, map[string][]string{"Hello": {"Bonjour"}})
			p.remove(t, "site", tc.source)
			for path, body := range tc.branch {
				p.write(t, "site", path, body)
			}

			p.deliver(t)
			assert.Equal(t, slices.Sorted(maps.Keys(tc.branch)), p.files(t, "site"))
			for path, body := range tc.branch {
				assert.Equal(t, body, p.read(t, "site", path))
			}
			last := p.last(t, "site")
			assert.Equal(t, "unchanged", last.Outcome)
			assert.Equal(t, []string{tc.path}, last.LeftOutPaths)
		})
	}
}

// A fetch reads the translations a repository holds as documents too. They are
// the output of the ones they translate, so no translation of a translation is
// delivered.
func TestDelivery_ATranslationIsNoDocument(t *testing.T) {
	p := newDeliveryProject(t, "site")
	p.write(t, "site", "docs/guide.md", "# Hello\n")
	p.write(t, "site", "docs/guide.fr.md", "# Salut\n")
	p.fetch(t, "site")
	p.translate(t, "docs/guide.md", map[string][]string{"Hello": {"Bonjour"}})
	p.translate(t, "docs/guide.fr.md", map[string][]string{"Salut": {"Salut"}})

	p.deliver(t)
	assert.Equal(t, []string{"docs/guide.fr.md", "docs/guide.md"}, p.files(t, "site"))
	assert.Equal(t, "# Bonjour\n", p.read(t, "site", "docs/guide.fr.md"))
	assert.Zero(t, p.last(t, "site").LeftOut)
}

// The status of a connector says how the last delivery went to whoever may view
// the project it is bound to, in counts and paths of that project's files. The
// cause of a failure is in the log alone.
func TestDelivery_TheStatusSaysHowItWent(t *testing.T) {
	p := newDeliveryProject(t, "site")
	status := func(t *testing.T) *bstore.ConnectorLastDelivery {
		t.Helper()
		answer, err := p.connectorStatus(t.Context(), "ws1", "site", false)
		require.NoError(t, err)
		return answer.LastDelivery
	}
	assert.Nil(t, status(t), "before the first delivery")

	p.deliver(t)
	assert.Equal(t, "unchanged", status(t).Outcome, "nothing is translated yet")

	for _, name := range []string{"a", "b", "c", "d"} {
		p.write(t, "site", name+".md", "# Hello\n")
	}
	p.write(t, "site", "e.md", "# Hello\n")
	p.fetch(t, "site")
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		p.translate(t, name+".md", map[string][]string{"Hello": {"Bonjour"}})
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		p.remove(t, "site", name+".md")
	}
	p.deliver(t)
	got := status(t)
	assert.Equal(t, "updated", got.Outcome)
	assert.Equal(t, 1, got.Files)
	assert.Equal(t, 4, got.LeftOut)
	assert.Equal(t, []string{"a.fr.md", "b.fr.md", "c.fr.md"}, got.LeftOutPaths, "the first few")

	// A translation the repository keeps as a link is left out with the others.
	p.remove(t, "site", "e.fr.md")
	target := filepath.Join(p.repos["site"], "e.fr.md")
	outside := filepath.Join(t.TempDir(), "outside.md")
	require.NoError(t, os.WriteFile(outside, []byte("# Outside\n"), 0o600))
	require.NoError(t, os.Symlink(outside, target))
	p.deliver(t)
	got = status(t)
	assert.Equal(t, "unchanged", got.Outcome)
	assert.Equal(t, 5, got.LeftOut)
	left, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "# Outside\n", string(left))

	// A folder where the file goes fails the delivery.
	require.NoError(t, os.Remove(target))
	require.NoError(t, os.Mkdir(target, 0o755))
	err = p.deliverToForges(t.Context(), platev.Event{ProjectID: "proj1", Data: map[string]string{"stream": "main"}})
	require.Error(t, err)
	got = status(t)
	assert.Equal(t, bstore.DeliveryFailed, got.Outcome)
	recorded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(recorded), "e.fr.md")

	// Bound to another project, the connector says nothing of this one.
	require.NoError(t, p.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "proj2", Name: "Other", DefaultSourceLanguage: "en", WorkspaceID: "ws1",
	}))
	_, err = p.ConnectorConfigStore.Upsert(t.Context(), &bstore.ConnectorConfig{
		ID: "site", WorkspaceID: "ws1", Type: "forge", Name: "site",
		Config: map[string]string{"id": "site", "repo": "https://github.com/acme/site.git", "project_id": "proj2"},
	})
	require.NoError(t, err)
	assert.Nil(t, status(t))
}
