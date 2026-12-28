package skills

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The skill kapi init writes is short on purpose: four habits, each in its CLI
// and MCP form, the edit topic named so an agent about to change a file reads
// it first, and a pointer to `kapi help` for the rest. Agent hosts load the
// description at startup and cap it at 1,024 characters.
//
// The recording habit carries what to record and what to leave alone, because
// an agent that reaches kapi from the shell reads this file and nothing else
// about it. The bound is 365 words for that reason.
//
// The file kapi writes into a project is read here too: with the mark at its end
// it has the same front matter and the same text.
func TestSkillIsShort(t *testing.T) {
	source, err := fs.ReadFile(Tree(), "kapi/SKILL.md")
	require.NoError(t, err)
	assert.Less(t, len(strings.Fields(string(source))), 365, "SKILL.md stays under 365 words")
	written := Stamp(source, "1.6.0")
	require.NotEqual(t, string(source), string(written))
	for name, body := range map[string][]byte{"the source": source, "the file in a project": written} {
		t.Run(name, func(t *testing.T) {
			head, ok := strings.CutPrefix(string(body), "---\n")
			require.True(t, ok, "SKILL.md opens with front matter")
			front, text, ok := strings.Cut(head, "\n---\n")
			require.True(t, ok, "the front matter ends")
			var fields map[string]string
			require.NoError(t, yaml.Unmarshal([]byte(front), &fields))
			assert.Equal(t, skillName, fields["name"])
			assert.Len(t, fields, 2, "the front matter has a name and a description")
			require.NotEmpty(t, fields["description"])
			assert.Less(t, len(fields["description"]), 1024)
			assert.True(t, strings.HasPrefix(text, "\n# kapi\n"), "the text follows")
			for _, want := range []string{
				"context_read", "context_search", "context_note",
				"context_session_summary", "check_file", "kapi help",
			} {
				assert.Contains(t, text, want)
			}
		})
	}
}

// Every help topic SKILL.md names is one kapi help prints: an agent that asks
// for a topic the skill named and gets "no help topic" has spent a call on
// nothing.
func TestSkillNamesTopicsThatExist(t *testing.T) {
	body, err := fs.ReadFile(Tree(), "kapi/SKILL.md")
	require.NoError(t, err)
	text := strings.Join(strings.Fields(string(body)), " ")
	_, list, ok := strings.Cut(text, "`kapi help <topic>` prints another topic: ")
	require.True(t, ok, "SKILL.md lists the other help topics")
	list, _, _ = strings.Cut(list, ".")
	names := map[string]bool{}
	for _, tp := range Topics() {
		names[tp.Name] = true
	}
	for _, name := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		if name == "or" {
			continue
		}
		assert.Truef(t, names[name], "SKILL.md names the help topic %q, which kapi help does not print", name)
	}
	assert.Contains(t, text, "`kapi help edit`")
}

// kapi init writes SKILL.md and nothing else.
func TestWiringIsOneFile(t *testing.T) {
	var files []string
	require.NoError(t, fs.WalkDir(Wiring(), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	}))
	assert.Equal(t, []string{"kapi/SKILL.md"}, files)
}

// Every reference file is a topic, and a link from one reference to another
// reads as the command that serves it.
func TestTopics(t *testing.T) {
	names := map[string]Topic{}
	for _, tp := range Topics() {
		names[tp.Name] = tp
		assert.NotEmpty(t, tp.Title, "%s has a title", tp.Name)
	}
	for _, want := range []string{"check", "context", "edit", "growing-context", "i18n", "i18n-react", "i18n-frameworks", "project", "translate", "voice"} {
		assert.Contains(t, names, want)
	}
	assert.Equal(t, "Check what you changed", names["check"].Title)

	text, ok := TopicText("translate")
	require.True(t, ok)
	assert.Contains(t, text, "`kapi help project`")
	assert.NotContains(t, text, "](project.md)")

	_, ok = TopicText("no-such-topic")
	assert.False(t, ok)
}

// A file some kapi release copied into a skill directory is recognised by its
// content: the current references, and the earlier versions the list names.
func TestRetired(t *testing.T) {
	current, err := fs.ReadFile(Tree(), "kapi/references/check.md")
	require.NoError(t, err)
	assert.True(t, Retired(current))
	assert.False(t, Retired([]byte("a person's own notes\n")))
	assert.True(t, Retired([]byte(strings.ReplaceAll(string(current), "\n", "\r\n"))), "line endings make no difference")
	assert.Greater(t, strings.Count(retiredList, "\n"), 30, "the list covers the releases that copied references")
}
