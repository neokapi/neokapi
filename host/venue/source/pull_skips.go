package source

import (
	"fmt"
	"io"
	"slices"
	"strings"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/termtext"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// collectionFilter is the set of collections a pull writes, from the names
// PullOptions.Collections gives. Nil writes every collection. A name the
// recipe does not declare is refused, with the names it does declare.
func (c *Connector) collectionFilter(names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	declared := map[string]bool{}
	var known []string
	for _, coll := range c.project.Recipe.Collections {
		if coll.Name != "" && !declared[coll.Name] {
			declared[coll.Name] = true
			known = append(known, coll.Name)
		}
	}
	only := make(map[string]bool, len(names))
	for _, n := range names {
		if !declared[n] {
			slices.Sort(known)
			return nil, fmt.Errorf("pull --collection: the recipe declares no collection named %q. It declares: %s", n, strings.Join(known, ", "))
		}
		only[n] = true
	}
	return only, nil
}

// pullsItem reports whether a pull limited to only writes item: every item
// when only is nil, and otherwise an item of one of its collections.
func (c *Connector) pullsItem(only map[string]bool, item string) bool {
	return only == nil || only[c.project.Recipe.CollectionForPath(item)]
}

// pullSkips gathers the items a pull skips because their source file is not
// in this checkout, so the pull reports them once per collection and reason
// rather than once per item and language.
type pullSkips struct {
	c     *Connector
	items []venueconn.SkippedItem
	// matched counts the files each of the recipe's items matches in this
	// checkout, keyed by collection and pattern. It is read on the first skip.
	matched map[patternKey]int
}

// patternKey keys an item by its collection and pattern.
type patternKey struct{ collection, pattern string }

// add records that the pull skipped item for language.
func (s *pullSkips) add(item, language string) {
	p := &s.c.project.Recipe.KapiProject
	claim, idx, ok := p.ItemForPath(item)
	entry := venueconn.SkippedItem{Item: item, Language: language, Reason: venueconn.SkipNoMatch}
	if ok {
		entry.Collection = p.Collections[idx].Name
		if s.matched == nil {
			s.matched = s.c.patternMatches()
		}
		if s.matched[patternKey{entry.Collection, claim.Path}] > 0 {
			entry.Reason = venueconn.SkipGone
		}
	}
	s.items = append(s.items, entry)
}

// patternMatches counts the files each of the recipe's items matches in this
// checkout, in one walk.
func (c *Connector) patternMatches() map[patternKey]int {
	recipe := c.project.Recipe
	items := recipe.KapiProject.IterateContent()
	expanded, _ := coreproj.ExpandItems(&recipe.KapiProject, c.project.Root, items,
		coreproj.GlobOptions{Excludes: recipe.Defaults.Exclude})
	out := make(map[patternKey]int, len(items))
	for i, it := range items {
		out[patternKey{it.Collection.Name, it.Item.Path}] += len(expanded[i])
	}
	return out
}

// report writes one line for each collection and reason, with the number of
// items and languages skipped, and returns every skip for the pull's result.
func (s *pullSkips) report(w io.Writer) []venueconn.SkippedItem {
	type group struct{ collection, reason string }
	items := map[group]map[string]bool{}
	langs := map[group]map[string]bool{}
	var order []group
	for _, e := range s.items {
		g := group{e.Collection, e.Reason}
		if items[g] == nil {
			items[g], langs[g] = map[string]bool{}, map[string]bool{}
			order = append(order, g)
		}
		items[g][e.Item] = true
		langs[g][e.Language] = true
	}
	slices.SortFunc(order, func(a, b group) int {
		return strings.Compare(a.collection+"\x00"+a.reason, b.collection+"\x00"+b.reason)
	})
	for _, g := range order {
		where := "content outside any named collection"
		if g.collection != "" {
			where = "collection " + termtext.Plain(g.collection, 0)
		}
		why := "the server still holds them, and other files under their pattern are here, so their source files are gone from this checkout"
		if g.reason == venueconn.SkipNoMatch {
			why = "no file in this checkout matches their pattern, as for files this checkout did not generate; the server keeps them"
		}
		fmt.Fprintf(w, "pull: skipped %d item(s) of %s in %d language(s): %s\n", len(items[g]), where, len(langs[g]), why)
	}
	return s.items
}
