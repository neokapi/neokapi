package flow_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RunFile writes the format of the input, the one another extension calls for,
// or the one the configuration sets whatever the extension.
func TestFileRunner_WriterFormat(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	for _, tt := range []struct {
		name, output string
		format       registry.FormatID
		head         string
	}{
		{"same extension", "qps.json", "", "{"},
		{"another extension", "qps.xliff", "", "<?xml"},
		{"extension without a format", "qps.draft", "", "{"},
		{"configured format", "qps.txt", "xliff", "<?xml"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			input, output := filepath.Join(dir, "en.json"), filepath.Join(dir, tt.output)
			require.NoError(t, os.WriteFile(input, []byte(`{"a":"Hello"}`), 0o644))
			runner := flow.NewFileRunner(flow.FileRunnerConfig{FormatReg: reg, SourceLocale: "en", WriterFormat: tt.format})

			require.NoError(t, runner.RunFile(t.Context(), "pseudo", pseudoTools(t, "qps"), input, output, "qps"))

			got, err := os.ReadFile(output)
			require.NoError(t, err)
			assert.Truef(t, strings.HasPrefix(string(got), tt.head), "%s", got)
		})
	}
}

// A run that keeps nothing sends every block through the tools and writes no
// file. It takes no persistent store, where the tools would keep their work.
func TestFileRunner_RunFileDiscard(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	dir := t.TempDir()
	input := filepath.Join(dir, "en.json")
	require.NoError(t, os.WriteFile(input, []byte(`{"a":"Hello","b":"World"}`), 0o644))

	recorder := flow.NewTraceRecorder()
	runner := flow.NewFileRunner(flow.FileRunnerConfig{FormatReg: reg, SourceLocale: "en", Recorder: recorder})
	require.NoError(t, runner.RunFileDiscard(t.Context(), "pseudo", pseudoTools(t, "qps"), input, "qps"))
	assert.NotEmpty(t, recorder.Events(), "the blocks go through the run")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "only the input is there")

	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	defer store.Close()
	err = flow.NewFileRunner(flow.FileRunnerConfig{FormatReg: reg, SourceLocale: "en", Store: store}).
		RunFileDiscard(t.Context(), "pseudo", pseudoTools(t, "qps"), input, "qps")
	require.ErrorContains(t, err, "takes no persistent block store")
}
