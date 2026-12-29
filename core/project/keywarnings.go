package project

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// An unknown recipe key is preserved, not rejected, and that is deliberate:
// `Defaults` and `Collection` end in an inline `Extras` map so a platform layer
// can carry its own keys through a framework-only round trip.
//
// The cost is that a near miss is silent. `source:` where the field is
// `source_language:` lands in Extras, is faithfully preserved, and the project
// loads as a valid monolingual one. A whole recipe of near misses reports
// nothing except the single thing the validator asks about explicitly, which is
// how a set of hand-written eval fixtures spent a metered sweep handing agents
// projects kapi would not read. See #2223.
//
// Rejecting every unknown key would break the mechanism. What separates a typo
// from an extension is that a typo is nearly a field that exists: `source` is
// one edit from `source_language`'s prefix, `bowrain` is not one edit from
// anything. So a key close to a known sibling is reported with that sibling, and
// the host reports any other that no installed plugin has (UnusedKeys).

// A key in the wrong place is silent for the same reason: `target_languages:` at
// the top level, or `batching:` under `defaults:`. So a key that is a field of
// another place, a tool, or a setting of a tool is reported with its place.

// ownKeyPrefix starts the keys that a person keeps for notes of their own. They
// give no warning.
const ownKeyPrefix = "x-"

// KeyWarning is one unknown key with what it most likely meant.
type KeyWarning struct {
	// Path is where the key is, e.g. "defaults.source".
	Path string
	// DidYouMean is the known key: a field of the same place by its name, and any
	// other with its path.
	DidYouMean string
	// TopLevel reports that DidYouMean is a key of the top level of kapi.yaml,
	// while Path is below it.
	TopLevel bool
}

func (w KeyWarning) String() string {
	place := ""
	if w.TopLevel {
		place = " at the top level of kapi.yaml"
	}
	return fmt.Sprintf("%s is not a known field. Did you mean %s%s?", w.Path, w.DidYouMean, place)
}

// KeyWarnings reports the unknown keys of the whole recipe that resemble a known
// field, or that belong in another place.
//
// Sorted by path and without repeats, so a recipe with several produces the same
// list every time and a caller can print them without ordering surprises.
func (p *KapiProject) KeyWarnings() []string {
	if p == nil {
		return nil
	}
	found, _ := p.unknownKeys()
	sort.Slice(found, func(i, j int) bool { return found[i].Path < found[j].Path })

	msgs := make([]string, 0, len(found))
	for _, w := range found {
		msgs = append(msgs, w.String())
	}
	return slices.Compact(msgs)
}

// UnusedKeys returns the path of each unknown key that KeyWarnings has no
// suggestion for, sorted and without repeats. Nothing in this binary reads such a
// key, but a plugin that is not installed can have it, so the host determines
// which of them it reports.
func (p *KapiProject) UnusedKeys() []string {
	if p == nil {
		return nil
	}
	_, unused := p.unknownKeys()
	slices.Sort(unused)
	return slices.Compact(unused)
}

// unknownKeys returns the keys of the whole recipe that are no field and that no
// extension has registered: those with a suggestion, and the paths of the others.
func (p *KapiProject) unknownKeys() (meant []KeyWarning, unused []string) {
	look := func(at keyPlace, path string, extras map[string]yaml.Node, scopes ...Scope) {
		for key := range extras {
			if strings.HasPrefix(key, ownKeyPrefix) || registeredAt(key, scopes...) {
				continue
			}
			if w, ok := at.meant(key); ok {
				w.Path = path + key
				meant = append(meant, w)
			} else {
				unused = append(unused, path+key)
			}
		}
	}
	look(atTop, "", p.Extras, ScopeProject)
	look(atDefaults, "defaults.", p.Defaults.Extras, ScopeDefaults)
	for _, c := range p.Collections {
		path := "collections[" + c.Name + "]."
		scopes := []Scope{ScopeCollection}
		if c.IsBareEntry() { // the entry is its own content item (EffectiveItems)
			scopes = append(scopes, ScopeItem)
		}
		look(atCollection, path, c.Extras, scopes...)
		for _, item := range c.Content {
			look(atContent, path+"content.", item.Extras, ScopeItem)
		}
	}
	return meant, unused
}

