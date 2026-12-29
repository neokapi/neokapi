package source

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// projectionProject translates msgs/en.json into a file of another format.
func projectionProject(t *testing.T, target string, pages ...apiclient.RichPullResponse) *gateProject {
	t.Helper()
	p := newGateProject(t)
	p.conn.project.Recipe.Collections = []coreproj.Collection{
		{Path: "msgs/en.json", Target: target, Format: &coreproj.FormatSpec{Name: "json"}},
	}
	p.feed = staleFeed(pages...)
	return p
}

func pageOf(blocks ...apiclient.SyncBlock) apiclient.RichPullResponse {
	return apiclient.RichPullResponse{Blocks: blocks}
}

// TestPull_ProjectionKeepsTheTextsItWasNotSent pins that a pull which brings
// one changed translation loses none of the others from a file in another
// format than its source, which its writer writes whole.
func TestPull_ProjectionKeepsTheTextsItWasNotSent(t *testing.T) {
	for name, target := range map[string]string{
		"a format that names its texts":  "out/{lang}.yaml",
		"a format that numbers them":     "out/{lang}.txt",
		"a format that cannot be read":   "out/{lang}.mo",
		"a format that holds the source": "out/{lang}.xlf",
		"a catalog keyed by the source":  "out/{lang}.po",
	} {
		t.Run(name, func(t *testing.T) {
			p := projectionProject(t, target, pageOf(savedBlock(), doneBlock("Done", "Gjort", "Done")), pageOf(doneBlock("Done", "Ferdig", "Done")), pageOf())
			file := "out/nb" + filepath.Ext(target)

			res := pullNb(t, p)
			assert.Equal(t, 1, res.FilesWritten)
			assert.Contains(t, p.read(t, file), "Lagret i {path}")
			assert.Contains(t, p.read(t, file), "Gjort")

			res = pullNb(t, p)
			assert.Equal(t, 1, res.FilesWritten)
			after := p.read(t, file)
			assert.Contains(t, after, "Lagret i {path}", "the pull was not sent this text")
			assert.Contains(t, after, "Ferdig")
			assert.NotContains(t, after, "Gjort")

			res = pullNb(t, p)
			assert.Zero(t, res.FilesWritten)
			assert.Equal(t, after, p.read(t, file))
		})
	}
}

