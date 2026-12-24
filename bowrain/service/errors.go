package service

import "github.com/neokapi/neokapi/bowrain/core/refusal"

// Refusals of the service layer: what a request leaves out, or names and is not
// there.
var (
	ErrProjectRequired       = refusal.New("project is required")
	ErrProjectNameRequired   = refusal.New("project name is required")
	ErrSourceLocaleRequired  = refusal.New("source locale is required")
	ErrProjectIDRequired     = refusal.New("project ID is required")
	ErrBlockIDRequired       = refusal.New("block ID is required")
	ErrItemNameRequired      = refusal.New("item name is required")
	ErrVersionLabelRequired  = refusal.New("version label is required")
	ErrConnectorNameRequired = refusal.New("connector name is required")
	ErrConnectorNotFound     = refusal.New("connector not found")
)
