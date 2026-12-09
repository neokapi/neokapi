package gitauthor

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttribute(t *testing.T) {
	tests := []struct {
		name   string
		commit Commit
		want   contextop.Authorship
	}{
		{
			name: "Claude co-author and session",
			commit: Commit{Hash: "a1", AuthorName: "Ada Person", AuthorEmail: "ada@example.com", Message: "Add terms\n\nBody text.\n\n" +
				"Verified: none (data)\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\nClaude-Session: https://claude.ai/code/session_01X\n"},
			want: contextop.Authorship{Commit: "a1", Name: "Ada Person", Email: "ada@example.com", Agent: "Claude", Session: "https://claude.ai/code/session_01X"},
		},
		{
			name:   "Claude-Session alone names Claude",
			commit: Commit{Hash: "a2", AuthorName: "Ada", AuthorEmail: "ada@example.com", Message: "Edit\n\nClaude-Session: s-1"},
			want:   contextop.Authorship{Commit: "a2", Name: "Ada", Email: "ada@example.com", Agent: "Claude", Session: "s-1"},
		},
		{
			name:   "Copilot co-author, lower-case key",
			commit: Commit{Hash: "b", AuthorName: "Bo", AuthorEmail: "bo@example.com", Message: "Fix\n\nco-authored-by: Copilot <175728472+Copilot@users.noreply.github.com>"},
			want:   contextop.Authorship{Commit: "b", Name: "Bo", Email: "bo@example.com", Agent: "Copilot"},
		},
		{
			name:   "Cursor and Codex co-authors: the first wins",
			commit: Commit{Hash: "c", AuthorName: "Cy", AuthorEmail: "cy@example.com", Message: "Fix\n\nCo-authored-by: Cursor Agent <cursoragent@cursor.com>\nCo-authored-by: Codex <codex@openai.com>"},
			want:   contextop.Authorship{Commit: "c", Name: "Cy", Email: "cy@example.com", Agent: "Cursor"},
		},
		{
			name:   "Gemini co-author",
			commit: Commit{Hash: "g", AuthorName: "Gu", AuthorEmail: "gu@example.com", Message: "Fix\n\nCo-authored-by: gemini-code-assist[bot] <gemini-code-assist@google.com>"},
			want:   contextop.Authorship{Commit: "g", Name: "Gu", Email: "gu@example.com", Agent: "Gemini"},
		},
		{
			name:   "a human co-author is no agent",
			commit: Commit{Hash: "d", AuthorName: "Di", AuthorEmail: "di@example.com", Message: "Pair\n\nCo-authored-by: Claude Monet <claude@monet.example>"},
			want:   contextop.Authorship{Commit: "d", Name: "Di", Email: "di@example.com"},
		},
		{
			name:   "a human-only commit",
			commit: Commit{Hash: "e", AuthorName: "Eve", AuthorEmail: "eve@example.com", Message: "Add terms\n\nSigned-off-by: Eve <eve@example.com>"},
			want:   contextop.Authorship{Commit: "e", Name: "Eve", Email: "eve@example.com"},
		},
		{
			name:   "a trailer-like line in the body is not a trailer",
			commit: Commit{Hash: "f", AuthorName: "Fa", AuthorEmail: "fa@example.com", Message: "Subject\n\nCo-Authored-By: Claude <noreply@anthropic.com>\nand then prose"},
			want:   contextop.Authorship{Commit: "f", Name: "Fa", Email: "fa@example.com"},
		},
		{
			name:   "a bot author",
			commit: Commit{Hash: "h", AuthorName: "github-actions[bot]", AuthorEmail: "41898282+github-actions[bot]@users.noreply.github.com", Message: "chore: converge"},
			want:   contextop.Authorship{Commit: "h", Name: "github-actions[bot]", Email: "41898282+github-actions[bot]@users.noreply.github.com", Agent: "github-actions"},
		},
		{
			name:   "an agent author",
			commit: Commit{Hash: "i", AuthorName: "Copilot", AuthorEmail: "198982749+Copilot@users.noreply.github.com", Message: "Fix"},
			want:   contextop.Authorship{Commit: "i", Name: "Copilot", Email: "198982749+Copilot@users.noreply.github.com", Agent: "Copilot"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Attribute(tt.commit))
		})
	}
}

