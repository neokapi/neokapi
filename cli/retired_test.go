package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRetiredVerbs_NameTheirReplacement: each verb folded into another fails
// with one line naming the command that does what was typed, and does nothing
// else.
func TestRetiredVerbs_NameTheirReplacement(t *testing.T) {
	isolateHelp(t)
	t.Setenv("KAPI_NO_PROJECT", "1")
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"look"}, "kapi look is now kapi explain"},
		{[]string{"look", "--json"}, "kapi look is now kapi explain"},
		{[]string{"look", "docs/guide.md"}, "kapi look is now kapi explain"},
		{[]string{"look", "--help"}, "kapi look is now kapi explain"},
		{[]string{"info"}, "kapi info is now kapi pack --dry-run"},
		{[]string{"info", "-p", "site", "--json"}, "kapi info is now kapi pack --dry-run"},
		{[]string{"info", "handoff.kpz"}, "kapi info <file.kpz> is now kapi unpack --list <file.kpz>"},
		{[]string{"info", "--output-format", "json", "handoff.kpz"}, "kapi info <file.kpz> is now kapi unpack --list <file.kpz>"},
		{[]string{"stats"}, "kapi stats is now kapi inspect --stats"},
		{[]string{"stats", "--output-format", "json", "a.json"}, "kapi stats is now kapi inspect --stats"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			out, err := runRootErr(t, tt.args...)
			require.Error(t, err)
			assert.Equal(t, tt.want, err.Error())
			assert.Equal(t, ExitUsage, ExitCode(nil, err), "a retired verb exits non-zero as a usage error")
			assert.Empty(t, out, "a retired verb prints nothing but its error")
		})
	}
}

// TestRetiredVerbs_HiddenFromHelp: the retired verbs answer, but no help page
// lists them, and status keeps its place.
func TestRetiredVerbs_HiddenFromHelp(t *testing.T) {
	isolateHelp(t)
	t.Setenv("KAPI_NO_PROJECT", "1")
	rows := commandRows(strings.Split(runRoot(t, "help", "--all"), "\n"))
	for _, name := range []string{"look", "info", "stats"} {
		assert.NotContains(t, rows, name, "%s is retired and stays off the help", name)
	}
	assert.Contains(t, rows, ExplainVerb)
	assert.Contains(t, rows, "status")
}

// TestPackDryRunAndUnpackList_RefuseTheOtherSubject: pack --dry-run reports
// a project and unpack --list an archive; each names the other for the wrong
// subject.
func TestPackDryRunAndUnpackList_RefuseTheOtherSubject(t *testing.T) {
	isolateHelp(t)
	t.Setenv("KAPI_NO_PROJECT", "1")
	_, err := runRootErr(t, "pack", "--dry-run", "work.kpz")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kapi unpack --list <file.kpz>")
	assert.Equal(t, ExitUsage, ExitCode(nil, err))

	_, err = runRootErr(t, "unpack", "--list", "notes.md")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--list expects a .kpz archive")
	assert.Equal(t, ExitUsage, ExitCode(nil, err))
}

// TestInspectStats_RefusesRecordFlags: --stats prints counts, so the flags that
// shape records refuse to run beside it.
func TestInspectStats_RefusesRecordFlags(t *testing.T) {
	isolateHelp(t)
	t.Setenv("KAPI_NO_PROJECT", "1")
	for _, args := range [][]string{
		{"inspect", "--stats", "--jsonl", "a.json"},
		{"inspect", "--stats", "--render", "html", "a.json"},
	} {
		_, err := runRootErr(t, args...)
		require.Error(t, err, "%v", args)
		assert.Equal(t, ExitUsage, ExitCode(nil, err), "%v", args)
	}
}
