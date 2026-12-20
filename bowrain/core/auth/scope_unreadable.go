package auth

import "fmt"

// ScopeUnreadableError reports a stored grant whose languages or coordinates
// value does not parse. The grant it belongs to holds nothing until a
// workspace admin repairs it: reading the value as the empty scope would
// widen the grant, and reading it as no grant would hand the member the
// workspace role instead.
type ScopeUnreadableError struct {
	Table     string // project_members or group_role_bindings
	Column    string // languages or coordinates
	ProjectID string
	UserID    string // set for project_members
	BindingID string // set for group_role_bindings
	Err       error
}

func (e *ScopeUnreadableError) Error() string {
	return fmt.Sprintf("unreadable %s.%s for project %s (user %q, binding %q): %v",
		e.Table, e.Column, e.ProjectID, e.UserID, e.BindingID, e.Err)
}

func (e *ScopeUnreadableError) Unwrap() error { return e.Err }
