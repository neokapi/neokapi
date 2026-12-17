// Package panics turns a panic into a value, so that work run for one caller
// cannot stop the process.
//
// A recover reaches only panics of its own goroutine. Code that starts
// goroutines and waits for them uses a Relay, which raises the panic again on
// the waiting goroutine, where the caller's Catch can reach it.
//
// A fatal error of the Go runtime, such as concurrent map writes or running
// out of memory, is not a panic and still ends the process.
package panics

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
)

// Error is a caught panic. Its text holds the panic value, which can carry
// content or internals, so it belongs in logs and not in a message to a user.
//
// It does not unwrap to the panic value: a panic raised with a cancellation or
// an upstream error is still a panic, and must not be handled as either.
type Error struct {
	Value any
	pcs   []uintptr
}

func (e *Error) Error() string { return fmt.Sprintf("panicked: %v", e.Value) }

// StackTrace is the program counters of the panicking goroutine, innermost
// first. The error tracker reads the stack of an error through this method.
func (e *Error) StackTrace() []uintptr { return e.pcs }

// Stack is the stack as text, one function and position per frame.
func (e *Error) Stack() string {
	var b strings.Builder
	frames := runtime.CallersFrames(e.pcs)
	for {
		f, more := frames.Next()
		if f.Function != "" {
			fmt.Fprintf(&b, "%s\n\t%s:%d\n", f.Function, f.File, f.Line)
		}
		if !more {
			return b.String()
		}
	}
}

// maxFrames bounds the stack an Error keeps.
const maxFrames = 64

// Catch runs fn and returns the panic that stopped it, or nil. A panic a Relay
// raised again keeps the stack of the goroutine it started on. Catch leaves
// runtime.Goexit alone: the goroutine still ends.
func Catch(fn func()) (caught *Error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if e, ok := r.(*Error); ok {
			caught = e
			return
		}
		pcs := make([]uintptr, maxFrames)
		// Skip runtime.Callers and this function.
		caught = &Error{Value: r, pcs: pcs[:runtime.Callers(2, pcs)]}
	}()
	fn()
	return nil
}

// Relay carries a panic from goroutines to the one that waits for them. Each
// goroutine runs its work in Run, and the waiter calls Raise once they have
// all ended. The zero value is ready to use.
type Relay struct{ first atomic.Pointer[Error] }

// Run runs fn and keeps the first panic of all the Relay's goroutines.
func (r *Relay) Run(fn func()) {
	if e := Catch(fn); e != nil {
		r.first.CompareAndSwap(nil, e)
	}
}

// Raise panics with the panic Run kept, if any.
func (r *Relay) Raise() {
	if e := r.first.Load(); e != nil {
		panic(e)
	}
}
