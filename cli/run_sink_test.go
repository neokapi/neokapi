package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run writes where `--explain` says it does, for every output that -o or the
// sink: of a flow can give.
func TestRun_WritesWhereExplainSays(t *testing.T) {
	const xliffHead = `<?xml version="1.0" encoding="UTF-8"?>` + "\n<xliff "
	a := filepath.Join("src", "locales", "en", "messages.json")
	b := filepath.Join("src", "locales", "en", "b.json")

	tests := []struct {
		name   string
		sink   string // sink: of the flow
		inputs []string
		output string            // -o
		plan   string            // what --explain prints after the arrow
		files  map[string]string // each file written, with how it starts
		stored bool
	}{
		{name: "none", inputs: []string{a}, output: "none", plan: "none"},
		{name: "none for several files", inputs: []string{a, b}, output: "none", plan: "none"},
		{name: "store", inputs: []string{a}, output: "store:", plan: "store", stored: true},
		{name: "store for several files", inputs: []string{a, b}, output: "store", plan: "store", stored: true},
		{name: "no output in a project", inputs: []string{a}, plan: "store", stored: true},
		{
			name: "interchange scheme", inputs: []string{a}, output: "xliff:hand.txt",
			plan: "interchange(hand.txt)", files: map[string]string{"hand.txt": xliffHead}, stored: true,
		},
		{
			name: "interchange extension", inputs: []string{a}, output: "hand.xliff",
			plan: "interchange(hand.xliff)", files: map[string]string{"hand.xliff": xliffHead}, stored: true,
		},
		{
			name: "interchange for several files", inputs: []string{a, b}, output: "xliff:out/{name}.txt",
			plan:   "interchange(out/{name}.txt)",
			files:  map[string]string{"out/messages.txt": xliffHead, "out/b.txt": xliffHead},
			stored: true,
		},
		{
			name: "file named like a scheme", inputs: []string{a}, output: "file:none.json",
			plan: "file(none.json)", files: map[string]string{"none.json": "{"}, stored: true,
		},
		{name: "flow with sink none", sink: "none", inputs: []string{a}, plan: "none"},
		{
			name: "flow with sink file", sink: "file", inputs: []string{a}, plan: "file",
			files: map[string]string{"src/locales/qps/messages.json": "{"}, stored: true,
		},
		{
			name: "-o wins over the sink of the flow", sink: "none", inputs: []string{a}, output: "x.json",
			plan: "file(x.json)", files: map[string]string{"x.json": "{"}, stored: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := processOnlyApp(t)
			recipe, _, root := processOnlyProjectFixture(t, []model.LocaleID{"qps"})
			writeJSONSource(t, root, "src/locales/en/b.json", `{"farewell":"Goodbye."}`)
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Flows["pseudo"].Sink = tt.sink
			require.NoError(t, project.Save(recipe, proj))
			t.Chdir(root)

			flags := []string{"--target-lang", "qps"}
			for _, in := range tt.inputs {
				flags = append(flags, "-i", in)
			}
			if tt.output != "" {
				flags = append(flags, "-o", tt.output)
			}
			before := sinkTree(t, root)

			plan, err := runRunCmd(t, app, recipe, "pseudo", append(flags, "--explain")...)
			require.NoError(t, err, plan)
			lines := strings.Split(strings.TrimSpace(plan), "\n")
			require.Len(t, lines, len(tt.inputs)+1, plan)
			for i, in := range tt.inputs {
				assert.Equal(t, "flow pseudo: file("+in+") → "+tt.plan, lines[i])
			}
			assert.Equal(t, before, sinkTree(t, root), "--explain writes nothing")

			out, err := runRunCmd(t, app, recipe, "pseudo", flags...)
			require.NoError(t, err, out)

			after := sinkTree(t, root)
			for path, content := range before {
				assert.Equal(t, content, after[path], "%s keeps its bytes", path)
				delete(after, path)
			}
			for path, head := range tt.files {
				assert.Truef(t, strings.HasPrefix(after[path], head), "%s starts with %q: %.80q", path, head, after[path])
				delete(after, path)
			}
			assert.Empty(t, after, "the run writes the files of its sink and no other")
			assert.Equal(t, tt.stored, storeOverlayCount(t, recipe, "targets/qps") > 0, "translations in the project")
		})
	}
}

// An output the run cannot write stops the run and its plan, before a file is
// read or written.
func TestRun_RefusesAnOutputItCannotWrite(t *testing.T) {
	tests := []struct {
		name, sink, output, want string
	}{
		{"no writer for the scheme", "", "tbx:t.tbx", "`-o tbx:t.tbx`: kapi has no writer for this format"},
		{"no writer for the extension", "", "t.tbx", "`-o t.tbx`: kapi has no writer for this format"},
		{"interchange with no file", "", "xliff", "`-o xliff` needs a file"},
		{"none with a path", "", "none:x", "`-o none:x`: none writes nothing"},
		{"store with a path", "", "store:work.kpz", "kapi extract <sources> -o work.kpz"},
		{"sink of the flow with no file", "xliff", "", "`sink: xliff` needs a file"},
		{"sink of the flow with a path", "file:../out.json", "", "`sink: file:../out.json`: a flow gives the kind of its output and no path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := processOnlyApp(t)
			recipe, src, root := processOnlyProjectFixture(t, []model.LocaleID{"qps"})
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Flows["pseudo"] = &flow.StepsSpec{Sink: tt.sink, Steps: proj.Flows["pseudo"].Steps}
			require.NoError(t, project.Save(recipe, proj))
			before := sinkTree(t, root)

			flags := []string{"-i", filepath.Join(root, src), "--target-lang", "qps"}
			if tt.output != "" {
				flags = append(flags, "-o", tt.output)
			}
			for _, mode := range [][]string{{"--explain"}, nil} {
				_, err := runRunCmd(t, app, recipe, "pseudo", append(flags, mode...)...)
				require.ErrorContains(t, err, tt.want)
			}
			assert.Equal(t, before, sinkTree(t, root))
			_, err = os.Stat("none")
			assert.True(t, os.IsNotExist(err))
		})
	}
}

// sinkTree reads every file under root, by its path in it.
func sinkTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return files
}
