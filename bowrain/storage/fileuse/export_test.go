package fileuse

// Columns is the table and the column of every use.
func Columns() []string {
	columns := make([]string, len(uses))
	for i, u := range uses {
		columns[i] = u.column
	}
	return columns
}