// registeredAt reports whether an extension has the key in one of the scopes.
func registeredAt(key string, scopes ...Scope) bool {
	return slices.ContainsFunc(scopes, func(s Scope) bool {
		_, ok := ExtensionRegistered(s, key)
		return ok
	})
}

// keyPlace is a place of kapi.yaml that has fields of its own.
type keyPlace int

const (
	atTop keyPlace = iota
	atDefaults
	atCollection
	atContent
)

// keyPlaces has, for each place, its path in a suggestion, its fields, and the
// other places in the order in which a misplaced key is looked for.
var keyPlaces = [...]struct {
	path   string
	fields []string
	others []keyPlace
}{
	atTop:        {"", knownFields(reflect.TypeFor[KapiProject]()), []keyPlace{atDefaults, atCollection, atContent}},
	atDefaults:   {"defaults.", knownFields(reflect.TypeFor[Defaults]()), []keyPlace{atTop, atCollection, atContent}},
	atCollection: {"collections[].", knownFields(reflect.TypeFor[Collection]()), []keyPlace{atContent, atDefaults, atTop}},
	atContent:    {"collections[].content[].", knownFields(reflect.TypeFor[ContentItem]()), []keyPlace{atCollection, atDefaults, atTop}},
}

// identityKeys name the thing they are on. The same key elsewhere means something
// else, and is not a field in the wrong place.
var identityKeys = []string{"id", "name", "version"}

// meant returns what an unknown key here most likely meant, the most certain
// reading first.
func (at keyPlace) meant(key string) (KeyWarning, bool) {
	here := keyPlaces[at].fields
	if slices.Contains(here, key) {
		return KeyWarning{}, false
	}
	inPlace := func(like func(field string) bool) (KeyWarning, bool) {
		for _, other := range keyPlaces[at].others {
			for _, f := range keyPlaces[other].fields {
				if like(f) && !slices.Contains(identityKeys, f) {
					return KeyWarning{DidYouMean: keyPlaces[other].path + f, TopLevel: other == atTop}, true
				}
			}
		}
		return KeyWarning{}, false
	}
	exact, misplaced := inPlace(func(f string) bool { return f == key })
	var tool string
	var settings []string
	if ToolPlaces != nil {
		tool, settings = ToolPlaces(key)
	}
	near, score := closestKey(key, here)
	switch {
	case tool != "" && !misplaced: // `translate:` without `tools:` around it
		return KeyWarning{DidYouMean: "defaults.tools." + tool}, true
	case score > nearMissDistance: // `source` for `source_language`
		return KeyWarning{DidYouMean: near}, true
	case misplaced:
		return exact, true
	}
	for _, f := range here {
		if sameKey(key, f) {
			return KeyWarning{DidYouMean: f}, true
		}
	}
	if w, ok := inPlace(func(f string) bool { return sameKey(key, f) }); ok {
		return w, true
	}
	if len(settings) > 0 {
		return KeyWarning{DidYouMean: "defaults.tools." + strings.Join(settings, " or defaults.tools.")}, true
	}
	if score > 0 {
		return KeyWarning{DidYouMean: near}, true
	}
	if at != atTop && registeredAt(key, ScopeProject) { // `server:` below `defaults:`
		return KeyWarning{DidYouMean: key, TopLevel: true}, true
	}
	if gate, ok := ClosestKey(key, projectGateKeys); ok && at == atDefaults {
		return KeyWarning{DidYouMean: gate, TopLevel: true}, true
	}
	return KeyWarning{}, false
}

// sameKey reports whether a person who writes key can mean the field: the two
// differ only in the plural, or in the word for a language (`target_locale`,
// `target_langs` and `target_languages`).
func sameKey(key, field string) bool {
	word := func(s string) string {
		s = strings.TrimSuffix(strings.ToLower(s), "s")
		if head, last, ok := strings.Cut(s, "_"); ok && (last == "locale" || last == "lang") {
			return head + "_language"
		}
		return s
	}
	return word(key) == word(field)
}

