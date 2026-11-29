// Package filelock is a cross-process advisory lock on one file.
//
// Several kapi processes work on one machine at once: an agent's MCP server, a
// CLI run and Kapi Desktop, each its own process. When two of them write the
// same thing (a SQLite database, a document in a working tree), something has
// to put them in order. A Lock does it with the kernel's advisory lock
// (flock(2) on Unix, LockFileEx on Windows) on a lock file of its own. A
// writer that finds the lock held tries again after a short pause, a longer
// one each time up to maxBackoff, until it holds the lock or its context is
// done, so a caller that gives up stops waiting at once.
//
// The lock is advisory and same-machine. It orders the processes that take
// it, and nothing else: an editor saving the same file never asks.
//
// The kernel lock belongs to an open file description, so two Locks on one
// path exclude each other even inside one process. One Lock shared by several
// goroutines is ordered by its own mutex. A platform with no lock between
// processes (the browser build, which runs one process) keeps the part that
// holds within one: the Locks on one path take one mutex of the process, so
// two goroutines writing one file still take turns (Supported is false there).
package filelock

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"
)

// Lock is an advisory lock on one lock file. A nil *Lock is a lock that does
// nothing.
type Lock struct {
	mu   sync.Mutex
	path string
	file *os.File
	// holder is the lock's key in the record of what Acquire holds, empty
	// for a Lock taken another way.
	holder string
}

// Open opens the lock file at path, creating it if absent, and returns a Lock
// on it, not yet held.
//
// A lock file that cannot be created is reported: a caller that asked for
// cross-process ordering and silently did not get it would be told the order
// holds when it does not.
func Open(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return nil, fmt.Errorf("open the lock file %s: %w", path, err)
	}
	return &Lock{path: path, file: f}, nil
}

// Path is the lock file's path.
func (l *Lock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Lock blocks until this Lock holds the lock, or ctx is done, and then
// returns ctx's error.
//
// The wait is a loop of attempts that never block: the lock is tried, and
// while someone else holds it the next try comes after a pause that starts at
// firstBackoff and doubles up to maxBackoff. A cancelled context ends the
// pause, so a waiter stops waiting as soon as its caller gives up, whatever
// the holder does. An uncontended lock is taken by the first try.
func (l *Lock) Lock(ctx context.Context) error {
	return l.lock(stopWith(ctx))
}

// stop says when a waiter no longer wants the lock: done is closed then, and
// err says why, or is nil while the waiter still wants it.
type stop struct {
	done <-chan struct{}
	err  func() error
}

// stopWith is the stop of a context.
func stopWith(ctx context.Context) stop { return stop{done: ctx.Done(), err: ctx.Err} }

// lock is Lock, waiting until s says to stop.
func (l *Lock) lock(s stop) error {
	if l == nil || l.file == nil {
		return nil
	}
	if err := s.err(); err != nil {
		return err
	}
	pause := firstBackoff
	var timer *time.Timer
	for {
		held, err := l.tryLock()
		if err != nil {
			return fmt.Errorf("take the lock on %s: %w", l.path, err)
		}
		if held {
			return nil
		}
		if timer == nil {
			timer = time.NewTimer(pause)
			defer timer.Stop()
		} else {
			timer.Reset(pause)
		}
		select {
		case <-s.done:
			return s.err()
		case <-timer.C:
		}
		pause = min(2*pause, maxBackoff)
	}
}

// The pause between two tries of a held lock starts at firstBackoff and
// doubles up to maxBackoff. A waiter then learns of a release within
// maxBackoff, and a lock held for a long write costs its waiters a few
// system calls a second. A test lengthens them to show which waits pause.
var (
	firstBackoff = time.Millisecond
	maxBackoff   = 50 * time.Millisecond
)

// Unlock gives the lock back. It is safe on a nil Lock, so every caller writes
// it once.
func (l *Lock) Unlock() {
	if l == nil || l.file == nil {
		return
	}
	l.forgetHolder()
	_ = unlockFile(l.file)
	l.mu.Unlock()
}

// Close releases the lock file's descriptor, and with it any lock still held.
// The file itself stays, so the next Open finds it.
func (l *Lock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	l.forgetHolder()
	f := l.file
	l.file = nil
	releaseOnClose(f)
	return f.Close()
}
