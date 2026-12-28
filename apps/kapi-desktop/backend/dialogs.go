package backend

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/project"
)

// BrowsePathFilter mirrors the schema-form host's SchemaFormFileFilter.
// Extensions is a space-delimited glob list, e.g. "*.tmx" or "*.html *.htm".
type BrowsePathFilter struct {
	Name       string `json:"name"`
	Extensions string `json:"extensions"`
}

// BrowsePathRequest mirrors the schema-form host's SchemaFormBrowseRequest.
// It is the generic browse request the schema-form PathPicker widget hands to
// the host so file/folder path fields get native dialogs in kapi-desktop.
type BrowsePathRequest struct {
	// Kind is "file" for a file dialog or "directory" for a folder dialog.
	Kind string `json:"kind"`
	// Field is the schema property name driving the request (for logging/routing).
	Field string `json:"field"`
	// CurrentValue seeds the dialog with the field's current path.
	CurrentValue string `json:"currentValue,omitempty"`
	// Title is an optional dialog title from the schema.
	Title string `json:"title,omitempty"`
	// ForSaveAs requests a save dialog instead of an open dialog (file kind only).
	ForSaveAs bool `json:"forSaveAs,omitempty"`
	// Filters are named file-extension filters (file dialogs only).
	Filters []BrowsePathFilter `json:"filters,omitempty"`
	// Accepts are bare extension hints (e.g. ["html", "txt"]) from x-path.accepts.
	Accepts []string `json:"accepts,omitempty"`
}

// BrowsePath shows a native file/folder dialog for a schema-form path field and
// returns the chosen path (empty string when the user cancels). It is the
// host-side implementation of the shared schema-form PathPicker widget's
// `onBrowse` capability: kapi-desktop maps the generic browse request onto the
// same Wails dialog API that powers OpenProjectDialog / AddFilesDialog.
func (a *App) BrowsePath(req BrowsePathRequest) (string, error) {
	if a.app == nil {
		return "", nil
	}

	// Directory picker: an open-file dialog scoped to directories.
	if req.Kind == "directory" {
		dlg := a.app.Dialog.OpenFile().
			CanChooseDirectories(true).
			CanChooseFiles(false).
			CanCreateDirectories(true)
		if req.Title != "" {
			dlg.SetTitle(req.Title)
		}
		if dir := seedDirectory(req.CurrentValue); dir != "" {
			dlg.SetDirectory(dir)
		}
		path, err := dlg.PromptForSingleSelection()
		if err != nil {
			return "", err
		}
		return path, nil
	}

	// Save-as file dialog.
	if req.ForSaveAs {
		dlg := a.app.Dialog.SaveFile().CanCreateDirectories(true)
		if req.Title != "" {
			dlg.SetMessage(req.Title)
		}
		for _, f := range browseFilters(req) {
			dlg.AddFilter(f.name, f.pattern)
		}
		if dir, name := seedDirAndName(req.CurrentValue); dir != "" || name != "" {
			if dir != "" {
				dlg.SetDirectory(dir)
			}
			if name != "" {
				dlg.SetFilename(name)
			}
		}
		path, err := dlg.PromptForSingleSelection()
		if err != nil {
			return "", err
		}
		return path, nil
	}

	// Open file dialog.
	dlg := a.app.Dialog.OpenFile().
		CanChooseFiles(true).
		CanChooseDirectories(false)
	if req.Title != "" {
		dlg.SetTitle(req.Title)
	}
	for _, f := range browseFilters(req) {
		dlg.AddFilter(f.name, f.pattern)
	}
	if dir := seedDirectory(req.CurrentValue); dir != "" {
		dlg.SetDirectory(dir)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil {
		return "", err
	}
	return path, nil
}

// browseFilters converts the schema-form filters/accepts into Wails dialog
// filters. Wails expects a semicolon-separated glob list ("*.html;*.htm"),
// while the schema-form filters carry a space-delimited list ("*.html *.htm").
// Bare `accepts` hints (e.g. "html") are folded into a single filter. An
// "All Files" catch-all is always appended so users can override the filter.
func browseFilters(req BrowsePathRequest) []struct{ name, pattern string } {
	var out []struct{ name, pattern string }
	for _, f := range req.Filters {
		pattern := toWailsPattern(strings.Fields(f.Extensions))
		if pattern == "" {
			continue
		}
		name := f.Name
		if name == "" {
			name = "Files"
		}
		out = append(out, struct{ name, pattern string }{name, pattern})
	}
	if len(req.Accepts) > 0 {
		globs := make([]string, 0, len(req.Accepts))
		for _, ext := range req.Accepts {
			ext = strings.TrimSpace(ext)
			if ext == "" {
				continue
			}
			ext = strings.TrimPrefix(ext, ".")
			globs = append(globs, "*."+ext)
		}
		if pattern := toWailsPattern(globs); pattern != "" {
			out = append(out, struct{ name, pattern string }{"Supported Files", pattern})
		}
	}
	out = append(out, struct{ name, pattern string }{"All Files", "*"})
	return out
}

// toWailsPattern joins globs into the semicolon-separated form Wails expects.
func toWailsPattern(globs []string) string {
	cleaned := make([]string, 0, len(globs))
	for _, g := range globs {
		g = strings.TrimSpace(g)
		if g != "" {
			cleaned = append(cleaned, g)
		}
	}
	return strings.Join(cleaned, ";")
}

// seedDirectory returns a directory to seed a dialog with, derived from the
// field's current value (its parent directory, or the value itself if it is an
// existing directory). Returns "" when nothing useful can be derived.
func seedDirectory(current string) string {
	if current == "" {
		return ""
	}
	if info, err := os.Stat(current); err == nil && info.IsDir() {
		return current
	}
	dir := filepath.Dir(current)
	if dir == "." || dir == "" {
		return ""
	}
	return dir
}

// seedDirAndName splits a current path into the directory + filename used to
// seed a save dialog.
func seedDirAndName(current string) (dir, name string) {
	if current == "" {
		return "", ""
	}
	return filepath.Dir(current), filepath.Base(current)
}

// OpenProjectDialog shows a native folder-open dialog and opens the kapi
// project it contains. A kapi project is a folder holding a kapi.yaml recipe,
// so the user picks the folder rather than a branded file.
func (a *App) OpenProjectDialog() (*TabInfo, error) {
	a.actionUsed("open_project_folder")
	if a.app == nil {
		return nil, nil
	}

	dir, err := a.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
	if err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, nil // user canceled
	}

	// Any folder opens. One without a kapi.yaml opens on the recipe kapi init
	// would write there, and gets the file when a person first changes it.
	return a.OpenProject(dir)
}

