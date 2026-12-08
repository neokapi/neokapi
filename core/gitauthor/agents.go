// Package gitauthor reads who wrote a file, or lines of it, from the git
// history of the repository it sits in: the person who authored the commit,
// and the AI agent that wrote it with them when the commit says so.
//
// A commit names an agent in one of three ways: a Co-Authored-By trailer
// whose name or address is a known agent's, a Claude-Session trailer, or an
// author that is a bot account. The list of known agents is agents, below.
package gitauthor

import (
	"strings"
)

// agent is one AI agent a commit trailer can name.
type agent struct {
	// name is how the agent is shown, such as "Claude".
	name string
	// words are the first words of a trailer name that name the agent,
	// lower case. A name matches when its first word is one of them and its
	// address is one the agent writes from (addresses) or a noreply address.
	words []string
	// addresses are fragments of the addresses the agent commits from,
	// lower case. Any address containing one names the agent.
	addresses []string
}

// agents are the AI agents a Co-Authored-By trailer is recognised as naming.
// It is the one list: add an agent here and every reader of the history knows
// it.
var agents = []agent{
	{name: "Claude", words: []string{"claude"}, addresses: []string{"noreply@anthropic.com", "claude@anthropic.com"}},
	{name: "Codex", words: []string{"codex", "chatgpt"}, addresses: []string{"codex@openai.com", "noreply@openai.com"}},
	{name: "Copilot", words: []string{"copilot"}, addresses: []string{"+copilot@users.noreply.github.com", "copilot@github.com"}},
	{name: "Cursor", words: []string{"cursor"}, addresses: []string{"cursoragent@cursor.com", "@cursor.com"}},
	{name: "Gemini", words: []string{"gemini"}, addresses: []string{"gemini-code-assist@google.com", "gemini@google.com"}},
	{name: "Devin", words: []string{"devin"}, addresses: []string{"devin-ai-integration[bot]", "@devin.ai", "@cognition.ai"}},
	{name: "Aider", words: []string{"aider"}, addresses: []string{"aider@aider.chat"}},
	{name: "Amazon Q", words: []string{"amazon"}, addresses: []string{"amazon-q-developer"}},
}

// KnownAgent reports the agent a trailer's name and address name, such as
// "Claude" for "Claude Opus 5.5 <noreply@anthropic.com>". ok is false for a
// person.
func KnownAgent(name, email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	first := ""
	if f := strings.Fields(strings.ToLower(name)); len(f) > 0 {
		first = f[0]
	}
	for _, a := range agents {
		for _, frag := range a.addresses {
			if email != "" && strings.Contains(email, frag) {
				return a.name, true
			}
		}
		for _, w := range a.words {
			if first == w && (email == "" || strings.Contains(email, "noreply") || strings.Contains(email, "[bot]")) {
				return a.name, true
			}
		}
	}
	return "", false
}

// BotName reports the account name of a bot author, such as "dependabot" for
// "dependabot[bot]", and whether the author is one.
func BotName(name, email string) (string, bool) {
	n := strings.TrimSpace(name)
	if base, ok := strings.CutSuffix(n, "[bot]"); ok && base != "" {
		return base, true
	}
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if strings.HasSuffix(local, "[bot]") {
		if n == "" {
			n = strings.TrimSuffix(local, "[bot]")
		}
		return n, true
	}
	return "", false
}
