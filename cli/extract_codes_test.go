package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pre-filled translation is written with the codes of the text it goes into,
// and a merge brings them to the target file: the link and the image of this
// page, and not those of the page the translation was approved for. A PO entry
// holds text without codes, so there the pre-filled words are what is read.
func TestExtract_PrefillKeepsTheLinksAndImagesOfItsText(t *testing.T) {
	const page = "Read [the guide](https://b.example/two) first.\n\nSee ![a chart](two.png) here.\n"

	for format, ext := range map[string]string{"xliff2": "*.xliff", "po": "*.po", "kpz": "*.kpz"} {
		t.Run(format, func(t *testing.T) {
			devenvtest.DataRoot(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			recipe := filepath.Join(dir, "app.kapi")
			require.NoError(t, project.Save(recipe, &project.KapiProject{
				Version:     project.CurrentVersion,
				Name:        "ExtractCodesTest",
				Defaults:    project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}},
				Collections: []project.Collection{{Path: "en/*.md", Format: &project.FormatSpec{Name: "markdown"}, Target: "{lang}/*.md"}},
			}))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, project.StateDirName), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "en"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "en", "page.md"), []byte(page), 0o644))

			code := func(typ, key, open, address, words string) []model.Run {
				return []model.Run{
					model.PcOpenR(model.PcOpenRun{ID: "1", Type: typ, Data: open, Attrs: map[string]string{key: address}}),
					model.TextR(words),
					{PcClose: &model.PcCloseRun{ID: "1", Type: typ, Data: "](" + address + ")"}},
				}
			}
			text := func(before string, code []model.Run, after string) []model.Run {
				return append(append([]model.Run{model.TextR(before)}, code...), model.TextR(after))
			}
			const link, image = "https://a.example/one", "one.png"
			seedProjectMemory(t, dir,
				memory.Entry{ID: "link", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
					"en": text("Read ", code("link:hyperlink", model.AttrHref, "[", link, "the guide"), " first."),
					"nb": text("Les ", code("link:hyperlink", model.AttrHref, "[", link, "guiden"), " først."),
				}},
				memory.Entry{ID: "image", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
					"en": text("See ", code("media:image", model.AttrSrc, "![", image, "a chart"), " here."),
					"nb": text("Se ", code("media:image", model.AttrSrc, "![", image, "et diagram"), " her."),
				}},
			)

			out, err := runExtractCmd(t, recipe, "--format", format, "--out-dir", filepath.Join(dir, "out"))
			require.NoError(t, err, out)
			files, err := filepath.Glob(filepath.Join(dir, "out", ext))
			require.NoError(t, err)
			require.Len(t, files, 1)

			returned := []string{"-i", files[0]}
			switch format {
			case "kpz":
				returned = []string{files[0]}
			case "po":
				po, err := ReadPOForMerge(files[0])
				require.NoError(t, err)
				require.Len(t, po.Blocks, 2)
				assert.Equal(t, "Les guiden først.", po.Blocks[0].MsgStr)
				assert.Equal(t, "Se et diagram her.", po.Blocks[1].MsgStr)
				return
			}
			out, err = runMergeCmd(t, recipe, returned...)
			require.NoError(t, err, out)
			merged, err := os.ReadFile(filepath.Join(dir, "nb", "page.md"))
			require.NoError(t, err)
			assert.Equal(t, "Les [guiden](https://b.example/two) først.\n\nSe ![et diagram](two.png) her.\n", string(merged))
		})
	}
}
