package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/dataroot"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/storage"
)

// ResourceInfo describes a named resource (terms or content memory) in KAPI_HOME.
type ResourceInfo struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// resourceFlagAnnotation marks the flags AddResourceFlags registers.
const resourceFlagAnnotation = "kapi_resource_flag"

// AddResourceFlags adds the --name, --local, and --file flags to a command.
// These are mutually exclusive; default behavior (no flag) is the same as --local.
func AddResourceFlags(cmd Command) {
	cmd.Flags().String("name", "", "named resource in KAPI_HOME (e.g. --name project-terms)")
	cmd.Flags().Bool("local", false, "use resource in current directory")
	cmd.Flags().String("file", "", "explicit path to resource file")
	for _, n := range []string{"name", "local", "file"} {
		_ = cmd.Flags().SetAnnotation(n, resourceFlagAnnotation, []string{"true"})
	}
}

// resourceFlags reads the --name, --local and --file flags AddResourceFlags
// registered. A flag of the same name that means something else on another
// command reads as unset: `kapi up --local` runs the loop on this machine, and
// `kapi context redraft --file` names the document that holds a block. Neither
// selects a standalone store.
func resourceFlags(cmd Command) (name string, local bool, file string) {
	fs := cmd.Flags()
	own := func(n string) bool {
		f := fs.Lookup(n)
		return f != nil && f.Annotations[resourceFlagAnnotation] != nil
	}
	if own("name") {
		name, _ = fs.GetString("name")
	}
	if own("local") {
		local, _ = fs.GetBool("local")
	}
	if own("file") {
		file, _ = fs.GetString("file")
	}
	return name, local, file
}

// The stores `kapi terms` and `kapi memory` keep in the current folder outside a
// project.
const (
	folderTermsFile  = "terms.db"
	folderMemoryFile = "memory.db"
)

// resolveResourcePath resolves a resource file path from the --name, --local, and
// --file flags. The kind parameter is the subdirectory name ("terms", "memory"
// or "voice") and defaultFilename is the default filename for --local mode
// (e.g. "terms.db"). The same subdirectory names are what core/flow resolves a
// `memory:` or `terms:` reference against, so the two paths agree.
//
// Resolution order:
//   - --name <n>: <ConfigDir>/<kind>/<n>.db
//   - --local: ./<defaultFilename>
//   - --file <path>: <path>
//   - (no flag): ./<defaultFilename>, the same as --local
//
// Parent directories are created on demand.
func resolveResourcePath(cmd Command, kind, defaultFilename string) (string, error) {
	name, local, file := resourceFlags(cmd)

	// Check mutual exclusivity.
	flagCount := 0
	if name != "" {
		flagCount++
	}
	if local {
		flagCount++
	}
	if file != "" {
		flagCount++
	}
	if flagCount > 1 {
		return "", errors.New("--name, --local, and --file are mutually exclusive")
	}

	switch {
	case name != "":
		return resolveNamedResource(kind, name)
	case file != "":
		dir := filepath.Dir(file)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return "", fmt.Errorf("create directory %s: %w", dir, err)
		}
		return file, nil
	default:
		// --local or no flag: use current directory.
		return defaultFilename, nil
	}
}

// resolveNamedResource returns the path to a named resource in KAPI_HOME, for
// a name a person gave on the command line (--name, --termstore, --memory).
// The command may create the store, so the parent directory is created on
// demand. A name a recipe gives goes through recipeNamedStore instead.
func resolveNamedResource(kind, name string) (string, error) {
	if err := flow.CheckStoreName(name); err != nil {
		return "", err
	}

	dir := filepath.Join(ConfigDir(), kind)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create directory %s: %w", dir, err)
	}

	return filepath.Join(dir, name+".db"), nil
}

// recipeNamedStore returns the file of a named store a recipe gives, such as
// a profile's `termstore:`. The store is one of the person's own, named by
// name only: it must already exist as a regular file that resolves inside
// <ConfigDir>/<kind>, and the path returned is the resolved one. A recipe
// creates neither the store nor its directory (flow.NamedStorePath, the rule
// a step config's memory: and terms: references follow).
func recipeNamedStore(kind, name string) (string, error) {
	return flow.NamedStorePath(filepath.Join(ConfigDir(), kind), kind, name, ".db")
}

// ListNamedResources lists all .db files in <ConfigDir>/<kind>/. ConfigDir is
// platform-dependent (os.UserConfigDir), so this is ~/.config/kapi/<kind>/ on
// Linux but ~/Library/Application Support/kapi/<kind>/ on macOS. Unlike the
// app-config file there is no legacy fallback location here, a named store is
// only ever resolved under ConfigDir.
//
// The storage driver lists the databases, because in the browser they live in
// SQLite's memory, where os.ReadDir never sees them. Size and Modified come
// from the file when there is one, and are zero otherwise.
func ListNamedResources(kind string) ([]ResourceInfo, error) {
	dir, err := filepath.Abs(filepath.Join(ConfigDir(), kind))
	if err != nil {
		return nil, fmt.Errorf("resolve %s directory: %w", kind, err)
	}
	paths, err := storage.List(dir)
	if err != nil {
		return nil, err
	}

	var resources []ResourceInfo
	for _, p := range paths {
		if filepath.Dir(p) != dir || !strings.HasSuffix(p, ".db") {
			continue
		}
		r := ResourceInfo{Name: strings.TrimSuffix(filepath.Base(p), ".db"), Path: p}
		if info, err := os.Stat(p); err == nil {
			r.Size, r.Modified = info.Size(), info.ModTime()
		}
		resources = append(resources, r)
	}
	return resources, nil
}

// ConfigDir returns the kapi config root. Named resources (terms stores,
// content memories, voice profiles), flows, format presets, and the plugin dir
// all hang off it. It honors the KAPI_CONFIG_DIR env override (the isolation
// contract), else resolves to <dataroot.UserConfigDir()>/kapi (~/.config/kapi on
// Linux, ~/Library/Application Support/kapi on macOS). In a test binary that
// sets no KAPI_CONFIG_DIR it is a directory of the process's own, so no test
// reaches the developer's configuration by forgetting to isolate itself. Shared by every surface that
// derives kapi paths (the CLI, the Kapi Desktop backend), so the chain is
// defined once.
func ConfigDir() string {
	if dir := os.Getenv("KAPI_CONFIG_DIR"); dir != "" {
		return dir
	}
	configDir := dataroot.UserConfigDir()
	return filepath.Join(configDir, "kapi")
}
