package host

import (
	"context"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
)

// The first meeting between a checkout carrying context files and a store that
// has never held this project's context.
//
// A project's context lives in the user's workspace, and a checkout that
// arrived with `.kapi/terms.json`, `.kapi/voice.yaml`, `.kapi/memory/` or
// `.kapi/state/` carries a copy of someone's. Reading those files would make
// every checkout of the project answer with whatever its branch happens to
// hold, so kapi names them and the command that reads them, and leaves them
// alone. This is the whole of what the files do on their own.

// ContextImportCommand is what a person runs to read a layout into the store.
const ContextImportCommand = "kapi store import"

// ContextFilesNotice names the context files a checkout holds and the command
// that reads them.
type ContextFilesNotice struct {
	// Files are project-relative and sorted. A file outside the project is
	// named by its own path.
	Files []string `json:"files"`
	// Command is what reads them.
	Command string `json:"command"`
}

// Message renders the notice as the one line a surface prints.
func (n ContextFilesNotice) Message() string {
	return "this project has context files (" + n.list() +
		") that are not imported into its store yet. Nothing in them applies until `" + n.Command +
		"` imports them"
}

// list renders the files, naming at most three and counting the rest.
func (n ContextFilesNotice) list() string {
	const shown = 3
	if len(n.Files) <= shown {
		return strings.Join(n.Files, ", ")
	}
	return strings.Join(n.Files[:shown], ", ") + " and " + pluralUnit(len(n.Files)-shown, "other", "others")
}

// ContextFilesUnread reports the context files in a checkout when the
// project's shared store holds no context. It lists the paths without reading
// the contents of the files. projectPath may name the recipe or its directory.
func (a *App) ContextFilesUnread(ctx context.Context, projectPath string) (ContextFilesNotice, bool) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return ContextFilesNotice{}, false
	}
	files := contextFilesIn(layout)
	if len(files) == 0 {
		return ContextFilesNotice{}, false
	}
	_, raw, err := a.existingContext(ctx, layout.Root)
	if err != nil {
		return ContextFilesNotice{}, false
	}
	held, err := projectdb.HoldsContext(ctx, raw)
	if err != nil || held {
		return ContextFilesNotice{}, false
	}
	return ContextFilesNotice{Files: files, Command: ContextImportCommand}, true
}

// contextFilesIn lists the context files a checkout holds, project-relative and
// sorted: the sources a read would compile, and the decision record's shards
// named by their directory, since a person reads them as one record.
func contextFilesIn(layout project.Layout) []string {
	sources, err := committedContextSources(layout)
	if err != nil {
		return nil
	}
	files := make([]string, 0, len(sources)+1)
	for _, src := range sources {
		files = append(files, src.rel)
	}
	if shards := recordShardsIn(layout.Export().UnitStateDir()); len(shards) > 0 {
		files = append(files, relSlash(layout.Root, layout.Export().UnitStateDir())+"/")
	}
	sort.Strings(files)
	return files
}
