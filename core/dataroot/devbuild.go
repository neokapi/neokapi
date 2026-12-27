package dataroot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/neokapi/neokapi/core/version"
)

// A development build of kapi does not open a person's own workspace.
//
// The data at the platform's default place is a person's, unless a mark there
// (DevBuildMark) shows that only development builds have used it. A
// development build (version.IsDevBuild) that finds data with no mark stops
// before it opens, migrates or writes any of it. Where there is no data yet
// it sets the mark and goes on, so on a machine with no released kapi the
// development builds share one workspace. A published build removes the mark, so
// a workspace it has used is a person's from then on.
//
// The rule applies to the default place only. A data root that KAPI_DATA_DIR
// or XDG_DATA_HOME moves elsewhere is open to every build. The lock files
// under the data root are outside the rule: they have no content, and every
// build that writes one file has to take the same lock.
//
// CheckBuild is the test on its own. AdmitBuild is the test before a write.

// EnvAllowDevBuild names the environment variable that lets a development
// build use the workspace at the default place: 1, true or yes. It applies to
// the process it is set for and the processes that one starts. No file sets
// it.
const EnvAllowDevBuild = "KAPI_ALLOW_DEV_BUILD"

// DevBuildMark is the file in the data root that marks its data as made by
// development builds only.
const DevBuildMark = "development-build"

// devBuildMarkText is the content of the mark, for a person who finds it.
const devBuildMarkText = "Only development builds of kapi have used the data in this directory.\n" +
	"A published build of kapi removes this file when it uses the data.\n"

// The directories under the data root that hold saved data: the workspaces,
// the checkouts' state (CheckoutsDirName) and the state of folders opened with
// no project manifest.
const (
	WorkspacesDirName = "workspaces"
	DraftsDirName     = "drafts"
)

// ErrDevBuild is the error a development build stops with at a workspace that
// is a person's own. The error is a *DevBuildError.
var ErrDevBuild = errors.New("a development build of kapi does not open your workspace")

// DevBuildError reports that a development build stopped before it used the
// data in Dir.
type DevBuildError struct {
	// Version is the build's version.
	Version string
	// Dir is the data root that contains the data.
	Dir string
}

func (e *DevBuildError) Error() string {
	v := e.Version
	if v == "" {
		v = "no version"
	}
	return fmt.Sprintf("this is a development build of kapi (%s), and it stopped before it opened your kapi workspace in %s. "+
		"To give this build a workspace of its own, set %s to another directory. "+
		"To open your workspace with this build, set %s=1. The build can then migrate your data, and an earlier kapi may not open it again",
		v, e.Dir, EnvDir, EnvAllowDevBuild)
}

// Unwrap makes errors.Is(err, ErrDevBuild) true.
func (e *DevBuildError) Unwrap() error { return ErrDevBuild }

// CheckBuild reports whether this build may use the data root's saved data: a
// *DevBuildError when it is a development build and the data is a person's
// own. It reads and writes nothing in the workspace, so a surface calls it to
// stop before it starts on a project.
func CheckBuild() error {
	return checkBuild(Dir(), thisBuild())
}

// AdmitBuild is CheckBuild for a caller about to open or write path. A path
// outside the default place is admitted. On the default place a development
// build that finds no data sets the mark, and a published build removes it.
func AdmitBuild(path string) error {
	return admitBuild(path, thisBuild())
}

// build is what the rule depends on: the running binary's version, whether
// the person allowed it, and the default place.
type build struct {
	version string
	dev     bool
	allowed bool
	// place is the platform's default data root.
	place string
}

func thisBuild() build {
	return build{
		version: version.Version,
		dev:     version.IsDevBuild(),
		allowed: devBuildAllowed(os.Getenv(EnvAllowDevBuild)),
		place:   DefaultDir(),
	}
}

// DefaultDir is the platform's default data root: the result of Dir in a
// published binary when no variable moves it.
func DefaultDir() string { return defaultDir(os.Getenv, runtime.GOOS) }

// devBuildAllowed reads the setting. Only an affirmative value allows, so
// KAPI_ALLOW_DEV_BUILD=0 does not.
func devBuildAllowed(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// defaultDir is the data root with neither variable that moves it set.
func defaultDir(getenv func(string) string, goos string) string {
	return dataDir(func(name string) string {
		if name == EnvDir || name == envXDGDataHome {
			return ""
		}
		return getenv(name)
	}, goos)
}

func checkBuild(root string, b build) error {
	if !b.dev || b.allowed || !beneath(b.place, root) {
		return nil
	}
	return b.stopAtData()
}

func admitBuild(path string, b build) error {
	if !beneath(b.place, path) {
		return nil
	}
	mark := filepath.Join(b.place, DevBuildMark)
	if !b.dev {
		// A mark that cannot be removed leaves the published build working.
		_ = os.Remove(mark)
		return nil
	}
	if hasSavedData(b.place) {
		if b.allowed {
			return nil
		}
		return b.stopAtData()
	}
	// The mark is on disk before the first data is, so another development
	// build that finds the data finds the mark too.
	if err := os.MkdirAll(b.place, 0o755); err != nil {
		return fmt.Errorf("create kapi's data directory: %w", err)
	}
	if err := os.WriteFile(mark, []byte(devBuildMarkText), 0o644); err != nil {
		return fmt.Errorf("mark %s as the workspace of a development build: %w", b.place, err)
	}
	return nil
}

// stopAtData is the error for data at the default place that has no mark, and
// nil when there is no data or it is marked. It looks for the data first: a
// development build that starts beside this one writes the mark before any
// data, so data with no mark is never one it is still creating.
func (b build) stopAtData() error {
	if !hasSavedData(b.place) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(b.place, DevBuildMark)); err == nil {
		return nil
	}
	return &DevBuildError{Version: b.version, Dir: b.place}
}

// hasSavedData reports whether the data root contains a workspace, a checkout's
// state or a draft's. One that cannot be looked at counts as there.
func hasSavedData(root string) bool {
	for _, name := range []string{WorkspacesDirName, CheckoutsDirName, DraftsDirName} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// beneath reports whether path is dir or lies under it, with the links on
// both resolved.
func beneath(dir, path string) bool {
	rel, err := filepath.Rel(NormalizePath(dir), NormalizePath(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
