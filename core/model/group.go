package model

// GroupStart signals the beginning of a structural group within a Layer. A table
// is a group of type RoleTable that holds one "table-row" group for every row,
// the empty ones included, and its Properties say how many columns it has (Grid).
type GroupStart struct {
	ID         string
	Name       string
	Type       string
	Properties map[string]string
}

// ResourceID returns the GroupStart's unique identifier.
func (g *GroupStart) ResourceID() string { return g.ID }

// GroupEnd signals the end of a structural group.
type GroupEnd struct {
	ID string
}

// ResourceID returns the GroupEnd's unique identifier.
func (ge *GroupEnd) ResourceID() string { return ge.ID }
