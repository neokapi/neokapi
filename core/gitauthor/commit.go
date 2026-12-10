package gitauthor

import (
	"strings"

	"github.com/neokapi/neokapi/core/contextop"
)

// Commit is the part of a commit authorship is read from.
type Commit struct {
	Hash        string
	AuthorName  string
	AuthorEmail string
	// Message is the whole commit message, trailers included.
	Message string
	// Time is the committer time, in seconds since the epoch. Of two commits
	// that both changed an item, the later one wrote it as it reads now.
	Time int64
}

// Trailer is one "Key: value" line of a commit message's trailer block.
type Trailer struct {
	Key   string
	Value string
}

// Trailers reads the trailer block of a commit message: the "Key: value"
// lines of its last paragraph, as git interpret-trailers reads them. A last
// paragraph with a line that is not a trailer holds none, unless the line
// continues the trailer above it.
func Trailers(message string) []Trailer {
	paras := strings.Split(strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n")), "\n\n")
	if len(paras) < 2 {
		// A message of one paragraph is a subject and nothing else.
		return nil
	}
	var out []Trailer
	for line := range strings.SplitSeq(paras[len(paras)-1], "\n") {
		if line == "" {
			continue
		}
		if (line[0] == ' ' || line[0] == '\t') && len(out) > 0 {
			out[len(out)-1].Value += " " + strings.TrimSpace(line)
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil
		}
		out = append(out, Trailer{Key: key, Value: strings.TrimSpace(value)})
	}
	return out
}

// Attribute reads who wrote a commit's changes: its author, and the agent
// that wrote them with the author when the commit names one.
//
// The agent is the first known agent a Co-Authored-By trailer names
// (KnownAgent). A Claude-Session trailer names Claude, and its value is the
// session. An author that is a bot account (BotName) is the agent itself.
func Attribute(c Commit) contextop.Authorship {
	out := contextop.Authorship{Commit: c.Hash, Name: c.AuthorName, Email: c.AuthorEmail}
	for _, t := range Trailers(c.Message) {
		switch strings.ToLower(t.Key) {
		case "co-authored-by":
			if out.Agent != "" {
				continue
			}
			name, email := splitIdent(t.Value)
			if a, ok := KnownAgent(name, email); ok {
				out.Agent = a
			}
		case "claude-session":
			out.Session = t.Value
			if out.Agent == "" {
				out.Agent = "Claude"
			}
		}
	}
	if out.Agent == "" {
		if a, ok := KnownAgent(c.AuthorName, c.AuthorEmail); ok {
			out.Agent = a
		} else if bot, ok := BotName(c.AuthorName, c.AuthorEmail); ok {
			out.Agent = bot
		}
	}
	return out
}

// splitIdent splits "Name <email>" into its name and address.
func splitIdent(s string) (name, email string) {
	before, after, found := strings.CutLast(s, "<")
	if !found {
		return strings.TrimSpace(s), ""
	}
	name = strings.TrimSpace(before)
	email = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(after), ">"))
	return name, email
}
