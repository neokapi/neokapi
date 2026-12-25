package source

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// A pull writes faq/fr.json, and the file is deleted afterwards, as a clean
// build directory deletes a target the repository does not track. The server
// sends a translation once, so the next pull reads the feed from its start
// and writes the file again. A pull with every file in place, and a pull whose
// missing file has lost its source too, ask only for what changed.
func TestPull_WritesATargetDeletedSinceThePullThatWroteIt(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	target := filepath.Join(p.root, "faq", "fr.json")

	_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	written := p.read(t, "faq/fr.json")
	require.Contains(t, written, "Pourquoi donc ?")
	assert.Equal(t, []bproject.PulledFile{{File: "faq/fr.json", Item: "faq/en.json", Language: "fr"}},
		bproject.LoadSyncCache(p.conn.project.Layout).Pulled["main"], "the pull records the file it wrote")

	require.NoError(t, os.Remove(target))
	res, err := p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, int64(0), p.asked[len(p.asked)-1], "the pull reads the feed from its start")
	assert.Equal(t, 1, res.FilesWritten)
	assert.Equal(t, written, p.read(t, "faq/fr.json"), "and writes the file again as it was")
	assert.Equal(t, int64(42), p.position(), "the position stands where the feed ends")

	t.Run("a pull with every file in place reads only what changed", func(t *testing.T) {
		_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
		require.NoError(t, err)
		assert.Equal(t, int64(42), p.asked[len(p.asked)-1])
	})

	t.Run("a file whose source is gone too reads only what changed", func(t *testing.T) {
		require.NoError(t, os.Remove(target))
		require.NoError(t, os.Remove(filepath.Join(p.root, "faq", "en.json")))
		_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
		require.NoError(t, err)
		assert.Equal(t, int64(42), p.asked[len(p.asked)-1])
	})
}

// A pull of one language reads the feed from its start for a missing file of
// that language only.
func TestPull_AMissingFileOfAnotherLanguageReadsOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.conn.cache.RecordPulled("main", []string{"de"}, []bproject.PulledFile{{File: "faq/de.json", Item: "faq/en.json", Language: "de"}}, true)
	p.cursor = 42
	p.conn.refs.Consume("main", 42)

	_, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nil})
	require.NoError(t, err)
	assert.Equal(t, int64(42), p.asked[len(p.asked)-1], "the recipe pulls French, and the missing file is German")
}

// quietly pulls when the server has nothing new, and checks that the pull
// changes no file and says nothing.
func quietly(t *testing.T, p *pulling) {
	t.Helper()
	p.served, p.decisions = nil, nil
	before := checkoutFiles(t, p.root)
	res := pullFrom(t, p)
	assert.Empty(t, res.Filled)
	assert.Zero(t, res.FilesWritten)
	assert.Equal(t, before, checkoutFiles(t, p.root))
}

// checkoutFiles reads the documents and the language files of a checkout.
func checkoutFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range []string{"en.json", "nb.json"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err == nil {
			out[name] = string(data)
		}
	}
	return out
}

