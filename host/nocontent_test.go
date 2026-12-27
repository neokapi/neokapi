package host

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
)

// titleOnly is a Word file with a title in its document properties and no
// text, as a file that holds only pictures reads.
func titleOnly(t *testing.T, title string) string {
	t.Helper()
	from, err := zip.NewReader(bytes.NewReader(docxOf(t)), int64(len(docxOf(t))))
	require.NoError(t, err)
	var out bytes.Buffer
	to := zip.NewWriter(&out)
	for _, f := range from.File {
		require.NoError(t, to.Copy(f))
	}
	w, err := to.Create("docProps/core.xml")
	require.NoError(t, err)
	_, err = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" `+
		`xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>`+title+`</dc:title></cp:coreProperties>`)
	require.NoError(t, err)
	require.NoError(t, to.Close())
	return out.String()
}

// contentFiles writes the four kinds of file a check can find no text in, or
// text, and returns the directory, which becomes the working directory.
func contentFiles(t *testing.T) string {
	t.Helper()
	isolateCheckExecution(t)
	dir := t.TempDir()
	writeCheckInput(t, dir, "a.txt", "Our partners help.\n")
	writeCheckInput(t, dir, "empty.txt", "")
	writeCheckInput(t, dir, "data.json", "{}\n")
	writeCheckInput(t, dir, "pictures.docx", titleOnly(t, "Quarterly review"))
	t.Chdir(dir)
	return dir
}

// checkTextAndJSON runs kapi check over files, forbidding pattern when it is set,
// and returns its text, its report and its exit code.
func checkTextAndJSON(t *testing.T, pattern string, files ...string) (string, check.Report, int) {
	t.Helper()
	run := func(format string) (string, int) {
		cmd := executionCommand(t)
		cmd.Flags().StringSlice("forbid", nil, "")
		if pattern != "" {
			require.NoError(t, cmd.Flags().Set("forbid", pattern))
		}
		cmd.Flags().String("output-format", format, "")
		var out bytes.Buffer
		cmd.SetOut(&out)
		err := (&App{SourceLang: "en"}).RunCheck(cmd, files)
		return out.String(), ExitCode(cmd, err)
	}
	text, code := run("text")
	data, jsonCode := run("json")
	require.Equal(t, code, jsonCode)
	var report check.Report
	require.NoError(t, json.Unmarshal([]byte(data), &report), data)
	return text, report, code
}

const (
	unreadSentence = "Did not run: kapi found no text it can read. (nothing_to_check)"
	emptySentence  = "Did not run: there was nothing in scope to check. (nothing_to_check)"
)

// A check passes only over content it read. A file with nothing in it, one
// with no text and one that holds only document properties each leave the
// check not run, with a sentence that says which of them it is.
func TestCheck_AFileWithNoContentDidNotRun(t *testing.T) {
	contentFiles(t)
	for _, tt := range []struct {
		file, sentence, reason string
		want                   check.NoContentFile
	}{
		{"empty.txt", emptySentence, "empty.txt is empty", check.NoContentFile{Path: "empty.txt", Empty: true}},
		{"data.json", unreadSentence, "data.json contains no text kapi can read", check.NoContentFile{Path: "data.json"}},
		{"pictures.docx", unreadSentence, "pictures.docx contains no text kapi can read, only properties such as its title",
			check.NoContentFile{Path: "pictures.docx", Properties: true}},
	} {
		t.Run(tt.file, func(t *testing.T) {
			text, report, code := checkTextAndJSON(t, "", tt.file)
			assert.Equal(t, ExitNotRun, code)
			assert.Equal(t, check.VerdictDidNotRun, report.Verdict)
			assert.Equal(t, check.CauseNothingToCheck, report.DidNotRunCause)
			assert.Equal(t, 0, report.Target.Blocks)
			assert.Equal(t, []check.NoContentFile{tt.want}, report.Target.NoContent)
			assert.Equal(t, []string{tt.reason}, report.DidNotRun)
			assert.Contains(t, text, tt.sentence)
			assert.Contains(t, text, "  did not run: "+tt.reason+"\n")
			assert.NotContains(t, text, "no content:", "the reason names the file already")
		})
	}
}

