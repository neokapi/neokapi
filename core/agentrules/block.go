// Package agentrules names the files kapi writes a project's agent rules into,
// and edits the hand-written files that point to them.
//
// kapi owns its rules files outright: `.kapi/rules.md` for the rules that hold
// across the project, and one `.claude/rules/kapi-<folder>.md` per folder with
// rules of its own. A person's AGENTS.md and CLAUDE.md carry one import line,
// `@.kapi/rules.md`, and nothing else of kapi's. This package recognises that
// line and adds it, and finds and removes the delimited section that earlier
// versions of kapi wrote inside AGENTS.md and CLAUDE.md. What goes into the
// rules files is decided by the host, which reads the project's context.
package agentrules

import (
	"bytes"
	"errors"
)

const (
	// RootFile is the project-relative path of the rules that hold across
	// the project.
	RootFile = ".kapi/rules.md"
	// ImportLine is the line a hand-written AGENTS.md or CLAUDE.md carries to
	// load RootFile. Claude Code and other agents expand an `@path` line,
	// relative to the file that holds it.
	ImportLine = "@" + RootFile
	// FolderDir is the project-relative folder of the per-folder rules files.
	FolderDir = ".claude/rules"
	// FolderPrefix starts the name of every per-folder rules file kapi
	// writes, so the files it owns are told apart from a person's own.
	FolderPrefix = "kapi-"
	// OwnedLine marks a file kapi wrote and replaces as a whole. kapi deletes
	// a per-folder file it no longer needs only when the file carries it.
	OwnedLine = "<!-- kapi:owned (written by kapi from this project's context; kapi replaces this file when the context changes) -->"
	owned     = "<!-- kapi:owned"

	// Start opens the section earlier versions of kapi wrote inside AGENTS.md
	// and CLAUDE.md. Only the prefix is matched.
	Start = "<!-- kapi:rules"
	// StartLine is that section's opening line as earlier versions wrote it.
	StartLine = Start + " (written by kapi from this project's context; edit outside this section) -->"
	// End closes the section.
	End = "<!-- /kapi:rules -->"

	// legacyStart and legacyEnd delimit the voice pointer still earlier
	// versions of kapi wrote into a project's root file.
	legacyStart = "<!-- kapi:voice"
	legacyEnd   = "<!-- /kapi:voice -->"
)

// Names are the hand-written rules files an agent loads from a folder:
// AGENTS.md, which most agents read, and CLAUDE.md, which Claude Code reads.
var Names = []string{"AGENTS.md", "CLAUDE.md"}

// ErrUnterminated reports a file that opens the old section and never closes
// it. The section cannot be removed without knowing where the person's own
// text resumes, so the file is left alone.
var ErrUnterminated = errors.New("the kapi:rules section has no end marker")

// Find locates the old section in doc: the byte range from the start of the
// opening marker's line through the end marker's line, trailing newline
// included. ok is false when doc holds no section.
func Find(doc []byte) (start, end int, ok bool, err error) {
	return find(doc, Start, End)
}

func find(doc []byte, open, closing string) (start, end int, ok bool, err error) {
	i := bytes.Index(doc, []byte(open))
	if i < 0 {
		return 0, 0, false, nil
	}
	start = bytes.LastIndexByte(doc[:i], '\n') + 1
	j := bytes.Index(doc[i:], []byte(closing))
	if j < 0 {
		return 0, 0, false, ErrUnterminated
	}
	end = i + j + len(closing)
	if end < len(doc) && doc[end] == '\n' {
		end++
	}
	return start, end, true, nil
}

// Remove returns doc without the old section, or the voice pointer an earlier
// version wrote, and whether there was one to remove. The blank line that
// separated the section from the text before it goes with it.
func Remove(doc []byte) ([]byte, bool, error) {
	removed := false
	for _, m := range [][2]string{{Start, End}, {legacyStart, legacyEnd}} {
		start, end, ok, err := find(doc, m[0], m[1])
		if err != nil {
			return nil, false, err
		}
		if !ok {
			continue
		}
		head := doc[:start]
		if bytes.HasSuffix(head, []byte("\n\n")) {
			head = head[:len(head)-1]
		}
		out := make([]byte, 0, len(head)+len(doc)-end)
		out = append(out, head...)
		out = append(out, doc[end:]...)
		doc, removed = out, true
	}
	return doc, removed, nil
}

// Holds reports whether doc carries the old section or the voice pointer.
func Holds(doc []byte) bool {
	return bytes.Contains(doc, []byte(Start)) || bytes.Contains(doc, []byte(legacyStart))
}

// Owned reports whether doc is a file kapi wrote and replaces as a whole.
func Owned(doc []byte) bool { return bytes.Contains(doc, []byte(owned)) }

// Empty reports whether doc holds nothing but white space: what is left of a
// file kapi created once its section is removed.
func Empty(doc []byte) bool { return len(bytes.TrimSpace(doc)) == 0 }

// ImportsAgents reports whether a CLAUDE.md pulls AGENTS.md in with an
// `@AGENTS.md` import line. Such a file reaches the rules through the import,
// so kapi adds its import line to AGENTS.md alone.
func ImportsAgents(doc []byte) bool { return hasLine(doc, "@AGENTS.md") }

// Imports reports whether doc carries the line that loads RootFile.
func Imports(doc []byte) bool {
	return hasLine(doc, ImportLine) || hasLine(doc, "@./"+RootFile)
}

// AddImport returns doc with ImportLine at its end, after a blank line, or
// doc unchanged when it already carries the line. A doc holding only white
// space becomes the line alone.
func AddImport(doc []byte) []byte {
	if Imports(doc) {
		return doc
	}
	if Empty(doc) {
		return []byte(ImportLine + "\n")
	}
	out := make([]byte, 0, len(doc)+len(ImportLine)+3)
	out = append(out, doc...)
	if out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	if !bytes.HasSuffix(out, []byte("\n\n")) {
		out = append(out, '\n')
	}
	out = append(out, ImportLine...)
	return append(out, '\n')
}

func hasLine(doc []byte, want string) bool {
	for line := range bytes.SplitSeq(doc, []byte("\n")) {
		if string(bytes.TrimSpace(line)) == want {
			return true
		}
	}
	return false
}