// The server sends a translation once. What a file lacks of it later comes from
// what the checkout keeps of its earlier pulls, and the pull says so.
func TestPull_FillsInWhatAFileLacks(t *testing.T) {
	const (
		english = `{"done": "Done", "open": "Open", "save": "Save"}` + "\n"
		all     = `{"done": "Ny Done", "open": "Ny Open", "save": "Ny Save"}` + "\n"
	)
	// pulled is a checkout after a pull that brought every translation.
	pulled := func(t *testing.T, files map[string]string) (*wordingServer, *pulling) {
		t.Helper()
		s := newWordingServer(jsonItem())
		p := s.clone(t, map[string]string{"en.json": english})
		s.drafts(t, p, "Ny ")
		for name, body := range files {
			require.NoError(t, writeProjectFile(p.root, name, body))
		}
		pullFrom(t, p)
		p.served = nil
		return s, p
	}
	filled := func(blocks ...string) []venueconn.FilledEdition {
		var out []venueconn.FilledEdition
		for _, b := range blocks {
			out = append(out, venueconn.FilledEdition{File: "nb.json", Block: b, Language: "nb"})
		}
		return out
	}
	set := func(t *testing.T, p *pulling, name, body string) {
		t.Helper()
		require.NoError(t, writeProjectFile(p.root, name, body))
	}

	t.Run("for a file put back as an earlier commit has it", func(t *testing.T) {
		_, p := pulled(t, nil)
		require.Equal(t, all, p.read(t, "nb.json"))
		set(t, p, "nb.json", `{"done": "Ny Done"}`+"\n")
		res := pullFrom(t, p)
		assert.Equal(t, filled("open", "save"), res.Filled)
		assert.Equal(t, 1, res.FilesWritten)
		assert.Zero(t, res.BlocksPulled)
		assert.Equal(t, all, p.read(t, "nb.json"))
		quietly(t, p)
	})

	t.Run("for one that holds the English words", func(t *testing.T) {
		_, p := pulled(t, nil)
		set(t, p, "nb.json", `{"done": "Ny Done", "open": " Open", "save": "Save"}`+"\n")
		assert.Equal(t, filled("open", "save"), pullFrom(t, p).Filled)
		assert.Equal(t, all, p.read(t, "nb.json"))
		quietly(t, p)
	})

	t.Run("for a source text that arrived after its translation", func(t *testing.T) {
		const old = `{"done": "Done", "open": "Open"}` + "\n"
		_, p := pulled(t, map[string]string{"en.json": old})
		require.Equal(t, `{"done": "Ny Done", "open": "Ny Open"}`+"\n", p.read(t, "nb.json"))
		set(t, p, "en.json", english)
		assert.Equal(t, filled("save"), pullFrom(t, p).Filled)
		assert.Equal(t, all, p.read(t, "nb.json"))
		quietly(t, p)
	})

	t.Run("for a source file that arrived after its translations", func(t *testing.T) {
		s := newWordingServer(jsonItem())
		p := s.clone(t, map[string]string{"en.json": english})
		s.drafts(t, p, "Ny ")
		require.NoError(t, os.Remove(filepath.Join(p.root, "en.json")))
		assert.Len(t, pullFrom(t, p).Skipped, 1)
		p.served = nil
		set(t, p, "en.json", english)
		assert.Equal(t, filled("done", "open", "save"), pullFrom(t, p).Filled)
		assert.Equal(t, all, p.read(t, "nb.json"))
		quietly(t, p)
	})

	t.Run("but not where the source file is gone", func(t *testing.T) {
		s, p := pulled(t, nil)
		s.drafts(t, p, "Siste ")
		p.served = p.served[:1]
		require.NoError(t, os.Remove(filepath.Join(p.root, "en.json")))
		set(t, p, "nb.json", `{"done": "Ny Done"}`+"\n")
		var log bytes.Buffer
		was := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		t.Cleanup(func() { slog.SetDefault(was) })
		res := pullFrom(t, p)
		assert.Len(t, res.Skipped, 1)
		assert.Empty(t, res.Filled)
		assert.NotContains(t, log.String(), "could not be compared")
		assert.Equal(t, `{"done": "Ny Done"}`+"\n", p.read(t, "nb.json"))
	})

	t.Run("beside a wording of the file's own, which stays", func(t *testing.T) {
		s, p := pulled(t, nil)
		set(t, p, "nb.json", `{"done": "Fullført", "open": "Ny Open"}`+"\n")
		res := pullFrom(t, p)
		assert.Equal(t, filled("save"), res.Filled)
		assert.Empty(t, res.Held)
		assert.Equal(t, `{"done": "Fullført", "open": "Ny Open", "save": "Ny Save"}`+"\n", p.read(t, "nb.json"))
		quietly(t, p)

		s.drafts(t, p, "Siste ")
		res = pullFrom(t, p)
		require.Len(t, res.Held, 1)
		assert.Equal(t, venueconn.HeldUnsent, res.Held[0].Rule)
		assert.Empty(t, res.Filled)
		assert.Equal(t, `{"done": "Fullført", "open": "Siste Open", "save": "Siste Save"}`+"\n", p.read(t, "nb.json"))
	})

	t.Run("and not a translation of an earlier English text", func(t *testing.T) {
		_, p := pulled(t, nil)
		set(t, p, "en.json", `{"done": "Done", "open": "Open", "save": "Save all"}`+"\n")
		set(t, p, "nb.json", `{"done": "Ny Done", "open": "Ny Open"}`+"\n")
		assert.Empty(t, pullFrom(t, p).Filled)
		assert.NotContains(t, p.read(t, "nb.json"), "Ny Save")
		quietly(t, p)
	})

	// lost is a checkout whose file lacks save, when the server sends change.
	lost := func(t *testing.T, change func(*wordingServer, *pulling, []apiclient.SyncBlock)) (*pulling, *venueconn.PullResult) {
		t.Helper()
		s, p := pulled(t, nil)
		s.drafts(t, p, "Ny ")
		sent := slices.DeleteFunc(p.served, func(b apiclient.SyncBlock) bool { return b.Name != "save" })
		p.served = nil
		set(t, p, "nb.json", `{"done": "Ny Done", "open": "Ny Open"}`+"\n")
		change(s, p, sent)
		return p, pullFrom(t, p)
	}

	t.Run("and not one the server took back", func(t *testing.T) {
		p, res := lost(t, func(_ *wordingServer, p *pulling, sent []apiclient.SyncBlock) {
			sent[0].Targets = nil
			p.served = sent
		})
		assert.Empty(t, res.Filled)
		assert.NotContains(t, p.read(t, "nb.json"), "Ny Save")
		quietly(t, p)
	})

	t.Run("and not one the server has replaced", func(t *testing.T) {
		p, res := lost(t, func(s *wordingServer, p *pulling, _ []apiclient.SyncBlock) {
			s.drafts(t, p, "Siste ")
			p.served = slices.DeleteFunc(p.served, func(b apiclient.SyncBlock) bool { return b.Name != "save" })
		})
		const now = `{"done": "Ny Done", "open": "Ny Open", "save": "Siste Save"}` + "\n"
		assert.Empty(t, res.Filled, "the server sent it")
		assert.Equal(t, now, p.read(t, "nb.json"))
		p.served = nil
		set(t, p, "nb.json", `{"done": "Ny Done", "open": "Ny Open"}`+"\n")
		assert.Equal(t, filled("save"), pullFrom(t, p).Filled)
		assert.Equal(t, now, p.read(t, "nb.json"))
	})

	t.Run("and not one a reviewer rejected", func(t *testing.T) {
		p, res := lost(t, func(_ *wordingServer, p *pulling, sent []apiclient.SyncBlock) {
			p.decisions = []venue.UnitDecision{{ItemName: "en.json", Unit: "save", Variant: "nb", ReviewState: venue.ReviewStateRejected,
				Revision: model.RunsRevision(model.Variant("nb"), apiclient.SyncBlockToBlock(sent[0]).TargetRuns("nb"))}}
		})
		assert.Empty(t, res.Filled)
		require.Len(t, res.Held, 1)
		assert.Equal(t, venueconn.HeldRejected, res.Held[0].Rule)
		assert.NotContains(t, p.read(t, "nb.json"), "Ny Save")
		quietly(t, p)
	})

	t.Run("and one of a text sent with a name withheld as a pull does", func(t *testing.T) {
		// The server holds a mark where the document here has the name.
		s := newWordingServer(jsonItem())
		p := s.clone(t, map[string]string{"en.json": english})
		s.drafts(t, p, "Ny ")
		mark := model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "redaction", Data: "[1]", Equiv: "[1]"}}
		for i, sb := range p.served {
			if sb.Name != "save" {
				continue
			}
			b := apiclient.SyncBlockToBlock(sb)
			b.SetSourceRuns([]model.Run{model.TextR("Save "), mark})
			b.SetTargetRuns("nb", []model.Run{model.TextR("Lagre "), mark})
			p.served[i] = apiclient.BlockToSyncBlock(b, "en.json")
		}
		set(t, p, "en.json", `{"done": "Done", "open": "Open", "save": "Save Acme"}`+"\n")
		held := pullFrom(t, p).Held
		require.Len(t, held, 1)
		const now = `{"done": "Ny Done", "open": "Ny Open", "save": "Save Acme"}` + "\n"
		require.Equal(t, now, p.read(t, "nb.json"))
		p.served = nil
		for range 2 {
			res := pullFrom(t, p)
			assert.Equal(t, held, res.Held)
			assert.Empty(t, res.Filled)
			assert.Equal(t, now, p.read(t, "nb.json"))
		}
	})
}

