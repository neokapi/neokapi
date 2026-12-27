package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

// kapi exec writes the result over the input when no output is given. A text
// that the script leaves out stays in the file, and the run reports it.
func TestExecScript_ATextLeftOutStaysInTheFile(t *testing.T) {
	for name, content := range map[string]string{
		"t.json":       `{"a": "Keep this", "b": "Drop this"}` + "\n",
		"t.yaml":       "a: Keep this\nb: Drop this\n",
		"t.properties": "a=Keep this\nb=Drop this\n",
		"t.md":         "# Keep this\n\nDrop this\n",
		"t.html":       "<html><body><p>Keep this</p><p>Drop this</p></body></html>\n",
		"t.po":         "msgid \"Keep this\"\nmsgstr \"\"\n\nmsgid \"Drop this\"\nmsgstr \"\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			a := &App{SourceLang: "en"}
			a.InitRegistries()
			path := filepath.Join(t.TempDir(), name)
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

			stderr, err := captureStderr(t, func() error {
				return a.RunToolOnFiles(t.Context(), ToolRunConfig{
					ToolName: "script", Files: []string{path}, InPlace: true, FailOnUnknown: true,
					NewTool: func() (tool.Tool, error) {
						return tools.NewScriptTool(&tools.ScriptConfig{
							Code: `if (part.type === "block" && part.block.source[0].content.text === "Drop this") skip();`,
						}), nil
					},
				})
			})
			require.NoError(t, err)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, content, string(got))
			assert.Contains(t, stderr, "script left out text 2. The file keeps it as the step received it")
		})
	}
}

// acting is text that acts on a terminal: an escape sequence, a line of its own
// and a character that reverses what follows.
const acting = "a\x1b[2Jb\nwarning: c\u202ed"

func assertOneLine(t *testing.T, line string) {
	t.Helper()
	for _, c := range []string{"\x1b", "\n", "\r", "\u202e"} {
		assert.NotContains(t, line, c)
	}
}

func TestKeptTextLines(t *testing.T) {
	many := make([]int, maxLeftOutLines+2)
	for i := range many {
		many[i] = i + 1
	}
	lines := keptTextLines([]flow.LeftOutTexts{
		{Step: "script", Texts: []int{3}},
		{Step: "remove-target", Texts: many},
		{Step: acting + strings.Repeat("x", 200), Texts: []int{1}},
	})
	require.Len(t, lines, 3)
	assert.Equal(t, "script left out text 3. The file keeps it as the step received it", lines[0])
	assert.Equal(t, "remove-target left out texts 1, 2, 3, 4, 5, 6, 7, 8, 9, 10 and 2 more. The file keeps them as the step received them", lines[1])
	assertOneLine(t, lines[2])
	assert.Less(t, len(lines[2]), 150)
	assert.Empty(t, keptTextLines(nil))

	var w bytes.Buffer
	warnKeptTexts(&w)(acting+".json", []flow.LeftOutTexts{{Step: "script", Texts: []int{3}}})
	assertOneLine(t, strings.TrimSuffix(w.String(), "\n"))
}

// reportingTool is a tool that reports texts it did not read and drafts it did
// not keep, in words that came from outside kapi.
type reportingTool struct{ *tool.BaseTool }

func (reportingTool) NotRead() []string {
	return []string{"entity-extract did not look for names in 1 text: the recognizer failed: " + acting}
}

func (reportingTool) FailedDrafts() []aitools.FailedDraft {
	return []aitools.FailedDraft{{UnitKey: acting, Reason: acting}}
}

func TestWarningsAboutTexts_StayOnOneLine(t *testing.T) {
	rt := reportingTool{&tool.BaseTool{ToolName: "reporting"}}
	lines := leftOutLines(rt)
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "the recognizer failed: a")
	assertOneLine(t, lines[0])

	cmd := flowRunCmd(&App{}, "translate")
	var w bytes.Buffer
	cmd.SetErr(&w)
	reportFailedDrafts(cmd, []tool.Tool{rt})
	assert.Contains(t, w.String(), "warning: no draft for a")
	assertOneLine(t, strings.TrimSuffix(w.String(), "\n"))
}
