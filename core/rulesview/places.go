package rulesview

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextop"
)

// Places are the points of one project a rule's scope is read against, to say
// where the rule holds.
type Places struct {
	// Space is the project's axis space, which says whether a scope covers a
	// point's coordinates.
	Space axis.Space
	// Root is the coordinates of the project's own point, where a rule that
	// holds across the project answers.
	Root map[string]string
	// Collections are the project's named collections and the coordinates of
	// each one's own point, in the order the project lists them.
	Collections []Place
	// Files are the project's source files and the coordinates of the point
	// each sits at, which can differ from its collection's. Name is the file's
	// project-relative, slash-separated path.
	Files []Place
}

// Place is one named point of a project: a collection, or a source file.
type Place struct {
	Name string
	// Collection is the named collection a file belongs to, empty for a file
	// in none and for a collection.
	Collection  string
	Coordinates map[string]string
}

// WhereKind says how much of a project a rule holds for.
type WhereKind string

const (
	// WhereWorkspace is every project in the workspace.
	WhereWorkspace WhereKind = "workspace"
	// WhereProject is the whole project.
	WhereProject WhereKind = "project"
	// WherePart is the parts Where.Groups names.
	WherePart WhereKind = "part"
	// WhereNowhere is no file of the project.
	WhereNowhere WhereKind = "nowhere"
)

// whereFilesNamed is how many files of one group a Where names.
const whereFilesNamed = 3

// RootFolder is the name of the group of files in the project's root folder.
const RootFolder = "."

// Where is where a rule holds, in parts, so that each screen writes it in its
// own language. String writes it in English.
type Where struct {
	Kind WhereKind `json:"kind"`
	// Groups are the parts of the project the rule holds for, for WherePart.
	Groups []WhereGroup `json:"groups,omitempty"`
}

// WhereGroup is one collection a rule holds for, or one folder for files that
// are in no named collection: the whole of it, or some of its files.
type WhereGroup struct {
	// Name is the collection or the folder, RootFolder for the project's root.
	Name string `json:"name"`
	// Files names the files the rule holds for when it does not hold for all of
	// the group, at most three of them, and MoreFiles counts the rest. A file
	// goes by its file name, or by its path when two of them share one.
	Files     []string `json:"files,omitempty"`
	MoreFiles int      `json:"more_files,omitempty"`
}

// Narrowed reports whether the rule holds for less than the whole project.
func (w Where) Narrowed() bool { return w.Kind == WherePart || w.Kind == WhereNowhere }

// String is where the rule holds as a phrase that follows "applies to".
func (w Where) String() string {
	switch w.Kind {
	case WhereWorkspace:
		return "every project in the workspace"
	case WhereProject:
		return "the whole project"
	case WhereNowhere:
		return "no file of this project"
	}
	var whole, some []string
	for _, g := range w.Groups {
		name := g.Name
		if name == RootFolder {
			name = "the project's root folder"
		}
		if len(g.Files) == 0 {
			whole = append(whole, name)
			continue
		}
		some = append(some, g.files()+" in "+name)
	}
	if len(some) == 0 {
		return strings.Join(whole, ", ")
	}
	// Each group of files ends in its collection, so the last one is set apart
	// from what stands before it.
	last := len(some) - 1
	before := slices.Concat(whole, some[:last])
	if len(before) == 0 {
		return some[last]
	}
	return strings.Join(before, ", ") + ", and " + some[last]
}

// files lists the files of a group the rule holds for in part.
func (g WhereGroup) files() string {
	names := g.Files
	last := names[len(names)-1]
	if g.MoreFiles > 0 {
		last = strconv.Itoa(g.MoreFiles) + " more files"
		if g.MoreFiles == 1 {
			last = "1 more file"
		}
	} else {
		names = names[:len(names)-1]
	}
	if len(names) == 0 {
		return last
	}
	return strings.Join(names, ", ") + " and " + last
}

// Applies says where a rule at scope holds, and whether that is less than the
// whole project.
func (p Places) Applies(scope contextop.Scope) (string, bool) {
	w := p.Where(scope)
	return w.String(), w.Narrowed()
}

// whereGroup is one collection or folder while its files are read against a
// scope.
type whereGroup struct {
	name    string
	files   int
	covered []string
}

// Where says where a rule at scope holds. The place of each file decides, since
// a file can have a place of its own inside its collection. A collection with
// no file yet goes by its own point.
func (p Places) Where(scope contextop.Scope) Where {
	if scope.Level == contextop.LevelWorkspace {
		return Where{Kind: WhereWorkspace}
	}
	if scope.AllProfiles && len(scope.Coordinates) == 0 {
		return Where{Kind: WhereProject}
	}
	collections := make(map[string]*whereGroup, len(p.Collections))
	groups := make([]*whereGroup, 0, len(p.Collections))
	for _, c := range p.Collections {
		g := &whereGroup{name: c.Name}
		collections[c.Name] = g
		groups = append(groups, g)
	}
	folders := map[string]*whereGroup{}
	for _, f := range p.Files {
		in, name := collections, f.Collection
		if name == "" {
			in, name = folders, path.Dir(f.Name)
		}
		g := in[name]
		if g == nil {
			g = &whereGroup{name: name}
			in[name] = g
			groups = append(groups, g)
		}
		g.files++
		if scope.CoversIn(p.Space, f.Coordinates) {
			g.covered = append(g.covered, f.Name)
		}
	}
	out := Where{Kind: WhereNowhere}
	whole := scope.CoversIn(p.Space, p.Root)
	for i, g := range groups {
		switch {
		case g.files == 0 && scope.CoversIn(p.Space, p.Collections[i].Coordinates), g.files > 0 && len(g.covered) == g.files:
			out.Groups = append(out.Groups, WhereGroup{Name: g.name})
			continue
		case len(g.covered) > 0:
			out.Groups = append(out.Groups, g.part())
		}
		whole = false
	}
	switch {
	case whole:
		return Where{Kind: WhereProject}
	case len(out.Groups) > 0:
		out.Kind = WherePart
	}
	return out
}

// part names the files of a group the scope covers.
func (g *whereGroup) part() WhereGroup {
	shared := map[string]int{}
	for _, f := range g.covered {
		shared[path.Base(f)]++
	}
	names := make([]string, 0, len(g.covered))
	for _, f := range g.covered {
		name := path.Base(f)
		if shared[name] > 1 {
			name = f
		}
		names = append(names, name)
	}
	slices.Sort(names)
	shown := min(len(names), whereFilesNamed)
	return WhereGroup{Name: g.name, Files: names[:shown], MoreFiles: len(names) - shown}
}