// TestPull_ProjectionKeepsWhatItsFileHolds pins that a text the pull brings no
// translation for keeps the file's own.
func TestPull_ProjectionKeepsWhatItsFileHolds(t *testing.T) {
	write := func(t *testing.T, p *gateProject, name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(p.root, filepath.FromSlash(name)), []byte(body), 0o644))
	}
	stale := doneBlock("Done", "Slett alt", "Delete all")
	saved := func(target string) apiclient.SyncBlock {
		b := savedBlock()
		edited := apiclient.SyncBlockToBlock(b)
		e, _ := edited.TargetEdition("nb")
		e.Runs = []model.Run{model.TextR(target)}
		edited.SetTargetEdition(model.EditionKey{Locale: "nb"}, e)
		return apiclient.BlockToSyncBlock(edited, "msgs/en.json")
	}

	t.Run("a correction somebody made in it", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.yaml", pageOf(savedBlock(), doneBlock("Done", "Gjort", "Done")), pageOf(doneBlock("Done", "Ferdig", "Done")))
		pullNb(t, p)
		write(t, p, "out/nb.yaml", "saved: Lagra i {path}\ndone: Gjort\n")
		pullNb(t, p)
		assert.YAMLEq(t, "saved: Lagra i {path}\ndone: Ferdig\n", p.read(t, "out/nb.yaml"))
	})

	t.Run("the earlier translation of a held one", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.yaml", pageOf(savedBlock(), doneBlock("Delete all", "Slett alt", "Delete all")), pageOf(stale), pageOf(saved("Lagra i {path}")), pageOf(doneBlock("Done", "Ferdig", "Done")))
		write(t, p, "msgs/en.json", `{"saved": "Saved to {path}", "done": "Delete all"}`)
		assert.Empty(t, pullNb(t, p).Held)
		write(t, p, "msgs/en.json", `{"saved": "Saved to {path}", "done": "Done"}`)
		assert.Empty(t, pullNb(t, p).Held, "the file has the words already")
		assert.YAMLEq(t, "saved: Lagret i {path}\ndone: Slett alt\n", p.read(t, "out/nb.yaml"))
		assert.Empty(t, pullNb(t, p).Held, "the file has the words already")
		assert.YAMLEq(t, "saved: Lagra i {path}\ndone: Slett alt\n", p.read(t, "out/nb.yaml"))
		assert.Empty(t, pullNb(t, p).Held)
		assert.YAMLEq(t, "saved: Lagra i {path}\ndone: Ferdig\n", p.read(t, "out/nb.yaml"))
	})

	t.Run("the whole file when it cannot be read back and a translation is held", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.mo", pageOf(savedBlock(), doneBlock("Delete all", "Slett alt", "Delete all")), pageOf(stale, saved("Lagra i {path}")), pageOf(), pageOf(doneBlock("Done", "Ferdig", "Done")))
		write(t, p, "msgs/en.json", `{"saved": "Saved to {path}", "done": "Delete all"}`)
		pullNb(t, p)
		first := p.read(t, "out/nb.mo")
		write(t, p, "msgs/en.json", `{"saved": "Saved to {path}", "done": "Done"}`)
		for range 2 {
			res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
			require.NoError(t, err)
			require.Len(t, res.Held, 1)
			assert.Equal(t, "done", res.Held[0].Block)
			require.Len(t, res.Unwritten, 1, "the pull names the translation the file waits for")
			assert.Equal(t, "saved", res.Unwritten[0].Block)
			assert.Equal(t, "out/nb.mo was left as it is: its blocks cannot be read back, and it may contain an earlier translation of block done, which the pull does not write", res.Unwritten[0].Reason)
			assert.Zero(t, res.FilesWritten)
			assert.Equal(t, first, p.read(t, "out/nb.mo"))
		}
		assert.Equal(t, 1, pullNb(t, p).FilesWritten)
		assert.Contains(t, p.read(t, "out/nb.mo"), "Lagra i {path}")
		assert.Contains(t, p.read(t, "out/nb.mo"), "Ferdig")
	})
}

// TestPull_ProjectionThatDoesNotReadStaysAsItIs pins that a pull writes over no
// file somebody left half edited: the pull says so and tries again.
func TestPull_ProjectionThatDoesNotReadStaysAsItIs(t *testing.T) {
	p := projectionProject(t, "out/{lang}.yaml", pageOf(savedBlock(), doneBlock("Done", "Gjort", "Done")), pageOf(doneBlock("Done", "Ferdig", "Done")))
	pullNb(t, p)
	const broken = "saved: Lagra i {path}\n<<<<<<< HEAD\ndone: Gjort\n"
	file := filepath.Join(p.root, "out", "nb.yaml")
	require.NoError(t, os.WriteFile(file, []byte(broken), 0o644))

	res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
	require.NoError(t, err)
	assert.Equal(t, broken, p.read(t, "out/nb.yaml"))
	require.Len(t, res.Unwritten, 1)
	assert.Contains(t, res.Unwritten[0].Reason, "out/nb.yaml was left as it is: it cannot be read: ")

	require.NoError(t, os.WriteFile(file, []byte("saved: Lagra i {path}\ndone: Gjort\n"), 0o644))
	pullNb(t, p)
	assert.YAMLEq(t, "saved: Lagra i {path}\ndone: Ferdig\n", p.read(t, "out/nb.yaml"))
}

// TestPull_ProjectionOfAReleaseIsWrittenAnew pins that a pull at a release tag
// writes what the tag holds and nothing the file held before.
func TestPull_ProjectionOfAReleaseIsWrittenAnew(t *testing.T) {
	p := projectionProject(t, "out/{lang}.yaml", pageOf(savedBlock(), doneBlock("Done", "Gjort", "Done")))
	p.tagged["v1"] = []apiclient.SyncBlock{savedBlock()}
	pullNb(t, p)
	_, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, At: "v1"})
	require.NoError(t, err)
	assert.YAMLEq(t, "saved: Lagret i {path}\ndone: Done\n", p.read(t, "out/nb.yaml"))
}

