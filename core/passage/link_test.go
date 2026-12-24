package passage

import (
	"encoding/json"
	"net/url"
	"os"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The links in testdata are the ones the TypeScript reader and writer are
// tested with too (packages/kapi-format), so a link has one spelling whoever
// writes it.
func TestLinkRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("testdata/links.json")
	require.NoError(t, err)
	var tests []struct {
		Name      string
		Server    string
		Workspace string
		Project   string
		Stream    string
		At        Address
		Link      string
	}
	require.NoError(t, json.Unmarshal(raw, &tests))
	require.NotEmpty(t, tests)
	for _, tt := range tests {
		t.Run(tt.Name, func(t *testing.T) {
			site := Site{Server: tt.Server, Workspace: tt.Workspace, Project: tt.Project, Stream: tt.Stream}
			assert.Equal(t, tt.Link, site.Link(tt.At))
			gotSite, gotAt, err := ParseLink(tt.Link)
			require.NoError(t, err)
			assert.Equal(t, site, gotSite)
			assert.Equal(t, tt.At, gotAt)
		})
	}
}

// The words are content. No part of a link a browser sends to a server holds
// them.
func TestLinkSendsNoWordsToTheServer(t *testing.T) {
	at := At("docs/guide.md", "u-1", model.Variant("nb"))
	at.Words, at.Occurrence = "hemmelig pris", 2
	u, err := url.Parse(Site{Server: "https://x.example", Workspace: "w", Project: "p1"}.Link(at))
	require.NoError(t, err)
	assert.Equal(t, "/w/p/p1/s/main/at/docs/guide.md?block=u-1&edition=nb", u.RequestURI())
	assert.Contains(t, u.Fragment, "hemmelig pris")
}

func TestLinkDefaultsAndGaps(t *testing.T) {
	at := At("a.md", "u-1", model.EditionKey{})
	assert.Equal(t, "https://x.example/w/p/p1/s/main/at/a.md?block=u-1",
		Site{Server: "https://x.example/", Workspace: "w", Project: "p1"}.Link(at), "the main stream, and one slash")
	assert.Empty(t, Site{}.Link(at), "a project on no server has no link")
	assert.Empty(t, Site{Server: "https://x.example", Workspace: "w", Project: "p1"}.Link(Address{}), "no document, no link")
}

func TestParseLinkRefuses(t *testing.T) {
	for _, raw := range []string{
		"", "docs/guide.md#u-1", "https://x.example/", "https://x.example/w/p/p1/s/main/read/a.md",
		"https://x.example/w/p/p1/s/main/at/a.md?block=u-1&edition=not%20a%20language",
		"https://x.example/w/p/p1/s/main/at/a.md#words=hello",
		"https://x.example/w/p/p1/s/main/at/a.md?block=u-1#words=x&occurrence=two",
		"https://x.example/w/p/p1/s/main/at/a.md?block=u-1#words=%zz",
	} {
		_, _, err := ParseLink(raw)
		var refusal *change.Error
		require.ErrorAs(t, err, &refusal, raw)
		assert.Equal(t, change.CodeInvalid, refusal.Code, raw)
	}
}
