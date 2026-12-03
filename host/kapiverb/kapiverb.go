// Package kapiverb names kapi commands that output and help elsewhere refer
// to. A line of output that tells a person which command to run next spells
// the command from here, so renaming a command is one edit.
package kapiverb

// Explain is the name of the command that shows the project, or one file with
// the rules that apply to it and its findings in place.
const Explain = "explain"

// CmdExplain is the command as a line of output names it.
const CmdExplain = "kapi " + Explain