// TestPull_AnUnchangedProjectionIsStillOnePullWrote pins that a pull which
// finds a file as it would write it writes nothing, and a later pull still
// writes the file again once it is gone.
func TestPull_AnUnchangedProjectionIsStillOnePullWrote(t *testing.T) {
	p := projectionProject(t, "out/{lang}.yaml")
	p.feed = func(string) apiclient.RichPullResponse {
		return apiclient.RichPullResponse{Cursor: 1, Blocks: []apiclient.SyncBlock{savedBlock(), doneBlock("Done", "Gjort", "Done")}}
	}
	pullNb(t, p)
	res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, Force: true})
	require.NoError(t, err)
	assert.Zero(t, res.FilesWritten)
	require.NoError(t, os.Remove(filepath.Join(p.root, "out", "nb.yaml")))
	assert.NotEmpty(t, p.conn.missingTargets([]string{"nb"}))
}

// TestPull_ProjectionWithoutEarlierTranslationsReadsThemAgain pins that a
// checkout which lost the last known translations writes no file from the one
// text that changed: it reads the whole feed.
func TestPull_ProjectionWithoutEarlierTranslationsReadsThemAgain(t *testing.T) {
	p := projectionProject(t, "out/{lang}.mo")
	var cursors []string
	p.feed = func(cursor string) apiclient.RichPullResponse {
		cursors = append(cursors, cursor)
		page := pageOf(savedBlock(), doneBlock("Done", "Ferdig", "Done"))
		if len(cursors) == 1 {
			page = pageOf(savedBlock(), doneBlock("Done", "Gjort", "Done"))
		} else if cursor != "0" && cursor != "" {
			page = pageOf(doneBlock("Done", "Ferdig", "Done"))
		}
		page.Cursor = int64(len(cursors))
		return page
	}
	pullNb(t, p)
	require.NoError(t, os.Remove(p.conn.lastKnownPath("", "")))
	pullNb(t, p)
	assert.Contains(t, p.read(t, "out/nb.mo"), "Lagret i {path}")
	assert.Contains(t, p.read(t, "out/nb.mo"), "Ferdig")
	assert.Equal(t, cursors[0], cursors[1], "the second pull starts the feed again")
	pullNb(t, p)
	assert.NotEqual(t, cursors[0], cursors[2], "and the next one goes on from there")
}

// TestPull_OneFileTakesOneLanguage pins a target that several languages of the
// project share: the pull writes the first of them, keeps it on later pulls,
// and names each translation into another one with the way out.
func TestPull_OneFileTakesOneLanguage(t *testing.T) {
	both := func() apiclient.SyncBlock {
		b := &model.Block{ID: "row-done", Name: "done", Translatable: true, SourceLocale: "en"}
		b.SetSourceText("Done")
		for loc, words := range map[model.LocaleID]string{"nb": "Ferdig", "ja": "完了"} {
			b.SetTargetEdition(model.EditionKey{Locale: loc}, model.Edition{Runs: []model.Run{model.TextR(words)}, Derived: &model.Derivation{Rev: sourceRev("Done")}})
		}
		return apiclient.BlockToSyncBlock(b, "msgs/en.json")
	}
	for name, file := range map[string]string{
		"a file of the source's format": "out/all.json",
		"another format":                "out/all.yaml",
		"a catalog":                     "out/all.po",
	} {
		t.Run(name, func(t *testing.T) {
			p := projectionProject(t, file, pageOf(both()), pageOf(both()))
			// The change service reads the recipe from its file.
			require.NoError(t, p.conn.project.Recipe.Save(p.conn.project.RecipePath()))
			var after string
			for range 2 {
				res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{})
				require.NoError(t, err)
				if after == "" {
					after = p.read(t, file)
				}
				assert.Equal(t, after, p.read(t, file))
				require.Len(t, res.Unwritten, 1, "%+v", res.Unwritten)
				left := res.Unwritten[0]
				assert.Equal(t, "ja", left.Language)
				assert.Equal(t, file, left.File)
				assert.Contains(t, left.Reason, "is the nb and ja target of msgs/en.json")
				assert.Contains(t, left.Reason, file)
				assert.Contains(t, left.Reason, "{lang}")
			}
			assert.Contains(t, after, "Ferdig")
			assert.NotContains(t, after, "完了")
		})
	}
}

