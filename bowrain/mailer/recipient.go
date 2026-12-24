package mailer

import (
	"regexp"
	"strings"
)

// emailRe finds an email address in what a mail server answers.
var emailRe = regexp.MustCompile(`[^\s<>"'(),;:\[\]]+@[^\s<>"'(),;:\[\]]+`)

// recipientError is a failed send with every email address taken out of its
// text. A log holds the text, and an address there names a person.
type recipientError struct {
	err  error
	text string
}

func (e *recipientError) Error() string { return e.text }
func (e *recipientError) Unwrap() error { return e.err }

// withoutRecipient is err with to, and any other email address, taken out of
// its text. to is looked for as it is written, because an address that is
// refused need not look like one.
func withoutRecipient(err error, to string) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if to != "" {
		text = strings.ReplaceAll(text, to, "[address]")
	}
	return &recipientError{err: err, text: emailRe.ReplaceAllString(text, "[address]")}
}