// A name or "OK" has the same words in both languages. The file holds its
// translation then, so no pull says or writes anything.
func TestPull_ATranslationWithTheEnglishWordsIsNotLacking(t *testing.T) {
	s := newWordingServer(jsonItem())
	p := s.clone(t, map[string]string{"en.json": `{"name": "Acme", "ok": "OK", "save": "Save"}` + "\n"})
	s.drafts(t, p, "")
	res := pullFrom(t, p)
	assert.Empty(t, res.Filled)
	require.Equal(t, `{"name": "Acme", "ok": "OK", "save": "Save"}`+"\n", p.read(t, "nb.json"))
	quietly(t, p)
	quietly(t, p)
	require.NoError(t, writeProjectFile(p.root, "nb.json", `{"save": "Lagre"}`+"\n"))
	p.served = nil
	assert.Len(t, pullFrom(t, p).Filled, 2)
	assert.Equal(t, `{"name": "Acme", "ok": "OK", "save": "Lagre"}`+"\n", p.read(t, "nb.json"))
	quietly(t, p)
}

// In every format a file that holds the English text gets what the pull before
// brought, as that pull wrote it, and the pull after changes nothing.
func TestPull_FillsInWhatAFileLacksInEveryFormat(t *testing.T) {
	for name, tc := range pulledFormats(t) {
		t.Run(name, func(t *testing.T) {
			s := newWordingServer(coreproj.Collection{Path: tc.file, Target: tc.target, Format: &coreproj.FormatSpec{Name: name}})
			p := s.clone(t, map[string]string{tc.file: tc.source})
			s.drafts(t, p, `Så "nå" & `)
			same := 0
			for _, sb := range p.served {
				if b := apiclient.SyncBlockToBlock(sb); wordsOf(b.TargetRuns("nb")) == wordsOf(b.SourceRuns()) {
					same++
				}
			}
			texts := len(p.served) - same
			pullFrom(t, p)
			p.served = nil
			out := strings.ReplaceAll(tc.target, "{lang}", "nb")
			first := p.read(t, out)
			english := tc.source
			if name == "po" {
				// The header of the file is its own.
				english = strings.Replace(english, "\"Content-Type", "\"Language: nb\\n\"\n\"Content-Type", 1)
			}

			require.NoError(t, writeProjectFile(p.root, out, english))
			res := pullFrom(t, p)
			if name == "kbf" {
				// The bundle here holds no edition in Norwegian at all.
				texts += same
			}
			assert.Len(t, res.Filled, texts)
			assert.Empty(t, res.Held)
			again := p.read(t, out)
			if name != "openxml" {
				assert.Equal(t, first, again)
			}
			res = pullFrom(t, p)
			assert.Empty(t, res.Filled)
			assert.Zero(t, res.FilesWritten)
			assert.Equal(t, again, p.read(t, out))

			// Translations with the words of the English text are not lacking.
			s.drafts(t, p, "")
			require.NoError(t, os.Remove(filepath.Join(p.root, filepath.FromSlash(out))))
			assert.Empty(t, pullFrom(t, p).Filled)
			p.served, again = nil, p.read(t, out)
			res = pullFrom(t, p)
			assert.Empty(t, res.Filled)
			assert.Zero(t, res.FilesWritten)
			assert.Equal(t, again, p.read(t, out))
		})
	}
}

// A checkout of three languages gets each where its file lacks it.
func TestPull_FillsInEachLanguage(t *testing.T) {
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	_, err := p.conn.Pull(t.Context(), venueconn.PullOptions{})
	require.NoError(t, err)
	require.NoError(t, writeProjectFile(p.root, "faq/fr.json", "{}\n"))
	res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{Locales: []model.LocaleID{"de"}})
	require.NoError(t, err)
	assert.Empty(t, res.Filled, "the pull is of another language")
	res, err = p.conn.Pull(t.Context(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, []venueconn.FilledEdition{{File: "faq/fr.json", Block: "why", Language: "fr"}}, res.Filled)
	assert.Contains(t, p.read(t, "faq/fr.json"), "Pourquoi donc ?")
}
