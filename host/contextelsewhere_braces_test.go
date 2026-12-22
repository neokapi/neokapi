package host

import (
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
)

// An item whose braces stand for more than project.MaxBraceAlternatives
// patterns lists no place, without building its alternatives; content
// resolution reports it, naming the collection. Its neighbours are listed.
func TestRulePlacesSkipsBracesPastTheCap(t *testing.T) {
	huge := "store/" + strings.Repeat("{0,1,2,3,4,5,6,7,8,9}", 20) + ".json"
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Collections: []project.Collection{
			{Name: "docs", Content: []project.ContentItem{{Path: "{docs,guides}/*.md"}}},
			{Name: "store", Content: []project.ContentItem{{Path: huge}}},
		},
	}
	a := &App{}
	start := time.Now()
	places := a.rulePlaces(proj, "")
	assert.Less(t, time.Since(start), 2*time.Second)
	var patterns []string
	for _, p := range places {
		patterns = append(patterns, p.Pattern)
	}
	assert.Equal(t, []string{"docs/*.md", "guides/*.md"}, patterns)
}
