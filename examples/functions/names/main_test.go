//go:build !wasip1

package main

import (
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/core/function/protocol"
	"github.com/neokapi/neokapi/core/function/sdk"
	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func text(s string) *contentv1.RunMessage {
	return &contentv1.RunMessage{Kind: &contentv1.RunMessage_Text{Text: &contentv1.TextRunMessage{Text: s}}}
}

func block(id string, runs ...*contentv1.RunMessage) *contentv1.ContentBlock {
	return &contentv1.ContentBlock{Id: id, Source: []*contentv1.SegmentMessage{{Runs: runs}}}
}

func TestCheckThroughStub(t *testing.T) {
	ph := &contentv1.RunMessage{Kind: &contentv1.RunMessage_Ph{Ph: &contentv1.PlaceholderRunMessage{Id: "1", Data: "{NeoKapi}"}}}
	plural := &contentv1.RunMessage{Kind: &contentv1.RunMessage_Plural{Plural: &contentv1.PluralRunMessage{
		Pivot: "n",
		Forms: map[string]*contentv1.RunList{
			"one":   {Runs: []*contentv1.RunMessage{text("one Okapi-Bridge plugin")}},
			"other": {Runs: []*contentv1.RunMessage{text("# okapi-bridge plugins")}},
		},
	}}}
	blocks := []*contentv1.ContentBlock{
		block("b1", text("Install NeoKapi, then "), ph, text("run neokapi.")),
		block("b2", text("neokapi-desktop and Neokapi_x are other words.")),
		block("b3", plural),
	}

	res, err := sdk.Stub{Config: map[string]string{"names": "neokapi, okapi-bridge"}}.Check("en", "", blocks)
	require.NoError(t, err)
	require.Len(t, res.Findings, 2)

	f := res.Findings[0]
	assert.Equal(t, "b1", f.GetBlockId())
	assert.Equal(t, "NeoKapi", f.GetOriginalText())
	assert.True(t, f.GetFails())
	assert.Equal(t, "range", f.GetPosition().GetKind())
	assert.EqualValues(t, 0, f.GetPosition().GetStart().GetRun())
	assert.EqualValues(t, 8, f.GetPosition().GetStart().GetOffset())
	assert.EqualValues(t, 15, f.GetPosition().GetEnd().GetOffset())

	g := res.Findings[1]
	assert.Equal(t, "b3", g.GetBlockId())
	assert.Equal(t, "Okapi-Bridge", g.GetOriginalText())
	path := g.GetPosition().GetPath()
	require.Len(t, path, 2)
	assert.EqualValues(t, 0, path[0].GetIndex())
	assert.Equal(t, "one", path[1].GetPluralForm())

	assert.Contains(t, res.Log, "INFO checked 3 blocks for 2 names")
}

func TestCheckAcrossBatches(t *testing.T) {
	var blocks []*contentv1.ContentBlock
	for i := range 25 {
		blocks = append(blocks, block(fmt.Sprintf("b%d", i), text("NeoKapi")))
	}
	res, err := sdk.Stub{Limits: protocol.Limits{BatchBlocks: 4}}.Check("en", "", blocks)
	require.NoError(t, err)
	assert.Len(t, res.Findings, 25)
	assert.Equal(t, 7, res.Batches, "25 blocks in batches of 4")
}

func TestCheckTarget(t *testing.T) {
	b := block("b1", text("neokapi"))
	b.Targets = []*contentv1.TargetEntry{{Locale: "nb", Segments: []*contentv1.SegmentMessage{{Runs: []*contentv1.RunMessage{text("Bruk NEOKAPI")}}}}}
	res, err := sdk.Stub{}.Check("en", "nb", []*contentv1.ContentBlock{b})
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	assert.Equal(t, "nb", res.Findings[0].GetLocale())
	assert.Equal(t, "NEOKAPI", res.Findings[0].GetOriginalText())
}

func TestCheckRejectsEmptyNames(t *testing.T) {
	_, err := sdk.Stub{Config: map[string]string{"names": " , "}}.Check("en", "", nil)
	require.ErrorContains(t, err, "lists no names")
}
