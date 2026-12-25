package rulesview

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextop"
)

func TestWhereARuleHolds(t *testing.T) {
	at := func(channel string) map[string]string {
		return map[string]string{"product": "kapimart", "channel": channel}
	}
	scope := func(coordinates map[string]string) contextop.Scope {
		return contextop.Scope{Level: contextop.LevelProject, Coordinates: coordinates}
	}
	file := func(collection, name, channel string) Place {
		return Place{Name: name, Collection: collection, Coordinates: at(channel)}
	}
	// The store has one file with a place of its own, and the website two.
	shop := Places{
		Root: map[string]string{"product": "kapimart"},
		Collections: []Place{
			{Name: "Online Store", Coordinates: at("store")},
			{Name: "Website", Coordinates: at("web")},
			{Name: "Emails", Coordinates: at("mail")},
		},
		Files: []Place{
			file("Online Store", "src/en/cart.json", "store"),
			file("Online Store", "src/en/error-messages.properties", "reference"),
			file("Website", "web/en/index.html", "web"),
			file("Website", "web/en/api/index.html", "reference"),
			file("Website", "web/en/release-notes.md", "reference"),
		},
	}
	with := func(p Places, files ...Place) Places {
		p.Files = append(append([]Place{}, p.Files...), files...)
		return p
	}
	folders := Places{
		Root: at("web"),
		Files: []Place{
			file("", "README.md", "web"),
			file("", "docs/a.md", "docs"),
			file("", "docs/b.md", "docs"),
			file("", "app/c.json", "docs"),
			file("", "app/d.json", "web"),
		},
	}

	tests := []struct {
		name     string
		places   Places
		scope    contextop.Scope
		want     Where
		says     string
		narrowed bool
	}{
		{
			name: "every project", places: shop, scope: contextop.Scope{Level: contextop.LevelWorkspace, Coordinates: at("store")},
			want: Where{Kind: WhereWorkspace}, says: "every project in the workspace",
		},
		{
			name: "every profile of the project", places: shop, scope: contextop.Scope{Level: contextop.LevelProject, AllProfiles: true},
			want: Where{Kind: WhereProject}, says: "the whole project",
		},
		{
			name: "what every file shares", places: shop, scope: scope(map[string]string{"product": "kapimart"}),
			want: Where{Kind: WhereProject}, says: "the whole project",
		},
		{
			name: "one file of a collection, and some of another", places: shop, scope: scope(at("reference")),
			want: Where{Kind: WherePart, Groups: []WhereGroup{
				{Name: "Online Store", Files: []string{"error-messages.properties"}},
				{Name: "Website", Files: []string{"index.html", "release-notes.md"}},
			}},
			says: "error-messages.properties in Online Store, and index.html and release-notes.md in Website", narrowed: true,
		},
		{
			name: "all but one file of a collection", places: shop, scope: scope(at("store")),
			want: Where{Kind: WherePart, Groups: []WhereGroup{{Name: "Online Store", Files: []string{"cart.json"}}}},
			says: "cart.json in Online Store", narrowed: true,
		},
		{
			name: "a collection with no file yet", places: shop, scope: scope(at("mail")),
			want: Where{Kind: WherePart, Groups: []WhereGroup{{Name: "Emails"}}}, says: "Emails", narrowed: true,
		},
		{
			name: "a place no file sits at", places: shop, scope: scope(at("print")),
			want: Where{Kind: WhereNowhere}, says: "no file of this project", narrowed: true,
		},
		{
			name: "a whole collection beside one file of another",
			places: with(Places{Root: shop.Root, Collections: shop.Collections[:2]},
				file("Online Store", "a.json", "web"), file("Online Store", "b.json", "store"), file("Website", "c.html", "web")),
			scope: scope(at("web")),
			want:  Where{Kind: WherePart, Groups: []WhereGroup{{Name: "Online Store", Files: []string{"a.json"}}, {Name: "Website"}}},
			says:  "Website, and a.json in Online Store", narrowed: true,
		},
		{
			name: "two files of one name, and more than are named",
			places: with(shop, file("Website", "web/en/shop/index.html", "reference"), file("Website", "web/en/terms.md", "reference"),
				file("Website", "web/en/zones.md", "reference")),
			scope: scope(at("reference")),
			want: Where{Kind: WherePart, Groups: []WhereGroup{
				{Name: "Online Store", Files: []string{"error-messages.properties"}},
				{Name: "Website", Files: []string{"release-notes.md", "terms.md", "web/en/api/index.html"}, MoreFiles: 2},
			}},
			says:     "error-messages.properties in Online Store, and release-notes.md, terms.md, web/en/api/index.html and 2 more files in Website",
			narrowed: true,
		},
		{
			name: "folders, where no collection has a name", places: folders, scope: scope(at("docs")),
			want: Where{Kind: WherePart, Groups: []WhereGroup{{Name: "docs"}, {Name: "app", Files: []string{"c.json"}}}},
			says: "docs, and c.json in app", narrowed: true,
		},
		{
			name: "the project's root folder", places: folders, scope: scope(at("web")),
			want: Where{Kind: WherePart, Groups: []WhereGroup{{Name: RootFolder}, {Name: "app", Files: []string{"d.json"}}}},
			says: "the project's root folder, and d.json in app", narrowed: true,
		},
		{
			name: "a value within the scope's",
			places: Places{
				Space:       axis.NewSpace(map[string]axis.Spec{"age": {Kind: axis.KindRange}}, nil),
				Collections: []Place{{Name: "Games"}},
				Files: []Place{
					{Name: "a.md", Collection: "Games", Coordinates: map[string]string{"age": "14-16"}},
					{Name: "b.md", Collection: "Games"},
				},
			},
			scope: scope(map[string]string{"age": "13-17"}),
			want:  Where{Kind: WherePart, Groups: []WhereGroup{{Name: "Games", Files: []string{"a.md"}}}},
			says:  "a.md in Games", narrowed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.places.Where(tt.scope)
			assert.Equal(t, tt.want, got)
			says, narrowed := tt.places.Applies(tt.scope)
			assert.Equal(t, tt.says, says)
			assert.Equal(t, tt.narrowed, narrowed)
		})
	}
}
