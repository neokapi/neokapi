package source

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// wordingServer is a server that keeps every wording it has served, and answers
// which ones it never had.
type wordingServer struct {
	item  coreproj.Collection
	had   map[string]bool
	asked int
}

func newWordingServer(item coreproj.Collection) *wordingServer {
	return &wordingServer{item: item, had: map[string]bool{}}
}

// clone is a checkout of files that has recorded nothing, connected to s.
func (s *wordingServer) clone(t *testing.T, files map[string]string) *pulling {
	t.Helper()
	p := newPulling(t, "nb", s.item, files)
	p.wordings = func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Language string
			Wordings []venue.AskedWording
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Language != "nb" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		never := []int{}
		for i, a := range req.Wordings {
			s.asked++
			if a.Item != s.item.Path || a.Unit == "" {
				http.Error(w, "a wording of no text", http.StatusBadRequest)
				return
			}
			if !s.had[a.Hash] {
				never = append(never, i)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"never": never})
	}
	return p
}

// drafts makes the server hold a new Norwegian translation of every text of the
// document: its own words after prefix.
func (s *wordingServer) drafts(t *testing.T, p *pulling, prefix string) {
	t.Helper()
	blocks, err := p.conn.readBlocks(t.Context(), filepath.Join(p.root, s.item.Path), s.item.Format.Name)
	require.NoError(t, err)
	p.served = nil
	for _, b := range blocks {
		if !b.Translatable || strings.TrimSpace(b.SourceText()) == "" {
			continue
		}
		b.RemoveEdition(model.Variant("nb"))
		runs, prefixed := []model.Run(nil), false
		for _, r := range b.SourceRuns() {
			if r.Text != nil && !prefixed && strings.TrimSpace(r.Text.Text) != "" {
				text := strings.TrimLeft(r.Text.Text, " ")
				r, prefixed = model.TextR(r.Text.Text[:len(r.Text.Text)-len(text)]+prefix+text), true
			}
			runs = append(runs, r)
		}
		b.SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{Runs: runs, Origin: model.Origin{Kind: model.OriginAI, Engine: "demo"}})
		s.had[venue.WordingHash(model.RunsText(runs))], s.had[venue.WordingHash(model.RunsReadText(runs))] = true, true
		p.served = append(p.served, apiclient.BlockToSyncBlock(b, s.item.Path))
	}
	require.NotEmpty(t, p.served)
}

func pullFrom(t *testing.T, p *pulling) *venueconn.PullResult {
	t.Helper()
	res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Empty(t, res.Unwritten)
	return res
}

func jsonItem() coreproj.Collection {
	return coreproj.Collection{Path: "en.json", Target: "{lang}.json", Format: &coreproj.FormatSpec{Name: "json"}}
}

