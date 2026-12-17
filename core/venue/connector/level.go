package connector

import (
	"errors"
	"fmt"
	"io"
)

// WriteLevel writes which translations a pull wrote, when they are not the
// server's live ones: the line a build log shows for a pull at a release tag
// or one that fell back. It writes nothing for a live pull, or a result that
// names no level (a plugin older than the field).
func WriteLevel(w io.Writer, level, reason string) {
	switch level {
	case LevelPinned:
		fmt.Fprintf(w, "Wrote the pinned translations: %s\n", reason)
	case LevelBundle:
		fmt.Fprintf(w, "Wrote the published translations: %s\n", reason)
	case LevelLastKnown:
		fmt.Fprintf(w, "Wrote the last known translations: %s\n", reason)
	case LevelSource:
		fmt.Fprintf(w, "Wrote no translations; every file keeps what it held: %s\n", reason)
	}
}

// LevelError is the error a pull that fell back to its source returns when
// fail is set (--fail-on-unwritten): the server could not be reached and no
// pull had recorded translations to fall back on. Every other level, and any
// level without fail, is no error: a build never fails because a language
// lags.
func LevelError(level, reason string, fail bool) error {
	if !fail || level != LevelSource {
		return nil
	}
	return errors.New("no translations were written: " + reason)
}
