package project

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/model"
)

// WordingDefaults is `defaults.wording`: the project's settings for the check
// that finds things described as people ("the file says"). The check runs in
// every project whose content is written in English, and what it finds is
// reported only.
type WordingDefaults struct {
	// Off turns the check off.
	Off bool `yaml:"off,omitempty" json:"off,omitempty"`
	// Fails makes what the check finds fail a check.
	Fails bool `yaml:"fails,omitempty" json:"fails,omitempty"`
	// People are words that mean a person in this project, although the check
	// lists them as things.
	People []string `yaml:"people,omitempty" json:"people,omitempty"`
	// Things are words the check treats as things in addition to its own
	// list, such as the names of the project's products.
	Things []string `yaml:"things,omitempty" json:"things,omitempty"`
	// Verbs are verbs this project does not use for a thing, in addition to
	// the built-in ones. The key is the verb as in "to hold", and the value
	// lists the verbs to use instead.
	Verbs map[string][]string `yaml:"verbs,omitempty" json:"verbs,omitempty"`
	// Grammar turns the grammar rule on: the same verbs, with their subjects
	// found by a parser that the kapi-check plugin runs. What the rule finds is
	// reported only.
	Grammar bool `yaml:"grammar,omitempty" json:"grammar,omitempty"`
}

// The verbs become part of the writing rules that agents load, so they are
// letters only: a verb is one word, and what to use instead is up to three.
var (
	verbPattern    = regexp.MustCompile(`^[a-z]{1,30}$`)
	insteadPattern = regexp.MustCompile(`^[a-z]{1,30}( [a-z]{1,30}){0,2}$`)
)

// UnmarshalYAML rejects a key the mapping does not have, and an entry that is
// not one word.
func (d *WordingDefaults) UnmarshalYAML(node *yaml.Node) error {
	if err := knownKeys(node, "defaults.wording", "off", "fails", "people", "things", "verbs", "grammar"); err != nil {
		return err
	}
	type alias WordingDefaults
	var a alias
	if err := node.Decode(&a); err != nil {
		return err
	}
	for _, list := range []struct {
		field string
		words []string
	}{{"people", a.People}, {"things", a.Things}} {
		for i, w := range list.words {
			if len(strings.Fields(w)) != 1 {
				return fmt.Errorf("line %d: defaults.wording.%s[%d]: %q is not one word", node.Line, list.field, i, w)
			}
		}
	}
	for verb, instead := range a.Verbs {
		if !verbPattern.MatchString(verb) {
			return fmt.Errorf("line %d: defaults.wording.verbs: %q is not one verb in lower case, such as hold", node.Line, verb)
		}
		for _, w := range instead {
			if !insteadPattern.MatchString(w) {
				return fmt.Errorf("line %d: defaults.wording.verbs.%s: %q is not a verb of at most three words, such as contain or belong to", node.Line, verb, w)
			}
		}
	}
	*d = WordingDefaults(a)
	return nil
}

// ReportsByPartOfSpeech reports whether a word rule with a part of speech only
// reports in content written in source: the grammar rule is on, and source is
// English. An empty source is English, as for a project that sets none.
func (d WordingDefaults) ReportsByPartOfSpeech(source model.LocaleID) bool {
	return d.Grammar && !d.Off && (source == "" || inEnglish(source))
}

// ComparesPartOfSpeech reports whether each check of text in language, or of the
// content of a collection for "", takes the part of speech of a word rule into
// account. That is so for the English source of a project with the grammar rule. A
// translation is checked without it, also one from English to another English, so a
// project that translates to English gets false. An empty collection is all of them.
//
// kapi and the server give the part of speech in the writing guidance where this is
// true (check.GuidedPartOfSpeech), so that no guidance permits a use that a check
// fails.
func (p *KapiProject) ComparesPartOfSpeech(collection string, language model.LocaleID) bool {
	if p == nil || language != "" && !inEnglish(language) {
		return false
	}
	if !p.Defaults.Wording.ReportsByPartOfSpeech(p.Defaults.SourceLanguage) || slices.ContainsFunc(p.Defaults.TargetLanguages, inEnglish) {
		return false
	}
	for i := range p.Collections {
		c := &p.Collections[i]
		for _, item := range c.EffectiveItems() {
			if slices.ContainsFunc(item.ResolvedTargetLanguages(c, p.Defaults), inEnglish) ||
				(collection == "" || collection == c.Name) && !p.Defaults.Wording.ReportsByPartOfSpeech(item.ResolvedSourceLanguage(c, p.Defaults)) {
				return false
			}
		}
	}
	return true
}

// inEnglish reports whether l is English of any region.
func inEnglish(l model.LocaleID) bool {
	language, _, _ := strings.Cut(strings.ReplaceAll(string(l), "_", "-"), "-")
	return strings.EqualFold(language, "en")
}
