package refcache_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
)

func cacheOf(storeID string, at time.Time, streams map[string]ref.Ref) *refcache.Cache {
	return &refcache.Cache{ServerURL: "https://example.test", ProjectID: "p1", StoreID: storeID, ObservedAt: at, Streams: streams}
}

func TestMerge_APositionFollowsItsRule(t *testing.T) {
	tests := []struct {
		name             string
		read, held, file int64
		want             int64
	}{
		{name: "not moved by the holder: the file's later position", read: 10, held: 10, file: 42, want: 42},
		{name: "not moved by the holder: the file's restart", read: 42, held: 42, file: 7, want: 7},
		{name: "moved on by the holder, past the file", read: 10, held: 50, file: 42, want: 50},
		{name: "moved on by the holder, behind the file", read: 10, held: 30, file: 42, want: 42},
		{name: "started again by the holder", read: 42, held: 7, file: 42, want: 7},
		{name: "started again by the holder, from the beginning", read: 42, held: 0, file: 60, want: 0},
		{name: "nobody moved it", read: 42, held: 42, file: 42, want: 42},
		{name: "moved on by the holder after another holder started it again", read: 100, held: 120, file: 50, want: 50},
		{name: "moved on by the holder after the file was removed", read: 100, held: 120, file: 0, want: 0},
		{name: "started again by both: the holder's own", read: 100, held: 7, file: 50, want: 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := refcache.Merge(
				cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Content: tt.read}}),
				cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Content: tt.held}}),
				cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Content: tt.file}}))
			assert.Equal(t, tt.want, got.Ref("main").Content)
		})
	}
}

func TestMerge_AnIdentityIsTheHoldersOnlyWhenItChangedIt(t *testing.T) {
	read := cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Context: "c0", Terms: "t0", Decisions: "d0"}})
	held := cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Context: "c0", Terms: "t-held", Decisions: ""}})
	file := cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Context: "c-file", Terms: "t-file", Decisions: "d-file"}})

	got := refcache.Merge(read, held, file).Ref("main")

	assert.Equal(t, "c-file", got.Context, "not changed by the holder: the file's")
	assert.Equal(t, "t-held", got.Terms, "changed by the holder: the holder's")
	assert.Empty(t, got.Decisions, "an identity the holder cleared stays cleared")
}

func TestMerge_TheOtherFields(t *testing.T) {
	early := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)

	got := refcache.Merge(cacheOf("s0", early, nil), cacheOf("s0", early, nil), cacheOf("s1", late, nil))
	assert.Equal(t, "s1", got.StoreID, "a store id the holder did not bind is the file's")
	assert.True(t, got.ObservedAt.Equal(late), "the later time of contact")

	got = refcache.Merge(cacheOf("s0", early, nil), cacheOf("s2", late, nil), cacheOf("s1", early, nil))
	assert.Equal(t, "s2", got.StoreID, "a store id the holder bound is the holder's")
	assert.True(t, got.ObservedAt.Equal(late))
	assert.Equal(t, "https://example.test", got.ServerURL)
	assert.Equal(t, "p1", got.ProjectID)
}

func TestMerge_EveryStreamOfEitherSideIsKept(t *testing.T) {
	read := cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Content: 1}, "release": {Content: 5}})
	held := cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Content: 9}, "release": {Content: 5}, "mine": {Content: 2}})
	file := cacheOf("", time.Time{}, map[string]ref.Ref{"main": {Content: 4}, "release": {Content: 90}, "theirs": {Content: 3}})

	got := refcache.Merge(read, held, file)

	assert.Equal(t, int64(9), got.Ref("main").Content)
	assert.Equal(t, int64(90), got.Ref("release").Content)
	assert.Equal(t, int64(2), got.Ref("mine").Content)
	assert.Equal(t, int64(3), got.Ref("theirs").Content)
}

func TestMerge_AHolderThatReadNothingAddsWhatItHolds(t *testing.T) {
	held := cacheOf("s1", time.Time{}, map[string]ref.Ref{"main": {Content: 9, Terms: "t1"}})
	got := refcache.Merge(nil, held, nil)
	assert.Equal(t, ref.Ref{Content: 9, Terms: "t1"}, got.Ref("main"))
	assert.Equal(t, "s1", got.StoreID)
}

func TestClone_SharesNothing(t *testing.T) {
	c := cacheOf("s1", time.Time{}, map[string]ref.Ref{"main": {Content: 9}})
	copied := c.Clone()
	c.Consume("main", 20)
	assert.Equal(t, int64(9), copied.Ref("main").Content)
	assert.Nil(t, (*refcache.Cache)(nil).Clone())
}

func TestMerge_ALedgerPositionFollowsItsRule(t *testing.T) {
	tests := []struct {
		name             string
		read, held, file int64
		want             int64
	}{
		{name: "not changed by the holder: the file's", read: 10, held: 10, file: 42, want: 42},
		{name: "moved by the holder", read: 10, held: 50, file: 42, want: 50},
		{name: "first recorded by the holder", read: 0, held: 50, file: 0, want: 50},
		{name: "dropped by the holder", read: 42, held: 0, file: 42, want: 0},
		{name: "dropped by another holder while this one moved it", read: 42, held: 50, file: 0, want: 0},
		{name: "nobody has one", read: 0, held: 0, file: 0, want: 0},
	}
	positions := func(p int64) map[string]int64 {
		if p == 0 {
			return nil
		}
		return map[string]int64{"main": p}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			read, held, file := cacheOf("", time.Time{}, nil), cacheOf("", time.Time{}, nil), cacheOf("", time.Time{}, nil)
			read.DecisionPositions, held.DecisionPositions, file.DecisionPositions = positions(tt.read), positions(tt.held), positions(tt.file)
			assert.Equal(t, tt.want, refcache.Merge(read, held, file).DecisionPosition("main"))
		})
	}
}

func TestCache_ALedgerPositionGoesWithTheContentPosition(t *testing.T) {
	c := cacheOf("store-a", time.Time{}, map[string]ref.Ref{"main": {Content: 10}})
	c.ConsumeDecisions("main", 100)
	c.ConsumeDecisions("other", 200)

	c.Reset("main")
	assert.Zero(t, c.DecisionPosition("main"), "a forced pull reads the whole ledger again")
	assert.Equal(t, int64(200), c.DecisionPosition("other"))

	c.BindStore("store-b")
	assert.Zero(t, c.DecisionPosition("other"), "a new store reads the whole ledger again")

	c.ConsumeDecisions("main", 300)
	c.ConsumeDecisions("main", 0)
	assert.Zero(t, c.DecisionPosition("main"), "a position of 0 drops the record")
}
