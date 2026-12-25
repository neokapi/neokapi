package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// TestContextMessageCarriesEveryField: the pull's response carries the whole
// context report, so a field added to the report reaches kapi.
func TestContextMessageCarriesEveryField(t *testing.T) {
	assert.Nil(t, contextMessage(nil))
	in := &venueconn.ContextExchange{
		Read: 1, Sent: 2, Skipped: "skipped", NotRead: "not read", SendError: "send error", RulesFilesError: "files error",
		Conflicts:    []venueconn.ContextConflict{{Kind: venueconn.ConflictTerm, ID: "c-1", Name: "basket", Removed: venueconn.SideYours}},
		RulesFiles:   []venueconn.RulesFileChange{{Path: ".kapi/rules.md", Action: "updated"}},
		LeftToReview: []string{"boat"}, OutsideRegion: []string{"ship"}, InEffect: []string{"quay"},
		Waiting: []venueconn.WaitingChange{{Kind: venueconn.ConflictTerm, Name: "wharf", Change: venueconn.ChangeRemoved}},
	}
	for i, v := 0, reflect.ValueOf(*in); i < v.NumField(); i++ {
		assert.False(t, v.Field(i).IsZero(), "the test sets %s", v.Type().Field(i).Name)
	}
	got := contextMessage(in)
	assert.EqualValues(t, 1, got.GetRead())
	assert.EqualValues(t, 2, got.GetSent())
	assert.Equal(t, "skipped", got.GetSkipped())
	assert.Equal(t, "not read", got.GetNotRead())
	assert.Equal(t, "send error", got.GetSendError())
	assert.Equal(t, "files error", got.GetRulesFilesError())
	assert.Equal(t, "basket", got.GetConflicts()[0].GetName())
	assert.Equal(t, venueconn.SideYours, got.GetConflicts()[0].GetRemoved())
	assert.Equal(t, ".kapi/rules.md", got.GetRulesFiles()[0].GetPath())
	assert.Equal(t, "updated", got.GetRulesFiles()[0].GetAction())
	assert.Equal(t, []string{"boat"}, got.GetLeftToReview())
	assert.Equal(t, []string{"ship"}, got.GetOutsideRegion())
	assert.Equal(t, []string{"quay"}, got.GetInEffect())
	assert.Equal(t, "term wharf removed", strings.Join([]string{got.GetWaiting()[0].GetKind(), got.GetWaiting()[0].GetName(), got.GetWaiting()[0].GetChange()}, " "))
}