// A translator corrects a word in the repository and not on the server. A job on
// a machine that has never seen the project pulls new drafts. The corrected word
// stays in the file, and every other text gets its draft.
func TestPull_KeepsAWordingTheServerNeverHad(t *testing.T) {
	const english = `{"done": "Done", "open": "Open", "save": "Save"}` + "\n"
	files := func(nb string) map[string]string { return map[string]string{"en.json": english, "nb.json": nb + "\n"} }
	corrected := files(`{"done": "Fullført", "open": "Mynd Open", "save": "Mynd Save"}`)
	held := venueconn.UnwrittenEdition{File: "nb.json", Block: "done", Language: "nb", Rule: venueconn.HeldUnsent,
		Reason: `the file holds "Fullført", which the server never had, and the server has "Ny Done"`}
	const kept = `{"done": "Fullført", "open": "Ny Open", "save": "Ny Save"}`

	// serving is a server that has had one draft of every text, with files on a
	// new machine, and a second draft to pull.
	serving := func(t *testing.T, files map[string]string) (*wordingServer, *pulling) {
		t.Helper()
		s := newWordingServer(jsonItem())
		p := s.clone(t, files)
		s.drafts(t, p, "Mynd ")
		s.drafts(t, p, "Ny ")
		return s, p
	}

	t.Run("on every pull", func(t *testing.T) {
		_, p := serving(t, corrected)
		for range 3 {
			assert.Equal(t, []venueconn.UnwrittenEdition{held}, pullFrom(t, p).Held)
			assert.JSONEq(t, kept, p.read(t, "nb.json"))
		}
		res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{Force: true})
		require.NoError(t, err)
		assert.Equal(t, []venueconn.UnwrittenEdition{held}, res.Held)
		assert.JSONEq(t, kept, p.read(t, "nb.json"))
	})

	t.Run("on one that cannot reach the server", func(t *testing.T) {
		_, p := serving(t, corrected)
		pullFrom(t, p)
		p.down.Store(true)
		res := pullFrom(t, p)
		require.Equal(t, venueconn.LevelLastKnown, res.Level)
		assert.Equal(t, []venueconn.UnwrittenEdition{held}, res.Held)
		assert.JSONEq(t, kept, p.read(t, "nb.json"))
	})

	t.Run("where it was typed over the server's", func(t *testing.T) {
		s, p := serving(t, map[string]string{"en.json": english})
		assert.Empty(t, pullFrom(t, p).Held)
		assert.Zero(t, s.asked, "the file held no other translation")
		require.NoError(t, writeProjectFile(p.root, "nb.json", `{"done": "Fullført", "open": "Ny Open", "save": "Ny Save"}`+"\n"))
		s.drafts(t, p, "Siste ")
		res := pullFrom(t, p)
		require.Len(t, res.Held, 1)
		assert.JSONEq(t, `{"done": "Fullført", "open": "Siste Open", "save": "Siste Save"}`, p.read(t, "nb.json"))
		assert.Equal(t, 1, s.asked, "the project's history has the other two as pulled")
	})

	t.Run("until the server has it", func(t *testing.T) {
		s, p := serving(t, corrected)
		require.Len(t, pullFrom(t, p).Held, 1)
		s.had[venue.WordingHash("Fullført")] = true
		assert.Empty(t, pullFrom(t, p).Held)
		assert.JSONEq(t, `{"done": "Ny Done", "open": "Ny Open", "save": "Ny Save"}`, p.read(t, "nb.json"))
	})

	t.Run("until the file no longer holds it", func(t *testing.T) {
		_, p := serving(t, corrected)
		require.Len(t, pullFrom(t, p).Held, 1)
		require.NoError(t, writeProjectFile(p.root, "nb.json", `{"open": "Ny Open", "save": "Ny Save"}`+"\n"))
		assert.Empty(t, pullFrom(t, p).Held)
		assert.JSONEq(t, `{"done": "Ny Done", "open": "Ny Open", "save": "Ny Save"}`, p.read(t, "nb.json"))
	})

	t.Run("also over what a person wrote on the server", func(t *testing.T) {
		s, p := serving(t, corrected)
		for i, sb := range p.served {
			b := apiclient.SyncBlockToBlock(sb)
			b.SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{Runs: b.TargetRuns("nb"), Origin: model.Origin{Kind: model.OriginHuman}})
			p.served[i] = apiclient.BlockToSyncBlock(b, s.item.Path)
		}
		assert.Equal(t, []venueconn.UnwrittenEdition{held}, pullFrom(t, p).Held)
	})

	written := func(t *testing.T, p *pulling) {
		t.Helper()
		assert.Empty(t, pullFrom(t, p).Held)
		assert.JSONEq(t, `{"done": "Ny Done", "open": "Ny Open", "save": "Ny Save"}`, p.read(t, "nb.json"))
	}

	t.Run("not the source where a translation goes", func(t *testing.T) {
		s, p := serving(t, files(`{"done": "Done", "open": "Open ", "save": ""}`))
		written(t, p)
		assert.Zero(t, s.asked)
	})

	t.Run("not one with other spaces than the server's", func(t *testing.T) {
		_, p := serving(t, files(`{"done": "Mynd  Done", "open": " Mynd Open", "save": "Mynd\nSave"}`))
		written(t, p)
	})

	t.Run("not one that a run made here", func(t *testing.T) {
		s, p := serving(t, map[string]string{"en.json": english})
		svc, err := p.conn.app.ChangeService(t.Context(), host.ChangeServiceOptions{Project: p.conn.project.RecipePath(), SourceLocale: "en", TargetLocale: "nb", Materialize: true})
		require.NoError(t, err)
		nb := model.EditionKey{Locale: "nb"}
		op := change.Op{Kind: change.KindSetContent, Body: &change.SetContent{Runs: []model.Run{model.TextR("Maskinlaget")}}, IfMatch: model.AbsentRevision}
		_, err = svc.ReadEach(t.Context(), change.ReadRequest{Doc: "en.json", Editions: []model.EditionKey{nb}}, func(b *model.Block, r change.BlockRead) error {
			if b.Name == "done" {
				op.At = r.Ref
				op.At.Edition = nb
			}
			return nil
		})
		require.NoError(t, err)
		res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{op}}, change.Actor{Kind: change.ActorTool, Name: "translate"})
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
		require.Contains(t, p.read(t, "nb.json"), "Maskinlaget")
		written(t, p)
		assert.Zero(t, s.asked)
	})

	t.Run("not a plural, which has several texts", func(t *testing.T) {
		const plural = `{"files": "{n, plural, one {%s # file} other {%s # files}}"}`
		say := func(word string) string { return strings.ReplaceAll(plural, "%s", word) }
		s := newWordingServer(jsonItem())
		p := s.clone(t, map[string]string{"en.json": say("One:"), "nb.json": say("Rettet:") + "\n"})
		s.drafts(t, p, "Ny ")
		assert.Empty(t, pullFrom(t, p).Held)
		assert.Contains(t, p.read(t, "nb.json"), "Ny ")
		assert.Zero(t, s.asked)
	})

	t.Run("not from a server that cannot say", func(t *testing.T) {
		_, p := serving(t, corrected)
		p.wordings = nil
		written(t, p)
	})

	t.Run("and writes nothing when the question fails", func(t *testing.T) {
		_, p := serving(t, corrected)
		p.wordings = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "broken", http.StatusInternalServerError) }
		_, err := p.conn.Pull(t.Context(), venueconn.PullOptions{})
		require.ErrorContains(t, err, "which translations in nb.json it has had")
		assert.JSONEq(t, corrected["nb.json"], p.read(t, "nb.json"))
	})
}