// Files with no content leave the verdict to the files beside them, and the
// report names each.
func TestCheck_NamesFilesWithNoContentBesideOthers(t *testing.T) {
	contentFiles(t)
	text, report, code := checkTextAndJSON(t, "", "a.txt", "empty.txt", "data.json", "pictures.docx")
	assert.Equal(t, ExitOK, code)
	assert.Equal(t, check.VerdictPassed, report.Verdict)
	assert.Equal(t, 1, report.Target.Blocks)
	assert.Equal(t, []check.NoContentFile{{Path: "empty.txt", Empty: true}, {Path: "data.json"}, {Path: "pictures.docx", Properties: true}}, report.Target.NoContent)
	assert.Contains(t, text, `  no content: empty.txt is empty
  no content: data.json contains no text kapi can read
  no content: pictures.docx contains no text kapi can read, only properties such as its title
`)

	_, report, _ = checkTextAndJSON(t, "", "a.txt")
	assert.Empty(t, report.Target.NoContent)
}

// A document's properties are checked whether or not the document has text, so
// a finding in a title fails the check.
func TestCheck_AFindingInADocumentPropertyFails(t *testing.T) {
	contentFiles(t)
	text, report, code := checkTextAndJSON(t, "Quarterly", "pictures.docx")
	assert.Equal(t, ExitGate, code)
	assert.Equal(t, check.VerdictFailed, report.Verdict)
	require.Len(t, report.Findings, 1)
	assert.Contains(t, report.Findings[0].Location.Block, "title")
	assert.Contains(t, text, "  no content: pictures.docx contains no text kapi can read")
}

// A list of files with no content longer than the terminal's limit is counted.
func TestWriteNoContent_FoldsALongList(t *testing.T) {
	files := []check.NoContentFile{{Path: "a.json"}, {Path: "b.json"}, {Path: "c.json"}, {Path: "d.json"}}
	var out bytes.Buffer
	writeNoContent(&out, files, 2)
	assert.Equal(t, "  no content: a.json contains no text kapi can read\n  no content: b.json contains no text kapi can read\n  and 2 more files with no content\n", out.String())
}

// contentProject is a project over docs/, which holds the named files of
// contentFiles, and lib/, Go code the recipe declares for its comments.
func contentProject(t *testing.T, names ...string) string {
	t.Helper()
	dir := contentFiles(t)
	root := filepath.Join(dir, "project")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "lib"), 0o755))
	for _, name := range names {
		require.NoError(t, os.Rename(filepath.Join(dir, name), filepath.Join(root, "docs", name)))
	}
	writeCheckInput(t, filepath.Join(root, "lib"), "plain.go", "package lib\n")
	writeCheckInput(t, root, "kapi.yaml", `version: v1
name: no-content
defaults:
  source_language: en
collections:
  - name: docs
    content:
      - path: "docs/*"
  - name: code
    content:
      - path: "lib/*.go"
`)
	t.Chdir(root)
	return root
}

// A check of the project and its gates name the same files, on a first run and
// on one the check cache answers. A code file with no comment was read whole,
// so it is not one of them.
func TestProjectCheck_NamesFilesWithNoContent(t *testing.T) {
	root := contentProject(t, "a.txt", "empty.txt", "data.json", "pictures.docx")
	want := []check.NoContentFile{{Path: "docs/data.json"}, {Path: "docs/empty.txt", Empty: true}, {Path: "docs/pictures.docx", Properties: true}}
	for range 2 {
		report, _, code, _ := bareRun(t, root, nil)
		assert.Equal(t, ExitOK, code)
		assert.Equal(t, 1, report.Target.Blocks)
		assert.Equal(t, want, report.Target.NoContent)
	}

	out, _, code, _ := shipRun(t, root, nil)
	assert.Equal(t, ExitOK, code)
	assert.Equal(t, want, out.noContent())
	var text bytes.Buffer
	require.NoError(t, out.FormatText(&text))
	assert.Contains(t, text.String(), "  no content: docs/pictures.docx contains no text kapi can read, only properties such as its title\n")
}

// The read says whether a file was empty. What becomes of the file afterwards
// changes nothing in the report.
func TestNoContent_TheReadSaysWhetherAFileWasEmpty(t *testing.T) {
	dir := contentFiles(t)
	app := &App{SourceLang: "en"}
	app.InitRegistries()
	for file, after := range map[string]string{"empty.txt": "Our partners help.\n", "data.json": ""} {
		ctx := observeEmptyReads(t.Context())
		blocks, err := app.readBlocksAs(ctx, "", file, "", nil, "en")
		require.NoError(t, err)
		require.Empty(t, blocks)
		writeCheckInput(t, dir, file, after)
		assert.Equal(t, check.NoContentFile{Path: file, Empty: file == "empty.txt"}, noContentFile(ctx, file, file, false))
	}
}

