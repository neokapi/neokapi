package storeutil

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// JudgedDir holds the server's judgements of a project's operations: which
// operations its review gate judged when it accepted them. It sits beside the
// context layout and is no part of it. No route lists, reads or writes it, so
// a client never pulls it and never pushes into it.
const JudgedDir = "judged/"

// judgementName is the name of one judgement object, written by the server.
var judgementName = regexp.MustCompile(`^judged/bowrain/[0-9a-hjkmnp-tv-z]{24}\.json$`)

// JudgementObjectName is the object one judgement is kept in.
func JudgementObjectName(id string) string { return JudgedDir + "bowrain/" + id + ".json" }

// CheckContextDir refuses a directory the context layout does not have, or
// the server's judgements.
func CheckContextDir(dir string) error {
	switch dir {
	case workspace.RemoteLogDir, workspace.RemoteBlobDir, workspace.RemoteCheckpointsDir, JudgedDir:
		return nil
	}
	return fmt.Errorf("%q is not a directory of the context layout", dir)
}

// CheckContextObjectName refuses a name outside the context layout and the
// server's judgements.
func CheckContextObjectName(name string) error {
	if !workspace.ValidObjectName(name) && !judgementName.MatchString(name) {
		return fmt.Errorf("%q is not a name in the context layout", name)
	}
	return nil
}

// CheckContextObject refuses an object a put must not write: a name outside
// the context layout, or a blob whose name is not the address of its bytes.
// An object is created once, so a blob stored under the wrong bytes would
// refuse every later push of the right ones.
func CheckContextObject(name string, data []byte) error {
	if err := CheckContextObjectName(name); err != nil {
		return err
	}
	if strings.HasPrefix(name, workspace.RemoteBlobDir) &&
		workspace.BlobObjectName(workspace.BlobAddress(data)) != name {
		return fmt.Errorf("%q is not the address of the bytes it holds", name)
	}
	return nil
}

// CheckPusher refuses a put whose pusher could make the server's authorship
// anything but the server's own mark: a pusher that names nobody
// (platstore.ErrUnattributedObject), a judgement any other pusher writes, and
// a server write outside the server's segments and judgements
// (platstore.ErrServerObject).
func CheckPusher(name string, p platstore.Pusher) error {
	if p.IsZero() {
		return fmt.Errorf("%w: %s", platstore.ErrUnattributedObject, name)
	}
	serverName := strings.HasPrefix(name, JudgedDir) || workspace.SegmentWriter(name) == platstore.ServerWriter && strings.HasPrefix(name, workspace.RemoteLogDir)
	switch {
	case p.Server && (p != platstore.ServerPusher() || !serverName):
		return fmt.Errorf("%w: %s", platstore.ErrServerObject, name)
	case !p.Server && strings.HasPrefix(name, JudgedDir):
		return fmt.Errorf("%w: %s", platstore.ErrServerObject, name)
	}
	return nil
}

// ContextObjectDigest is the hex SHA-256 digest of an object's bytes.
func ContextObjectDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
