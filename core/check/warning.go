package check

import (
	"cmp"
	"slices"
)

// Warning is a problem in the configuration a check ran under, as opposed to
// the content it checked: a key a voice profile carries that the profile model
// does not define, or an advisory note from validating the profile.
//
// A Report lists warnings apart from its findings, and Decide never reads them.
// A run with warnings has the summary, score, gate and verdict it would have
// without them, so a warning names something to fix and settles nothing.
type Warning struct {
	// Code is the stable id a program branches on, such as "voice.unknown_key".
	Code string `json:"code"`
	// Message is the sentence a person reads.
	Message string `json:"message"`
	// Source is where the configuration was loaded from: a profile file's path,
	// or "pack:<name>" or "store:<name>" for a profile with no file.
	Source string `json:"source"`
	// Key is the dotted path of the key the warning is about, when it is about
	// one.
	Key string `json:"key,omitempty"`
}

// WarningFormatNoReader is the code of a warning naming a file the recipe
// declares as content that a check over the project did not read, because no
// reader for its format is installed. The warning's Source is that file. A
// plugin supplies the format, and with the plugin installed the check reads the
// file.
const WarningFormatNoReader = "format.no_reader"

// WarningUnsafeTargetName is the code of a warning naming a source file whose
// name cannot fill its collection's target template safely, such as a stem
// of ".." in place of {name}. The file gets no target, the rest of the run
// goes on, and the warning's Source is that file. Renaming it gives it one.
const WarningUnsafeTargetName = "target.unsafe_name"

// WarningTargetOutside is the code of a warning naming a source file whose
// target is a symbolic link out of the project (project.TargetOutsideError).
// kapi neither reads nor writes that target, the rest of the run goes on, and
// the warning's Source is the source file. Removing the link gives it one.
const WarningTargetOutside = "target.outside_project"

// WarningTargetLanguage is the code of a warning naming a source file whose
// target for a language holds translations into another one, or is the target
// for another language of the project too. One file holds one language, so kapi
// leaves the target as it is, counts nothing in it for the language it left
// out, and goes on with the rest. The warning's Source is the source file.
const WarningTargetLanguage = "target.other_language"

// WarningNoLanguage is the code of a warning naming a file that holds
// translations and does not say into which language, where the project does not
// say it either. The check left the translations out, and `kapi check --ship`
// does not pass. The warning's Source is that file.
const WarningNoLanguage = "target.no_language"

// WarningGrammarNotRun is the code of a warning about a project that turns the
// grammar rule on, checked where the plugin or its model is not installed.
const WarningGrammarNotRun = "grammar.not_run"

// WarningTwoSpellings is the code of a warning naming a target that holds every
// language and names one of them twice: as the project spells it, which is how
// kapi writes it, and in another spelling (de and de-DE). The warning's Source
// is the source file.
const WarningTwoSpellings = "target.two_spellings"

// WarningContextUnread is the code of a warning naming context files a
// checkout holds whose project store has never held context. The check ran
// against what the store holds, and those files say nothing until
// `kapi store import` reads them.
const WarningContextUnread = "context.unread"

// MergeWarnings joins warning lists into one list, sorted by source, key and
// code, holding each distinct warning once. It returns nil when there are none.
//
// A profile that governs many files is resolved for each of them, and a run
// still reports its warnings once.
func MergeWarnings(lists ...[]Warning) []Warning {
	var out []Warning
	seen := map[Warning]bool{}
	for _, list := range lists {
		for _, w := range list {
			if seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b Warning) int {
		return cmp.Or(
			cmp.Compare(a.Source, b.Source),
			cmp.Compare(a.Key, b.Key),
			cmp.Compare(a.Code, b.Code),
			cmp.Compare(a.Message, b.Message),
		)
	})
	return out
}
