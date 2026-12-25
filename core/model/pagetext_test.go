package model

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The clients read the same cases (packages/kapi-format/src/page-text.test.ts),
// so that a page and the server agree on what a reader sees.
func TestPageTexts(t *testing.T) {
	raw, err := os.ReadFile("testdata/page-text.json")
	require.NoError(t, err)
	var cases []struct {
		Name string    `json:"name"`
		Runs []Run     `json:"runs"`
		Page []*string `json:"page"`
		Line string    `json:"line"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			before, err := json.Marshal(c.Runs)
			require.NoError(t, err)
			texts := PageTexts(c.Runs)
			var got []*string
			for _, r := range c.Runs {
				if r.Ph == nil {
					continue
				}
				if text, ok := texts[r.Ph]; ok {
					got = append(got, &text)
				} else {
					got = append(got, nil)
				}
			}
			assert.Equal(t, c.Page, got)
			assert.Equal(t, c.Line, RunsDisplayText(c.Runs))
			after, err := json.Marshal(c.Runs)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "the runs stay as the file holds them")
		})
	}
}
