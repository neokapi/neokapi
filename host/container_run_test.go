package host

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

func writeArchive(t *testing.T, path string, entries ...[2]string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := z.Create(e[0])
		require.NoError(t, err)
		_, err = io.WriteString(w, e[1])
		require.NoError(t, err)
	}
	require.NoError(t, z.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

func archiveEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	z, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer z.Close()
	out := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		out[f.Name] = string(data)
	}
	return out
}

// A run over an archive writes every file kapi reads and writes, a Word file
// like a text file. A file it cannot read is kept as it is with a warning, as on
// disk. A file it reads and then fails on fails the run, which writes nothing.
func TestRunToolOnFiles_AnArchive(t *testing.T) {
	word, err := os.ReadFile(filepath.Join("..", "core", "formats", "openxml", "testdata", "simple.docx"))
	require.NoError(t, err)
	unreadable := [2]string{"bad.json", `{"a": "text", oops`}
	upper := func() (tool.Tool, error) {
		return tools.NewCaseTransformTool(&tools.CaseTransformConfig{Mode: "upper", ApplySource: true}), nil
	}
	failing := func() (tool.Tool, error) {
		return nil, errors.New("the provider is away")
	}

	open := func(t *testing.T) *App {
		a := &App{}
		require.NoError(t, a.Init())
		t.Cleanup(a.Shutdown)
		return a
	}
	runOn := func(ctx context.Context, t *testing.T, a *App, cfg ToolRunConfig, entries ...[2]string) (string, error) {
		dir := t.TempDir()
		in, out := filepath.Join(dir, "in.zip"), filepath.Join(dir, "out.zip")
		writeArchive(t, in, entries...)
		cfg.ToolName, cfg.Files, cfg.OutputTemplate = "case-transform", []string{in}, out
		return out, a.RunToolOnFiles(ctx, cfg)
	}
	run := func(t *testing.T, cfg ToolRunConfig, entries ...[2]string) (string, error) {
		return runOn(t.Context(), t, open(t), cfg, entries...)
	}

	t.Run("a Word file is written", func(t *testing.T) {
		out, err := run(t, ToolRunConfig{NewTool: upper}, [2]string{"a.docx", string(word)}, [2]string{"a.md", "one\n"})
		require.NoError(t, err)
		got := archiveEntries(t, out)
		assert.Equal(t, "ONE\n", got["a.md"])
		assert.NotEqual(t, string(word), got["a.docx"])
	})
	t.Run("an unreadable file is kept", func(t *testing.T) {
		out, err := run(t, ToolRunConfig{NewTool: upper}, unreadable, [2]string{"a.md", "one\n"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"bad.json": unreadable[1], "a.md": "ONE\n"}, archiveEntries(t, out))
	})
	t.Run("an unreadable file fails a strict run", func(t *testing.T) {
		out, err := run(t, ToolRunConfig{NewTool: upper, FailOnUnknown: true}, unreadable)
		require.ErrorContains(t, err, "in.zip!bad.json")
		assert.NoFileExists(t, out)
	})
	t.Run("a tool that fails on a file fails the run", func(t *testing.T) {
		out, err := run(t, ToolRunConfig{NewTool: failing}, [2]string{"a.md", "one\n"})
		require.ErrorContains(t, err, "in.zip!a.md: create tool: the provider is away")
		assert.NoFileExists(t, out)
	})
	t.Run("a file that cannot be written fails the run", func(t *testing.T) {
		a := open(t)
		a.FormatReg.RegisterWriter("markdown", func() format.DataFormatWriter { return &brokenWriter{} })
		out, err := runOn(t.Context(), t, a, ToolRunConfig{NewTool: upper}, [2]string{"a.md", "one\n"})
		require.ErrorContains(t, err, "in.zip!a.md")
		require.ErrorContains(t, err, "no room")
		assert.NoFileExists(t, out)
	})
	t.Run("a run cancelled while a file is read ends there", func(t *testing.T) {
		a := open(t)
		ctx, cancel := context.WithCancel(t.Context())
		read := 0
		a.FormatReg.RegisterReader("markdown", func() format.DataFormatReader {
			return &stoppedReader{stop: func() { read++; cancel() }}
		}, format.FormatSignature{Extensions: []string{".md"}}, "Markdown")
		out, err := runOn(ctx, t, a, ToolRunConfig{NewTool: upper}, [2]string{"a.md", "one\n"}, [2]string{"b.md", "two\n"})
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, read, "the second file is not read")
		assert.NoFileExists(t, out)
	})
}

// stoppedReader is a reader whose run is cancelled while it reads.
type stoppedReader struct {
	format.BaseFormatReader
	stop func()
}

func (*stoppedReader) Open(context.Context, *model.RawDocument) error { return nil }
func (*stoppedReader) Close() error                                   { return nil }
func (*stoppedReader) Signature() format.FormatSignature              { return format.FormatSignature{} }

func (r *stoppedReader) Read(ctx context.Context) <-chan model.PartResult {
	r.stop()
	ch := make(chan model.PartResult, 1)
	ch <- model.PartResult{Error: ctx.Err()}
	close(ch)
	return ch
}

// A tool run with no target language writes the file it reads, and an archive
// it reads. It does not do that to a Word file with tracked changes, because
// the write would accept them all.
func TestRunToolOnFiles_TrackedChanges(t *testing.T) {
	word, err := os.ReadFile(filepath.Join("..", "core", "formats", "openxml", "testdata", "tracked-changes.docx"))
	require.NoError(t, err)
	a := &App{}
	require.NoError(t, a.Init())
	t.Cleanup(a.Shutdown)
	dir := t.TempDir()
	doc, archive := filepath.Join(dir, "a.docx"), filepath.Join(dir, "a.zip")
	require.NoError(t, os.WriteFile(doc, word, 0o600))
	writeArchive(t, archive, [2]string{"in/a.docx", string(word)}, [2]string{"a.md", "one\n"})
	run := func(t *testing.T, in, out string) error {
		return a.RunToolOnFiles(t.Context(), ToolRunConfig{
			ToolName: "case-transform", Files: []string{in}, OutputTemplate: out,
			NewTool: func() (tool.Tool, error) {
				return tools.NewCaseTransformTool(&tools.CaseTransformConfig{Mode: "upper", ApplySource: true}), nil
			},
		})
	}

	for _, in := range []string{doc, archive} {
		before, err := os.ReadFile(in)
		require.NoError(t, err)
		require.ErrorContains(t, run(t, in, in), "the file contains tracked changes")
		after, err := os.ReadFile(in)
		require.NoError(t, err)
		assert.Equal(t, before, after)

		copied := filepath.Join(dir, "copy"+filepath.Ext(in))
		require.NoError(t, run(t, in, copied), "a copy leaves the file as it is")
		assert.FileExists(t, copied)
	}
}

// brokenWriter is a writer that writes nothing and says why.
type brokenWriter struct{ format.BaseFormatWriter }

func (*brokenWriter) Write(context.Context, <-chan *model.Part) error { return errors.New("no room") }
