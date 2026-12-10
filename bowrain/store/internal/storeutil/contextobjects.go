package storeutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
// anything but the server's own mark. It refuses a pusher that names nobody
// (platstore.ErrUnattributedObject). It refuses with platstore.ErrServerObject
// a judgement any other pusher writes, a server write outside the server's
// segments and judgements, and a server segment holding an operation outside
// the closed set of system writes (platstore.SystemOp).
func CheckPusher(name string, data []byte, p platstore.Pusher) error {
	if p.IsZero() {
		return fmt.Errorf("%w: %s", platstore.ErrUnattributedObject, name)
	}
	segment := workspace.SegmentWriter(name) == platstore.ServerWriter && strings.HasPrefix(name, workspace.RemoteLogDir)
	serverName := strings.HasPrefix(name, JudgedDir) || segment
	switch {
	case p.Server && (p != platstore.ServerPusher() || !serverName):
		return fmt.Errorf("%w: %s", platstore.ErrServerObject, name)
	case !p.Server && strings.HasPrefix(name, JudgedDir):
		return fmt.Errorf("%w: %s", platstore.ErrServerObject, name)
	case p.Server && segment:
		ops, err := segmentOps(data)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", platstore.ErrServerObject, name, err)
		}
		for _, op := range ops {
			if !platstore.SystemOp(op) {
				return fmt.Errorf("%w: %s holds a %s operation, which is no system write", platstore.ErrServerObject, name, op.Kind)
			}
		}
	}
	return nil
}

// SystemSegment reports whether a segment holds only system writes
// (platstore.SystemOp).
func SystemSegment(data []byte) bool {
	ops, err := segmentOps(data)
	if err != nil {
		return false
	}
	for _, op := range ops {
		if !platstore.SystemOp(op) {
			return false
		}
	}
	return true
}

// segmentOps reads the kind and payload of every operation a segment holds.
// A line that does not read, or names no kind, is an error.
func segmentOps(data []byte) ([]workspace.Op, error) {
	var out []workspace.Op
	for n, raw := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var line struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(raw, &line); err != nil || line.Kind == "" {
			return nil, fmt.Errorf("line %d is not an operation", n+1)
		}
		out = append(out, workspace.Op{Kind: line.Kind, Payload: line.Payload})
	}
	if len(out) == 0 {
		return nil, errors.New("the segment holds no operation")
	}
	return out, nil
}

// ContextObjectDigest is the hex SHA-256 digest of an object's bytes.
func ContextObjectDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