// repo makes a git repository with no configuration of the machine's.
func repo(t *testing.T) (dir string, git func(env []string, args ...string)) {
	t.Helper()
	_, err := exec.LookPath("git")
	require.NoError(t, err, "these tests read real git history, and every CI runner has git")
	dir = t.TempDir()
	git = func(env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_COMMITTER_NAME=CI", "GIT_COMMITTER_EMAIL=ci@example.com")
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git(nil, "init", "-q")
	return dir, git
}

func person(name, email, date string) []string {
	return []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email,
		"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
}

func TestResolve(t *testing.T) {
	dir, git := repo(t)
	file := filepath.Join(dir, "terms.json")

	require.NoError(t, os.WriteFile(file, []byte("{\n  \"text\": \"project\",\n  \"text\": \"prosjekt\"\n}\n"), 0o644))
	git(person("Ada", "ada@example.com", "2026-01-01T00:00:00Z"), "add", ".")
	git(person("Ada", "ada@example.com", "2026-01-01T00:00:00Z"), "commit", "-q", "-m", "Add terms\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")

	got, err := Resolve(t.Context(), file, []Item{{Key: "project", Texts: []string{"project", "prosjekt"}}})
	require.NoError(t, err)
	require.NotNil(t, got.WrittenBy)
	assert.Equal(t, "Claude", got.WrittenBy.Agent)
	assert.Equal(t, "ada@example.com", got.WrittenBy.Email)
	assert.Empty(t, got.Rows, "an item the file's author wrote is not repeated")

	// A person adds a line by hand: that item is theirs, the file's last
	// commit is theirs, and the earlier item stays Claude's.
	require.NoError(t, os.WriteFile(file, []byte("{\n  \"text\": \"workspace\",\n  \"text\": \"project\",\n  \"text\": \"prosjekt\"\n}\n"), 0o644))
	git(person("Bo", "bo@example.com", "2026-02-01T00:00:00Z"), "commit", "-q", "-am", "Add workspace")

	got, err = Resolve(t.Context(), file, []Item{
		{Key: "project", Texts: []string{"project", "prosjekt"}},
		{Key: "workspace", Texts: []string{"workspace"}},
		{Key: "absent", Texts: []string{"nowhere"}},
	})
	require.NoError(t, err)
	require.NotNil(t, got.WrittenBy)
	assert.Equal(t, "bo@example.com", got.WrittenBy.Email)
	assert.Empty(t, got.WrittenBy.Agent)
	require.Contains(t, got.Rows, "project")
	assert.Equal(t, "Claude", got.Rows["project"].Agent)
	assert.NotContains(t, got.Rows, "workspace")
	assert.NotContains(t, got.Rows, "absent")

	// A change no commit holds: the file has no single author, and the item
	// on the changed line is nobody's yet.
	require.NoError(t, os.WriteFile(file, []byte("{\n  \"text\": \"workspaces\",\n  \"text\": \"project\",\n  \"text\": \"prosjekt\"\n}\n"), 0o644))
	got, err = Resolve(t.Context(), file, []Item{
		{Key: "project", Texts: []string{"project"}},
		{Key: "workspaces", Texts: []string{"workspaces"}},
	})
	require.NoError(t, err)
	assert.Nil(t, got.WrittenBy)
	assert.Equal(t, "Claude", got.Rows["project"].Agent)
	assert.True(t, got.Rows["workspaces"].IsZero())
}

func TestResolveNotTracked(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "terms.json")
	require.NoError(t, os.WriteFile(plain, []byte("{}"), 0o644))
	_, err := Resolve(t.Context(), plain, nil)
	require.ErrorIs(t, err, ErrNotTracked)

	dir, _ := repo(t)
	untracked := filepath.Join(dir, "new.json")
	require.NoError(t, os.WriteFile(untracked, []byte("{}"), 0o644))
	_, err = Resolve(t.Context(), untracked, nil)
	require.ErrorIs(t, err, ErrNotTracked)
}

func TestWholeWord(t *testing.T) {
	assert.True(t, wholeWord("term: project", "project"))
	assert.False(t, wholeWord("term: projects", "project"))
	assert.False(t, wholeWord("subproject", "project"))
	assert.True(t, wholeWord("a project, b", "project"))
}