// pulledFormat is a document of a format, and where its translation goes.
type pulledFormat struct{ file, target, source string }

// pulledFormats are documents whose texts each format writes in a way of its own.
func pulledFormats(t *testing.T) map[string]pulledFormat {
	t.Helper()
	word, err := os.ReadFile(filepath.FromSlash("../../../core/formats/openxml/testdata/formatted.docx"))
	require.NoError(t, err)
	return map[string]pulledFormat{
		"json":       {"en.json", "{lang}.json", `{"a": "Save \"all\" & 5 < 6", "b": "It's R&D\nnext line", "c": "Hi {name}, caf\u00e9", "d": "Path C:\\temp\\new"}`},
		"yaml":       {"en.yaml", "{lang}.yaml", "a: \"Save: \\\"all\\\" # now\"\nb: |\n  Two\n  lines\nc: it's & that\nd: >\n  Folded text\n  goes on\n"},
		"properties": {"en.properties", "{lang}.properties", "a=Save all\\: now\nb=It''s {0} \\\n  long\nc=Caf\\u00e9 \\\\ temp\n"},
		"markdown":   {"en.md", "{lang}.md", "# Save *all* & more\n\nIt's 5 < 6, R&D &amp; caf&eacute; with `code`\nand a second line.\n\n- An item \\* here\n- [A link](https://example.com \"Title\") too\n\n| One | Two |\n| --- | --- |\n| a \\| b | c |\n"},
		"html":       {"en.html", "{lang}.html", "<html><head><title>R&amp;D</title></head><body><p>It&rsquo;s caf&eacute;&nbsp;&lt;5 <b>now</b>\n  and on</p><p title=\"A &quot;tip&quot;\">Second</p></body></html>\n"},
		"po":         {"en.po", "{lang}.po", "msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Save \\\"all\\\"\\n\"\nmsgstr \"\"\n\nmsgctxt \"menu\"\nmsgid \"It's %s & <b>more</b>\"\nmsgstr \"\"\n"},
		"xliff": {"en.xlf", "{lang}.xlf", `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="a" source-language="en" datatype="plaintext"><body>
<trans-unit id="a"><source>Save "all" &amp; 5 &lt; 6</source></trans-unit>
<trans-unit id="b"><source>It's <x id="1"/> now</source></trans-unit>
</body></file></xliff>
`},
		"xcstrings":    {"en.xcstrings", "{lang}.xcstrings", stringCatalog(catalogString("a", "en", "Save \\\"all\\\" & %@"), catalogString("b", "en", "It's done"))},
		"androidxml":   {"values/strings.xml", "values-{lang}/strings.xml", "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<resources>\n    <string name=\"a\">It\\'s \\\"all\\\" &amp; 5 &lt; 6</string>\n    <string name=\"b\">Hi %1$s\\nnext <b>bold</b></string>\n</resources>\n"},
		"applestrings": {"en.strings", "{lang}.strings", "\"a\" = \"Save \\\"all\\\" & %@\";\n\"b\" = \"It's\\ndone\";\n"},
		"resx":         {"en.resx", "{lang}.resx", "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<root>\n  <data name=\"a\" xml:space=\"preserve\"><value>Save \"all\" &amp; {0}</value></data>\n  <data name=\"b\" xml:space=\"preserve\"><value>It's 5 &lt; 6</value></data>\n</root>\n"},
		"arb":          {"en.arb", "{lang}.arb", "{\n  \"@@locale\": \"en\",\n  \"a\": \"Save ''all'' & {name}\",\n  \"b\": \"It is done\"\n}\n"},
		"kbf":          {"en.kbf.json", "{lang}/en.kbf.json", gateCatalog},
		"mdx":          {"en.mdx", "{lang}.mdx", "---\ntitle: \"R&D: it's on\"\n---\n\n# Save *all* & more\n\n<Note>It's {count} items, 5 &lt; 6</Note>\n\nA line with `code`\nand a second.\n"},
		"vtt":          {"en.vtt", "{lang}.vtt", "WEBVTT\n\n00:00.000 --> 00:02.000\nSave all &amp; more\nnow\n\n00:03.000 --> 00:04.000\nIt's <i>done</i>\n"},
		"srt":          {"en.srt", "{lang}.srt", "1\n00:00:00,000 --> 00:00:02,000\nSave all & more\nnow\n\n2\n00:00:03,000 --> 00:00:04,000\nIt's done\n"},
		"openxml":      {"en.docx", "{lang}.docx", string(word)},
	}
}