// SaveProjectDialog shows a native folder picker and saves the project's
// kapi.yaml into the chosen folder. The recipe filename is fixed, so "save as"
// relocates the project to a new folder and derives the project name from it.
func (a *App) SaveProjectDialog(tabID string) (*TabInfo, error) {
	a.actionUsed("save_project")
	saved, err := a.saveProjectInFolder(tabID, nil)
	if err != nil || saved == nil {
		return nil, err
	}
	return &saved.Tab, nil
}

// SaveProjectSnapshot writes the submitted recipe. A canceled folder selection leaves the tab unchanged.
func (a *App) SaveProjectSnapshot(tabID string, snapshot *project.KapiProject, saveAs bool) (*SavedProjectSnapshot, error) {
	a.actionUsed("save_project")
	if snapshot == nil {
		return nil, errors.New("project snapshot is required")
	}
	a.mu.RLock()
	op := a.projects[tabID]
	needsPath := op != nil && !op.contextOnly && (saveAs || op.Path == "")
	a.mu.RUnlock()
	if needsPath {
		return a.saveProjectInFolder(tabID, snapshot)
	}
	return a.persistProject(tabID, snapshot, "", false)
}

func (a *App) saveProjectInFolder(tabID string, snapshot *project.KapiProject) (*SavedProjectSnapshot, error) {
	if a.app == nil {
		return nil, nil
	}

	dlg := a.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true)

	// Seed the picker at the current project's parent directory.
	if dir := a.GetBasePath(tabID); dir != "" {
		dlg.SetDirectory(filepath.Dir(dir))
	}

	dir, err := dlg.PromptForSingleSelection()
	if err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, nil // user canceled
	}

	return a.persistProject(tabID, snapshot, filepath.Join(dir, project.RecipeFileName), true)
}

// BrowseProjectLocation shows a native directory picker and returns the selected path.
// Used during "New Project" to choose where to save the project.
func (a *App) BrowseProjectLocation() string {
	if a.app == nil {
		return ""
	}

	path, err := a.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return ""
	}
	return path
}