// A project check leaves out a link that leads out of the project, and says
// nothing about the file behind it. A person can name the link on the command
// line, and then kapi reads the file and says what it found.
func TestNoContent_ALinkOutOfTheProject(t *testing.T) {
	root := contentProject(t, "a.txt", "data.json")
	outside := writeCheckInput(t, t.TempDir(), "outside.txt", "")
	link := filepath.Join(root, "docs", "away.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("this system makes no links: %v", err)
	}
	want := []check.NoContentFile{{Path: "docs/data.json"}}

	report, _, code, err := bareRun(t, root, nil)
	require.NoError(t, err)
	assert.Equal(t, ExitOK, code)
	assert.Equal(t, want, report.Target.NoContent)

	out, _, code, err := shipRun(t, root, nil)
	require.NoError(t, err)
	assert.Equal(t, ExitOK, code)
	assert.Equal(t, want, out.noContent())

	report, _, code, _ = bareRun(t, root, []string{filepath.Join("docs", "away.txt")})
	assert.Equal(t, ExitNotRun, code)
	assert.Equal(t, []check.NoContentFile{{Path: "docs/away.txt", Empty: true}}, report.Target.NoContent)
}

func TestProjectCheck_OfFilesWithNoContentDidNotRun(t *testing.T) {
	root := contentProject(t, "pictures.docx")
	report, _, code, err := bareRun(t, root, nil)
	assert.Equal(t, ExitNotRun, code)
	assert.Equal(t, check.CauseNothingToCheck, report.DidNotRunCause)
	require.ErrorContains(t, err, "kapi found no text it can read (nothing_to_check): docs/pictures.docx contains no text kapi can read")

	out, _, code, err := shipRun(t, root, nil)
	assert.Equal(t, ExitNotRun, code)
	assert.Equal(t, check.CauseNothingToCheck, out.DidNotRunCause)
	require.ErrorContains(t, err, "kapi found no text it can read (nothing_to_check): ")
	var text bytes.Buffer
	require.NoError(t, out.FormatText(&text))
	assert.Contains(t, text.String(), unreadSentence)
	assert.Contains(t, text.String(), "docs/pictures.docx contains no text kapi can read, only properties such as its title")
}

// A file's name is text from outside, so a report prints it on one line and
// without the characters a terminal obeys: in the reason a check, its summary
// form or a tool run did not run, and in the line that names the file beside
// others. The JSON keeps the name as it is.
func TestNoContent_PrintsAFileNameAsPlainText(t *testing.T) {
	const name = "a\x1b[2J\nPASS.json"
	const plain = "a [2J PASS.json contains no text kapi can read"
	report := check.BuildReport(check.Target{Kind: "file", NoContent: []check.NoContentFile{{Path: name}}}, nil)
	beside := check.BuildReport(check.Target{Kind: "file", Blocks: 1, NoContent: report.Target.NoContent}, nil)
	summary := report
	summary.Warnings = make([]check.Warning, 2)

	for form, write := range map[string]func(w io.Writer){
		"check":          func(w io.Writer) { require.NoError(t, checkReport{Report: report}.FormatText(w)) },
		"check, summary": func(w io.Writer) { require.NoError(t, checkReport{Report: summary, limit: 1}.FormatText(w)) },
		"check of more":  func(w io.Writer) { require.NoError(t, checkReport{Report: beside}.FormatText(w)) },
		"tool run":       newFindingsReport(report).FormatTable,
	} {
		var out bytes.Buffer
		write(&out)
		assert.Contains(t, out.String(), plain, form)
		assert.NotContains(t, out.String(), "\x1b", form)
	}

	data, err := json.Marshal(report)
	require.NoError(t, err)
	var read check.Report
	require.NoError(t, json.Unmarshal(data, &read))
	assert.Equal(t, name, read.Target.NoContent[0].Path)
}

// The same name on disk, read through kapi check and through a tool run.
func TestNoContent_AFileNamedForATerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows allows no control character in a file name")
	}
	const name = "a\x1b[2J\nPASS.json"
	dir := contentFiles(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o644))
	text, report, code := checkTextAndJSON(t, "", name)
	assert.Equal(t, ExitNotRun, code)
	assert.NotContains(t, text, "\x1b")
	assert.Contains(t, text, "a [2J PASS.json contains no text kapi can read")
	assert.Equal(t, name, report.Target.NoContent[0].Path)
}
