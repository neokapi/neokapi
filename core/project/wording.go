package project

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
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
}

// UnmarshalYAML rejects a key the mapping does not have, and an entry that is
// not one word.
func (d *WordingDefaults) UnmarshalYAML(node *yaml.Node) error {
	if err := knownKeys(node, "defaults.wording", "off", "fails", "people", "things"); err != nil {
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
	*d = WordingDefaults(a)
	return nil
}
