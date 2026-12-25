package host

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue"
)

// GovernanceChange is one field of kapi.yaml that the venue changed and the
// recipe does not hold as the venue does.
type GovernanceChange struct {
	// Field names the field as kapi.yaml nests it, such as
	// defaults.target_languages. An entry of a list is named by its name.
	Field string
	// Value is what the venue holds, as JSON, "null" when it removed the
	// field. It is empty for a list the venue added to or took from.
	Value string
	// Added and Removed are the entries of a list the venue added that the
	// recipe lacks, and those it took out that the recipe still has, each as
	// JSON.
	Added, Removed []string
}

func (c GovernanceChange) String() string {
	field := termtext.Plain(c.Field, conflictValue)
	entries := func(list []string) string { return termtext.Plain(strings.Join(list, ", "), conflictValue) }
	switch {
	case len(c.Added) > 0 && len(c.Removed) > 0:
		return fmt.Sprintf("%s has %s and no longer has %s", field, entries(c.Added), entries(c.Removed))
	case len(c.Added) > 0:
		return fmt.Sprintf("%s has %s", field, entries(c.Added))
	case len(c.Removed) > 0:
		return fmt.Sprintf("%s no longer has %s", field, entries(c.Removed))
	}
	return fmt.Sprintf("%s is %s", field, termtext.Plain(c.Value, conflictValue))
}

// OnVenue is the change as a push that writes over it names it: the field, and
// what the venue has there.
func (c GovernanceChange) OnVenue() string {
	field := termtext.Plain(c.Field, conflictValue)
	entries := func(list []string) string { return termtext.Plain(strings.Join(list, ", "), conflictValue) }
	switch {
	case len(c.Added) > 0 && len(c.Removed) > 0:
		return fmt.Sprintf("%s (the server has %s and lacks %s)", field, entries(c.Added), entries(c.Removed))
	case len(c.Added) > 0:
		return fmt.Sprintf("%s (the server also has %s)", field, entries(c.Added))
	case len(c.Removed) > 0:
		return fmt.Sprintf("%s (the server lacks %s)", field, entries(c.Removed))
	case c.Value == "" || c.Value == "null":
		return field + " (the server has none)"
	}
	return fmt.Sprintf("%s (the server has %s)", field, termtext.Plain(c.Value, conflictValue))
}

// settingFields names the kapi.yaml field each recipe-owned project setting
// is resolved from. They follow the fields of the governance document.
var settingFields = map[string]string{
	venue.SettingConvergePolicy:  "server.converge",
	venue.SettingTranslateAfter:  "defaults.translate_after",
	venue.SettingTermRules:       "term_rules",
	venue.SettingFrozenLanguages: "defaults.frozen_languages",
	venue.SettingTargetLanguages: "defaults.target_languages",
}

// governanceNotTaken returns what head changed since base that mine does not
// hold as head does. Empty means that a write of mine over head loses nothing
// of it.
func governanceNotTaken(base, head, mine projector.Governance) ([]GovernanceChange, error) {
	var recipes [3]any
	for i, g := range []projector.Governance{base, head, mine} {
		var doc project.GovernanceDocument
		if err := json.Unmarshal(g.Document, &doc); err != nil {
			return nil, fmt.Errorf("read a governance document: %w", err)
		}
		if err := json.Unmarshal(doc.Recipe, &recipes[i]); err != nil {
			return nil, fmt.Errorf("read a governance document: %w", err)
		}
	}
	changed := notTaken("", recipes[0], recipes[1], recipes[2])
	for _, name := range slices.Sorted(maps.Keys(settingFields)) {
		field, value := settingFields[name], head.Settings[name]
		if value == base.Settings[name] || value == mine.Settings[name] ||
			slices.ContainsFunc(changed, func(c GovernanceChange) bool { return c.Field == field }) {
			continue
		}
		if slices.Contains(languageSettings, name) {
			changed = append(changed, listNotTaken(field, languagesOf(base.Settings[name]), languagesOf(value), languagesOf(mine.Settings[name]))...)
			continue
		}
		changed = append(changed, GovernanceChange{Field: field, Value: value})
	}
	return changed, nil
}

// languageSettings are the settings that list languages, separated by commas.
var languageSettings = []string{venue.SettingTargetLanguages, venue.SettingFrozenLanguages}

func languagesOf(setting string) []string {
	return strings.FieldsFunc(setting, func(r rune) bool { return r == ',' })
}

