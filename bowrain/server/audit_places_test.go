package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// An entry of the audit log about one text or document says where it stands
// now, on the stream the entry is about. One about several, or about one that
// is gone, names no place.
func TestAuditLog_SaysWhereATextStands(t *testing.T) {
	srv, base, token := contextEventsServer(t)
	ctx := t.Context()
	bare := srv.ContentStore
	cs := bevent.NewEventEmittingStore(bare, srv.EventBus)
	srv.ContentStore = cs

	proj := &platstore.Project{Name: "Shop", WorkspaceID: "test-ws", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, cs.CreateProject(ctx, proj))
	for _, name := range []string{"guide.md", "old.md"} {
		require.NoError(t, bare.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: name, Format: "markdown", ItemType: "file"}))
	}
	require.NoError(t, bare.StoreBlocksForItem(ctx, proj.ID, "main", "guide.md",
		[]*model.Block{model.NewBlock("intro", "Welcome"), model.NewBlock("more", "Read on"), model.NewBlock("last", "Goodbye")}))
	require.NoError(t, bare.(platstore.StreamBranchStore).CreateStream(ctx, &platstore.Stream{
		ProjectID: proj.ID, Name: "winter", Kind: platstore.StreamKindOverlay, Parent: "main",
	}))
	require.NoError(t, bare.(platstore.OverlayStore).CopyItemsFromParent(ctx, proj.ID, "winter", []string{"guide.md"}))
	stored, err := bare.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main"})
	require.NoError(t, err)
	ids := map[string]string{}
	for _, sb := range stored {
		ids[sb.SourceID] = sb.Block.ID
	}
	require.Len(t, ids, 3)

	touch := func(*venue.StoredBlock) error { return nil }
	for _, stream := range []string{"main", "winter"} {
		_, err := cs.UpdateBlock(ctx, proj.ID, stream, ids["intro"], touch)
		require.NoError(t, err)
	}
	require.NoError(t, cs.DeleteBlock(ctx, proj.ID, "main", ids["last"]))
	record := func(typ platev.EventType, about, block string, data map[string]string) {
		t.Helper()
		ev := platev.Event{Type: typ, Source: "test", WorkspaceID: "test-ws", ProjectID: proj.ID, Actor: about, Data: data}
		if block != "" {
			ev.ResourceType, ev.ResourceID = "block", block
		}
		srv.EventBus.Publish(ev)
	}
	record(platev.EventReviewDecided, "decision", ids["more"], map[string]string{"locale": "nb", "stream": "main"})
	record(platev.EventSourceApprovalAccepted, "original", "", map[string]string{"locale": "en", "block_id": ids["more"], "item": "guide.md", "stream": "main"})
	record(platev.EventBlockUpdated, "language no longer written", "", map[string]string{"locale": "fr", "block_id": ids["more"], "stream": "main"})
	record(platev.EventBlockUpdated, "on a stream nobody recorded", "", map[string]string{"block_id": ids["more"]})
	record(platev.EventBlockUpdated, "several", "", map[string]string{"block_ids": ids["intro"] + "," + ids["more"], "item_name": "guide.md", "stream": "main"})
	record(platev.EventContentChanged, "one document", "", map[string]string{"items": "guide.md", "stream": "winter"})
	record(platev.EventContentChanged, "two documents", "", map[string]string{"items": "guide.md,old.md", "stream": "main"})
	record(platev.EventItemCreated, "document of one stream", "", map[string]string{"item_name": "old.md"})
	record(platev.EventItemCreated, "document", "", map[string]string{"item_name": "old.md", "stream": "main"})
	record(platev.EventItemCreated, "gone document", "", map[string]string{"item_name": "never.md", "stream": "main"})
	record(platev.EventMemberAdded, "member", "", map[string]string{"role": "member"})
	drainContext(t, srv)

	status, body := rawRequest(t, http.MethodGet, base+"/api/v1/test/audit-log?limit=100&project="+url.QueryEscape(proj.ID), token, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	var rows []auditRow
	require.NoError(t, json.Unmarshal(body, &rows))
	got := map[string]*auditPlace{}
	for _, r := range rows {
		var data map[string]string
		require.NoError(t, json.Unmarshal([]byte(r.Data), &data))
		key := r.Actor
		if r.Source == "store" {
			key = r.EventType + " " + data["stream"]
		}
		got[key] = r.At
	}
	guide := func(stream, block, edition string) *auditPlace {
		return &auditPlace{Stream: stream, Doc: "guide.md", Block: block, Edition: edition}
	}
	assert.Equal(t, map[string]*auditPlace{
		"project.created ":            nil,
		"block.updated main":          guide("main", "intro", ""),
		"block.updated winter":        guide("winter", "intro", ""),
		"block.deleted main":          nil,
		"decision":                    guide("main", "more", "nb"),
		"original":                    guide("main", "more", ""),
		"language no longer written":  guide("main", "more", ""),
		"on a stream nobody recorded": nil,
		"several":                     guide("main", "", ""),
		"document":                    {Stream: "main", Doc: "old.md"},
		"gone document":               nil,
		"one document":                guide("winter", "", ""),
		"two documents":               nil,
		"document of one stream":      {Stream: "main", Doc: "old.md"},
		"member":                      nil,
	}, got)
}
