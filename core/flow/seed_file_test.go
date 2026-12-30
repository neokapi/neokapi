package flow_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
)

// busyCache is a document cache that another run is recording into, so a run
// reads the file itself.
type busyCache struct{}

func (busyCache) OpenDocument(string, string) flow.CachedDocument             { return nil }
func (busyCache) RecordDocument(string, string, string) flow.DocumentRecorder { return nil }

// SeedBlockState gets each block with the file it was read from, whichever way
// the run reads the file.
func TestFileRunner_SeedBlockStateGetsTheFile(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	files := map[string][]byte{"t.adoc": []byte("= Title\n\nKeep this\n")}
	for name, content := range leftOutFiles {
		files[name] = []byte(content)
	}
	docx, err := os.ReadFile("../formats/openxml/testdata/simple.docx")
	require.NoError(t, err)
	files["t.docx"] = docx

	caches := map[string]flow.PartCache{"no cache": nil, "cache": newMemPartCache(), "busy cache": busyCache{}}
	for name, content := range files {
		for cached, cache := range caches {
			for _, out := range []string{"out" + filepath.Ext(name), "out.html"} {
				t.Run(name+"/"+cached+"/"+out, func(t *testing.T) {
					t.Chdir(t.TempDir())
					require.NoError(t, os.Mkdir("src", 0o755))
					in := filepath.Join("src", name)
					require.NoError(t, os.WriteFile(in, content, 0o644))
					var seen []string
					runner := flow.NewFileRunner(flow.FileRunnerConfig{
						FormatReg: reg, SourceLocale: "en", PartCache: cache,
						SeedBlockState: func(path string, _ *model.Block) { seen = append(seen, path) },
					})
					require.NoError(t, runner.RunFile(t.Context(), "copy", []tool.Tool{&tool.BaseTool{ToolName: "copy"}}, in, out, "fr"))
					require.NotEmpty(t, seen)
					assert.Equal(t, []string{in}, slices.Compact(seen))
				})
			}
		}
	}
}
