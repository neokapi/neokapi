package passage

import (
	"net/url"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinkRoundTrip(t *testing.T) {
	site := Site{Server: "https://content.example.com", Workspace: "acme", Project: "p1", Stream: "main"}
	tests := []struct {
		name string
		site Site
		at   Address
		want string
	}{
		{
			"a document", site, Address{Doc: "docs/guide.md"},
			"https://content.example.com/acme/p/p1/s/main/at/docs/guide.md",
		},
		{
			"a block's own edition", site, At("docs/guide.md", "u-1a", model.EditionKey{}),
			"https://content.example.com/acme/p/p1/s/main/at/docs/guide.md?block=u-1a",
		},
		{
			"exact words of a translation", site,
			Address{Doc: "docs/guide.md", Block: "u-1a", Edition: model.Variant("nb"), Words: "vær & vind", Occurrence: 2},
			"https://content.example.com/acme/p/p1/s/main/at/docs/guide.md?block=u-1a&edition=nb#words=v%C3%A6r%20%26%20vind&occurrence=2",
		},
		{
			"names that need encoding", Site{Server: "http://localhost:8080", Workspace: "acme", Project: "p1", Stream: "feature/x"},
			At("a b/50% off?.docx!word/document.xml", "a#b@c", model.EditionKey{Locale: "en", Channel: "short"}),
			"http://localhost:8080/acme/p/p1/s/feature%2Fx/at/a%20b/50%25%20off%3F.docx%21word/document.xml?block=a%23b%40c&edition=en%3Bchannel%3Dshort",
		},
		{
			"names the link's own words use", Site{Server: "https://example.com", Workspace: "p", Project: "s", Stream: "at"},
			At("p/s/at/at.md", "u-1", model.EditionKey{}),
			"https://example.com/p/p/s/s/at/at/p/s/at/at.md?block=u-1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.site.Link(tt.at)
			assert.Equal(t, tt.want, got)
			site, at, err := ParseLink(got)
			require.NoError(t, err)
			assert.Equal(t, tt.site, site)
			assert.Equal(t, tt.at, at)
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
