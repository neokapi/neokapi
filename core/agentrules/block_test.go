package agentrules

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const section = StartLine + "\n## Writing rules\n\n- Space, not \"Workspace\"\n" + End + "\n"

func TestRemove(t *testing.T) {
	tests := []struct {
		name    string
		doc     string
		want    string
		removed bool
	}{
		{name: "nothing to remove", doc: "# P\n", want: "# P\n"},
		{name: "section alone", doc: section, want: "", removed: true},
		{name: "keeps the person's text", doc: "# P\n\nNotes.\n\n" + section, want: "# P\n\nNotes.\n", removed: true},
		{
			name:    "text on both sides",
			doc:     "# P\n\n" + section + "\nMore notes.\n",
			want:    "# P\n\nMore notes.\n",
			removed: true,
		},
		{
			name:    "voice pointer",
			doc:     "# P\n\n<!-- kapi:voice -->\n## Voice\n<!-- /kapi:voice -->\n",
			want:    "# P\n",
			removed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, removed, err := Remove([]byte(tt.doc))
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
			assert.Equal(t, tt.removed, removed)
		})
	}
}

func TestRemoveRefusesAnUnterminatedSection(t *testing.T) {
	_, _, err := Remove([]byte("# P\n\n" + StartLine + "\nno end\n"))
	require.ErrorIs(t, err, ErrUnterminated)
}

func TestImportsAgents(t *testing.T) {
	assert.True(t, ImportsAgents([]byte("# P\n\n@AGENTS.md\n")))
	assert.True(t, ImportsAgents([]byte("  @AGENTS.md  ")))
	assert.False(t, ImportsAgents([]byte("See @AGENTS.md for more.\n")))
}

func TestImports(t *testing.T) {
	assert.True(t, Imports([]byte("# P\n\n@.kapi/rules.md\n")))
	assert.True(t, Imports([]byte("@./.kapi/rules.md")))
	assert.False(t, Imports([]byte("Read @.kapi/rules.md first.\n")))
}

func TestAddImport(t *testing.T) {
	tests := []struct{ name, doc, want string }{
		{name: "empty file", doc: "", want: ImportLine + "\n"},
		{name: "white space only", doc: "\n\n", want: ImportLine + "\n"},
		{name: "after the person's text", doc: "# P\n\nNotes.", want: "# P\n\nNotes.\n\n" + ImportLine + "\n"},
		{name: "after a trailing blank line", doc: "# P\n\n", want: "# P\n\n" + ImportLine + "\n"},
		{name: "already there", doc: "# P\n\n" + ImportLine + "\n\nMore.\n", want: "# P\n\n" + ImportLine + "\n\nMore.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, string(AddImport([]byte(tt.doc))))
		})
	}
}

func TestOwned(t *testing.T) {
	assert.True(t, Owned([]byte("---\npaths:\n  - \"a/**\"\n---\n"+OwnedLine+"\n")))
	assert.False(t, Owned([]byte(section)))
	assert.False(t, Holds([]byte(OwnedLine)), "a file kapi owns is not mistaken for the old section")
}