// notTaken compares one value of the three documents, and the values under it
// where each side holds an object or a list of named entries. A list is
// compared by what the venue's change added to it and took from it, so an
// entry only the recipe has does not count against it.
func notTaken(field string, base, head, mine any) []GovernanceChange {
	if reflect.DeepEqual(base, head) || reflect.DeepEqual(head, mine) {
		return nil
	}
	b, okBase := base.(map[string]any)
	h, okHead := head.(map[string]any)
	m, okMine := mine.(map[string]any)
	if (okBase || okHead) && (okBase || base == nil) && (okHead || head == nil) && okMine {
		var out []GovernanceChange
		names := map[string]any{}
		maps.Copy(names, b)
		maps.Copy(names, h)
		for _, name := range slices.Sorted(maps.Keys(names)) {
			out = append(out, notTaken(strings.Trim(field+"."+name, "."), b[name], h[name], m[name])...)
		}
		return out
	}
	baseList, okBase := listOf(base)
	headList, okHead := listOf(head)
	mineList, okMine := listOf(mine)
	if !okBase || !okHead || !okMine {
		value, _ := json.Marshal(head)
		return []GovernanceChange{{Field: field, Value: string(value)}}
	}
	out := listNotTaken(field, baseList.keys, headList.keys, mineList.keys)
	for _, key := range headList.keys {
		// An entry the venue added and the recipe lacks is named above.
		if _, was := baseList.named[key]; !was && mineList.named[key] == nil {
			continue
		}
		name, _ := headList.named[key]["name"].(string)
		out = append(out, notTaken(field+"."+name, objectOrNil(baseList.named[key]), objectOrNil(headList.named[key]), objectOrNil(mineList.named[key]))...)
	}
	return out
}

// listNotTaken compares a list of the three documents.
func listNotTaken(field string, base, head, mine []string) []GovernanceChange {
	missing := project.ListChangeOf(base, head).Missing(mine)
	switch {
	case missing.Empty():
		return nil
	case len(missing.Order) > 0:
		return []GovernanceChange{{Field: field, Value: "[" + strings.Join(missing.Order, ",") + "]"}}
	}
	return []GovernanceChange{{Field: field, Added: missing.Added, Removed: missing.Removed}}
}

// governanceList is a list of a governance document. keys are its entries as
// JSON, or their names as JSON where each entry is an object with a name of
// its own, which named then holds by its key.
type governanceList struct {
	keys  []string
	named map[string]map[string]any
}

// listOf reads v as a list whose entries can be told apart. A field that is
// not there reads as an empty one. A list that repeats an entry, or that holds
// objects without a name each, is not read.
func listOf(v any) (governanceList, bool) {
	out := governanceList{named: map[string]map[string]any{}}
	entries, ok := v.([]any)
	if !ok {
		return out, v == nil
	}
	for _, entry := range entries {
		id := entry
		if object, ok := entry.(map[string]any); ok {
			if name, _ := object["name"].(string); name == "" {
				return out, false
			}
			id = object["name"]
		}
		raw, err := json.Marshal(id)
		key := string(raw)
		if err != nil || slices.Contains(out.keys, key) {
			return out, false
		}
		out.keys = append(out.keys, key)
		if object, ok := entry.(map[string]any); ok {
			out.named[key] = object
		}
	}
	return out, true
}

// objectOrNil is object as a document value, where a missing one is nil.
func objectOrNil(object map[string]any) any {
	if object == nil {
		return nil
	}
	return object
}

// GovernanceConflictError refuses a push whose recipe changed its governance
// while the venue's changed too, and says how to bring the venue's change in.
type GovernanceConflictError struct {
	// Commit is the git commit the venue's governance was read from, "" for
	// a change made on the venue or pushed from no commit.
	Commit string
	// NotTaken is what the venue changed that the recipe does not hold, nil
	// when this checkout does not know what both last held.
	NotTaken []GovernanceChange
}

// conflictFields and conflictValue bound the fields the refusal names and the
// length of each value.
const (
	conflictFields = 3
	conflictValue  = 80
)

func (e *GovernanceConflictError) Error() string {
	var b strings.Builder
	b.WriteString("kapi.yaml was changed here and on the server, and your kapi.yaml does not hold the server's change yet")
	for i, c := range e.NotTaken[:min(len(e.NotTaken), conflictFields)] {
		sep := ", "
		if i == 0 {
			sep = ": on the server "
		}
		b.WriteString(sep + c.String())
	}
	if n := len(e.NotTaken) - conflictFields; n > 0 {
		fmt.Fprintf(&b, ", and %d more", n)
	}
	if e.Commit != "" {
		fmt.Fprintf(&b, ". It comes from commit %.12s: merge that commit, then push again", e.Commit)
	} else {
		b.WriteString(". Run `kapi pull` for a change made in Bowrain, or edit kapi.yaml, then push again")
	}
	return b.String()
}
