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
	// field.
	Value string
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
		changed = append(changed, GovernanceChange{Field: field, Value: value})
	}
	return changed, nil
}

// notTaken compares one value of the three documents, and the values under it
// where each side holds an object or a list of named entries.
func notTaken(field string, base, head, mine any) []GovernanceChange {
	if reflect.DeepEqual(base, head) || reflect.DeepEqual(head, mine) {
		return nil
	}
	b, okBase := members(base)
	h, okHead := members(head)
	m, okMine := members(mine)
	if !okBase || !okHead || !okMine || mine == nil {
		value, _ := json.Marshal(head)
		return []GovernanceChange{{Field: field, Value: string(value)}}
	}
	var out []GovernanceChange
	names := map[string]any{}
	maps.Copy(names, b)
	maps.Copy(names, h)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		out = append(out, notTaken(strings.Trim(field+"."+name, "."), b[name], h[name], m[name])...)
	}
	return out
}

// members returns the values under v by name: an object's, or those of a list
// whose entries are objects with a name each. The names of such a list, in
// their order, are a value of their own under "". A field that is not there
// has no members, and any other value is not taken apart.
func members(v any) (map[string]any, bool) {
	switch v := v.(type) {
	case nil:
		return nil, true
	case map[string]any:
		return v, true
	case []any:
		out := map[string]any{}
		names := make([]any, 0, len(v))
		for _, entry := range v {
			object, _ := entry.(map[string]any)
			name, _ := object["name"].(string)
			if _, twice := out[name]; name == "" || twice {
				return nil, false
			}
			out[name] = object
			names = append(names, name)
		}
		out[""] = names
		return out, true
	}
	return nil, false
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
		fmt.Fprintf(&b, "%s%s is %s", sep, termtext.Plain(c.Field, conflictValue), termtext.Plain(c.Value, conflictValue))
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
