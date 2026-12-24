// Package refusal marks an error whose text is written for whoever asked.
//
// A store or a service fails in one of two ways. Either what was asked for
// cannot be done, and the error says why ("invite expired"), or a read or a
// write failed, and the error's text is for the log. A surface that answers a
// person or a program has to tell the two apart before it shows an error's
// text, so the first kind has a type. An error without it is answered with a
// sentence of the surface's own.
package refusal

import (
	"errors"
	"fmt"
)

// Error is a refusal. Its text is a sentence for whoever made the request.
type Error struct {
	text string
	err  error
}

// Error is the sentence.
func (e *Error) Error() string { return e.text }

// Unwrap is the error the refusal was made from, when there is one.
func (e *Error) Unwrap() error { return e.err }

// New is a refusal that says text.
func New(text string) error { return &Error{text: text} }

// Newf is a refusal that says the formatted text. Every operand is shown, one
// under %w included, so an operand is a value of the request or an error whose
// text is fit to show.
func Newf(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	return &Error{text: err.Error(), err: err}
}

// From is err as a refusal: a check of what was asked for, whose error is
// already worded for whoever asked. It is nil for a nil err.
func From(err error) error {
	if err == nil {
		return nil
	}
	return &Error{text: err.Error(), err: err}
}

// Of finds the refusal in err's chain. Only its own text is fit to show: what
// is wrapped around it may name the operation that failed.
func Of(err error) (*Error, bool) { return errors.AsType[*Error](err) }
