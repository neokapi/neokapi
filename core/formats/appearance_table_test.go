package formats

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// readCell is what a format's vocabulary.yaml says of reading one construct. A
// format of several kinds of file says it for each of them.
type readCell struct {
	Status string            `yaml:"status"`
	Kinds  map[string]string `yaml:"kinds"`
}

const vocabulariesPage = "../../web/docs/contribute/vocabularies.md"

// TestAppearanceTable keeps the table of which kind of file is read for which
// name of a document's look in step with the vocabulary.yaml of each format.
// KAPI_UPDATE_GOLDEN=1 writes it.
func TestAppearanceTable(t *testing.T) {
	var registry struct {
		Constructs []struct {
			ID       string `yaml:"id"`
			Name     string `yaml:"name"`
			Category string `yaml:"category"`
		} `yaml:"constructs"`
	}
	data, err := os.ReadFile("constructs.yaml")
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(data, &registry))

	var ids, names []string
	for _, c := range registry.Constructs {
		if c.Category == "appearance" {
			ids, names = append(ids, c.ID), append(names, c.Name)
		}
	}
	require.NotEmpty(t, ids)

	// kind of file → construct → status
	kinds := map[string]map[string]string{}
	files, err := filepath.Glob("*/vocabulary.yaml")
	require.NoError(t, err)
	for _, file := range files {
		var doc struct {
			Constructs []struct {
				Construct string   `yaml:"construct"`
				Read      readCell `yaml:"read"`
			} `yaml:"constructs"`
		}
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, yaml.Unmarshal(data, &doc), file)
		for _, row := range doc.Constructs {
			if !strings.HasPrefix(row.Construct, "appearance.") {
				continue
			}
			require.Contains(t, ids, row.Construct, file)
			of := row.Read.Kinds
			if of == nil {
				of = map[string]string{filepath.Dir(file): row.Read.Status}
			}
			for kind, status := range of {
				if kinds[kind] == nil {
					kinds[kind] = map[string]string{}
				}
				kinds[kind][row.Construct] = status
			}
		}
	}

	var table strings.Builder
	table.WriteString("| | " + strings.Join(names, " | ") + " |\n|" + strings.Repeat(" --- |", len(names)+1) + "\n")
	read := func(kind string) int {
		n := 0
		for _, status := range kinds[kind] {
			if status == "lossless" || status == "lossy" {
				n++
			}
		}
		return n
	}
	byReach := slices.SortedFunc(maps.Keys(kinds), func(a, b string) int {
		return cmp.Or(cmp.Compare(read(b), read(a)), cmp.Compare(a, b))
	})
	for _, kind := range byReach {
		table.WriteString("| " + kind)
		for _, id := range ids {
			switch kinds[kind][id] {
			case "lossless":
				table.WriteString(" | Yes")
			case "lossy":
				table.WriteString(" | In part")
			default:
				table.WriteString(" | No")
			}
		}
		table.WriteString(" |\n")
	}

	page, err := os.ReadFile(vocabulariesPage)
	require.NoError(t, err)
	before, rest, ok := strings.Cut(string(page), "<!-- appearance-table:")
	require.True(t, ok, "the page has no place for the table")
	comment, rest, _ := strings.Cut(rest, "-->\n")
	_, after, ok := strings.Cut(rest, "<!-- /appearance-table -->")
	require.True(t, ok, "the page has no end of the table")
	want := before + "<!-- appearance-table:" + comment + "-->\n\n" + table.String() + "\n<!-- /appearance-table -->" + after
	if os.Getenv("KAPI_UPDATE_GOLDEN") == "1" {
		require.NoError(t, os.WriteFile(vocabulariesPage, []byte(want), 0o644))
		return
	}
	assert.Equal(t, want, string(page), "write the table again with KAPI_UPDATE_GOLDEN=1")
}