// Every format writes a translation in its own way: escaped, with entities, or
// with its lines broken elsewhere. A new machine must read each wording in the
// file as the one the server had, or a pull would leave old drafts everywhere.
func TestPull_KnowsTheServersWordingInEveryFormat(t *testing.T) {
	for name, tc := range pulledFormats(t) {
		t.Run(name, func(t *testing.T) {
			item := coreproj.Collection{Path: tc.file, Target: tc.target, Format: &coreproj.FormatSpec{Name: name}}
			s := newWordingServer(item)
			files := map[string]string{tc.file: tc.source}
			first := s.clone(t, files)
			s.drafts(t, first, `Før "nå" & `)
			require.Empty(t, pullFrom(t, first).Held)

			out := strings.ReplaceAll(tc.target, "{lang}", "nb")
			files[out] = first.read(t, out)
			second := s.clone(t, files)
			s.drafts(t, second, `Så "nå" & `)
			assert.Empty(t, pullFrom(t, second).Held)
			assert.Positive(t, s.asked)

			// The file is the one that a machine with neither draft would write.
			fresh := s.clone(t, map[string]string{tc.file: tc.source})
			fresh.served = second.served
			pullFrom(t, fresh)
			if name != "openxml" {
				assert.Equal(t, fresh.read(t, out), second.read(t, out))
			}
		})
	}
}

// A document gained a text since its translation was written, and the server has
// newer drafts of the others. Where a person wrote one of the translations in the
// file, nothing says which text it is of, so the file stays as it is.
func TestPull_KeepsAnUnsentWordingInAFileOfAnotherShape(t *testing.T) {
	item := coreproj.Collection{Path: "en.md", Target: "{lang}.md", Format: &coreproj.FormatSpec{Name: "markdown"}}
	english := page("One.", "New.", "Two.", "Three.")
	for name, tc := range map[string]struct {
		file, want      string
		held, unwritten int
	}{
		"with a wording of the server's": {page("Ny One.", "Mynd Two.", "Ny Three."), page("Ny One.", "Ny New.", "Ny Two.", "Ny Three."), 0, 0},
		"with a wording of a person's":   {page("Ny One.", "Andre.", "Ny Three."), page("Ny One.", "Andre.", "Ny Three."), 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newWordingServer(item)
			p := s.clone(t, map[string]string{"en.md": english, "nb.md": tc.file})
			s.drafts(t, p, "Mynd ")
			s.drafts(t, p, "Ny ")
			res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, p.read(t, "nb.md"))
			assert.Len(t, res.Held, tc.held)
			assert.Len(t, res.Unwritten, tc.unwritten)
		})
	}
}