// TestPull_AFileThatNamesTheSourceLanguage pins that a pull writes into a file
// whose header names the project's source language, and that the text beside a
// source of such a catalog never reaches a translated file of its own.
func TestPull_AFileThatNamesTheSourceLanguage(t *testing.T) {
	entry := func(id, str string) string { return "\nmsgid \"" + id + "\"\nmsgstr \"" + str + "\"\n" }
	const header = "msgid \"\"\nmsgstr \"\"\n\"Language: da\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n"
	write := func(t *testing.T, p *gateProject, name, body string) {
		t.Helper()
		file := filepath.Join(p.root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(body), 0o644))
	}
	t.Run("the translated file", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.po", pageOf(savedBlock(), doneBlock("Done", "Ferdig", "Done")))
		p.conn.project.Recipe.Defaults.SourceLanguage = "da"
		require.NoError(t, p.conn.project.Recipe.Save(p.conn.project.RecipePath()))
		write(t, p, "out/nb.po", header+entry("Saved to {path}", "")+entry("Done", ""))
		pullNb(t, p)
		assert.Contains(t, p.read(t, "out/nb.po"), "Ferdig")
	})
	t.Run("the text beside a source", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.yaml", pageOf())
		p.conn.project.Recipe.Defaults.SourceLanguage = "da"
		p.conn.project.Recipe.Collections = []coreproj.Collection{
			{Path: "msgs/da.po", Target: "out/{lang}.yaml", Format: &coreproj.FormatSpec{Name: "po"}},
		}
		require.NoError(t, p.conn.project.Recipe.Save(p.conn.project.RecipePath()))
		write(t, p, "msgs/da.po", header+entry("button.save", "Gem filen")+entry("button.close", "Luk"))
		read, err := p.conn.readBlocks(t.Context(), filepath.Join(p.root, "msgs", "da.po"), "po")
		require.NoError(t, err)
		at := slices.IndexFunc(read, func(b *model.Block) bool { return b.SourceText() == "button.close" })
		require.GreaterOrEqual(t, at, 0)
		read[at].SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{Runs: []model.Run{model.TextR("Lukk")}})
		p.feed = staleFeed(pageOf(apiclient.BlockToSyncBlock(read[at], "msgs/da.po")))
		assert.Empty(t, pullNb(t, p).Held)
		got := p.read(t, "out/nb.yaml")
		assert.Contains(t, got, "Lukk")
		assert.NotContains(t, got, "Gem filen")
	})
}

// TestPull_AFileKeepsItsLanguage pins what a pull does with a file that names
// its language otherwise than the project does: another spelling stays, and a
// file in another language stays as it is.
func TestPull_AFileKeepsItsLanguage(t *testing.T) {
	const held = "msgid \"\"\nmsgstr \"\"\n\"Language: %s\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Done\"\nmsgstr \"Gjort\"\n"
	write := func(t *testing.T, p *gateProject, language string) string {
		body := strings.Replace(held, "%s", language, 1)
		require.NoError(t, os.MkdirAll(filepath.Join(p.root, "out"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(p.root, "out", "nb.po"), []byte(body), 0o644))
		return body
	}
	page := func() apiclient.RichPullResponse { return pageOf(savedBlock(), doneBlock("Done", "Ferdig", "Done")) }

	t.Run("another spelling", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.po", page())
		write(t, p, "nb_NO")
		pullNb(t, p)
		after := p.read(t, "out/nb.po")
		assert.Contains(t, after, `"Language: nb_NO\n"`)
		assert.Contains(t, after, "Ferdig")
	})
	t.Run("another language", func(t *testing.T) {
		p := projectionProject(t, "out/{lang}.po", page())
		before := write(t, p, "no")
		res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
		require.NoError(t, err)
		assert.Equal(t, before, p.read(t, "out/nb.po"))
		require.Len(t, res.Unwritten, 2)
		for _, left := range res.Unwritten {
			assert.Contains(t, left.Reason, "out/nb.po was left as it is: it contains translations into no, ")
		}
	})
}
