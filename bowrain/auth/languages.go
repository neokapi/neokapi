package auth

import (
	"encoding/json"
	"fmt"
	"strings"
)

// marshalLanguages converts a slice of language tags to a JSON array string.
func marshalLanguages(langs []string) string {
	if len(langs) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(langs)
	return string(b)
}

// parseLanguages reads a languages column. An empty array is the unconstrained
// scope, which is what marshalLanguages writes for it. Any other value that
// does not parse as a JSON array of strings is an error: the unconstrained
// scope reaches every language, so reading a damaged row as unconstrained
// would widen the grant it belongs to.
func parseLanguages(s string) ([]string, error) {
	var langs []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &langs); err != nil {
		return nil, fmt.Errorf("unreadable languages %q: %w", s, err)
	}
	if langs == nil {
		return nil, fmt.Errorf("unreadable languages %q: not an array", s)
	}
	if len(langs) == 0 {
		return nil, nil
	}
	return langs, nil
}
