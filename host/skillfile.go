package host

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/version"
	pluginreg "github.com/neokapi/neokapi/host/pluginhost/registry"
	"github.com/neokapi/neokapi/host/skills"
)

// skillFileState is the state of a skill file in a project, compared with the
// one this kapi ships. It determines whether kapi writes the file, for every
// command and app that puts the skill into a project.
type skillFileState int

const (
	// skillFileCurrent has the text this kapi ships. It is left as it is, also
	// when its mark has another version or it has no mark, so an upgrade that
	// changes no text changes no committed file.
	skillFileCurrent skillFileState = iota
	// skillFileOlder is kapi's own, written by an older release. It is updated,
	// and the project's assistant has files to update until then.
	skillFileOlder
	// skillFileOther is kapi's own, and one of the two versions is a development
	// build or no version, so neither is older. It is updated, with no hint
	// before.
	skillFileOther
	// skillFileNewer is kapi's own, written by a newer release, for example a
	// colleague's. It is left as it is.
	skillFileNewer
	// skillFileChanged is not what any kapi wrote: a person changed it. It is
	// left as it is.
	skillFileChanged
)

// skillFileStateOf compares a skill file in a project with the shipped one.
// retired reports a file kapi wrote before its files had a mark.
func skillFileStateOf(held, shipped []byte, retired func([]byte) bool) skillFileState {
	if skills.SameText(held, shipped) {
		return skillFileCurrent
	}
	_, wrote, owned := skills.Unstamp(held)
	switch {
	case owned && (version.IsDevBuild() || version.IsDevVersion(wrote)):
		return skillFileOther
	case owned:
		switch c := pluginreg.CompareSemver(wrote, version.Version); {
		case c < 0:
			return skillFileOlder
		case c > 0:
			return skillFileNewer
		}
		return skillFileOther
	case retired == nil || !retired(held):
		return skillFileChanged
	case version.IsDevBuild():
		return skillFileOther
	}
	return skillFileOlder
}

// stampSkillFile is a shipped skill file as this kapi writes it into a project.
// A development build writes "dev" for its version.
func stampSkillFile(shipped []byte) []byte {
	v := "dev"
	if !version.IsDevBuild() {
		v = strings.TrimPrefix(version.Version, "v")
	}
	return skills.Stamp(shipped, v)
}

// keptSkillFileNote is the line for a skill file kapi left as it is, at its
// path in the project.
func keptSkillFileNote(state skillFileState, path string) string {
	if state == skillFileNewer {
		return fmt.Sprintf("Kept %s, because a newer version of kapi wrote it.", path)
	}
	return fmt.Sprintf("Kept %s, because it was changed. To get the current version, delete the file and run `kapi connect` again.", path)
}
