package format

import "fmt"

// StringList reads a list of strings from a configuration value: a []string
// set in code, or the []any that a decoded recipe (kapi.yaml) or JSON
// configuration holds. It reports false for any other value, or for a list
// with an item that is not a string.
func StringList(val any) ([]string, bool) {
	switch v := val.(type) {
	case []string:
		return v, true
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// CodeFinderRules reads a format's code_finder_rules: a list of patterns
// (StringList), or the Okapi bridge's map of count plus rule0, rule1 and so on.
func CodeFinderRules(val any) ([]string, error) {
	if rules, ok := StringList(val); ok {
		return rules, nil
	}
	m, ok := val.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a list of patterns, got %T", val)
	}
	count := 0
	switch c := m["count"].(type) {
	case int:
		count = c
	case float64:
		count = int(c)
	}
	var rules []string
	for i := range count {
		if rule, ok := m[fmt.Sprintf("rule%d", i)].(string); ok {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}