// knownFields is the yaml key of every field a struct declares, taken by
// reflection rather than listed, so a field added to the schema is known here
// the moment it exists.
func knownFields(t reflect.Type) []string {
	if t.Kind() != reflect.Struct {
		return nil
	}
	var out []string
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// nearMissDistance is how far an unknown key may be from a known field and
// still be reported as a probable typo.
//
// Two covers a transposition, a doubled letter, and a wrong one. It does not
// reach from `source` to `source_language`, which is why prefix and
// singular/plural are checked separately below: those are the shapes a person
// actually guesses.
const nearMissDistance = 2

// ClosestKey returns the known key that an unknown one most likely meant.
//
// Three shapes, in the order a person produces them: the key is a known field
// with a small edit distance, the key is the start of a known field
// (`source` for `source_language`), or the key differs only in plurality
// (`targets` for `target_languages` reaches this through the prefix rule on
// `target`). Of two fields at a small edit distance, the nearer one wins. A key
// matching none of them is an extension and is not reported.
func ClosestKey(key string, known []string) (string, bool) {
	best, score := closestKey(key, known)
	return best, score > 0
}

// closestKey is ClosestKey with a score. It is above nearMissDistance when the key
// is the start of a known one, and 0 when none is close.
func closestKey(key string, known []string) (best string, bestScore int) {
	k := strings.ToLower(key)
	for _, f := range known {
		if f == key {
			return "", 0 // it IS a known field; nothing to warn about
		}
		score := 0
		switch d := editDistance(k, f); {
		case strings.HasPrefix(f, k+"_"):
			// `source` for `source_language`. The strongest signal: a person
			// wrote the head of a compound field.
			score = nearMissDistance + 3
		case strings.HasPrefix(f, strings.TrimSuffix(k, "s")+"_"):
			// `targets` for `target_languages`.
			score = nearMissDistance + 2
		case d <= nearMissDistance:
			score = nearMissDistance + 1 - d
		}
		if score > bestScore {
			best, bestScore = f, score
		}
	}
	return best, bestScore
}

// editDistance is Levenshtein, bounded by the shorter string's length.
func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// OnKeyWarnings is called after a recipe loads with any near-miss keys it
// carries, and with a note when flow files sit in `.kapi/flows/` beside it.
// Nil by default, so the framework prints nothing on its own.
//
// A hook rather than a print: core/project is library code and a package that
// writes to stderr on its own initiative is a package a caller cannot embed.
// A hook rather than a LoadOptions field: a recipe is loaded from a dozen
// places for a dozen reasons, and threading a writer through all of them to
// report a typo would put the plumbing everywhere the problem is not.
//
// The host sets it once at startup. Set it before loading anything, from one
// goroutine; it is read, not synchronised.
var OnKeyWarnings func(recipePath string, warnings []string)

// ToolPlaces returns where a key that kapi.yaml does not have belongs under
// `defaults.tools`: the tool with this name, and the setting with this name of
// each tool that has one, as "translate.batching". The host sets it beside
// OnKeyWarnings, because its registry has the tools and their settings.
var ToolPlaces func(key string) (tool string, settings []string)

// HostWarnings returns the warnings about a project that need the tools, their
// settings or the installed plugins, which OnKeyWarnings then gets with the
// others. The host sets it beside that hook, because it has all three.
var HostWarnings func(p *KapiProject) []string

// reportKeyWarnings hands a freshly loaded recipe's near-miss keys to the hook,
// with the note about flow files left in `.kapi/flows/`, which kapi does not
// read (see flowsdir.go).
func reportKeyWarnings(path string, p *KapiProject) {
	if OnKeyWarnings == nil {
		return
	}
	w := p.KeyWarnings()
	if HostWarnings != nil {
		w = append(w, HostWarnings(p)...)
	}
	if note := flowFilesInCacheWarning(path); note != "" {
		w = append(w, note)
	}
	if len(w) > 0 {
		OnKeyWarnings(path, w)
	}
}
