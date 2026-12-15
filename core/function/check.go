package function

import (
	"context"
	"io"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/function/protocol"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/plugin/protoconvert"
	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// CheckCall names a check function and the blocks it runs over.
type CheckCall struct {
	// Function is the name the function is declared under. The host stamps
	// it on every finding as the checker that raised it.
	Function string
	// Config holds the settings the declaration passes to the function.
	Config map[string]string
	// SourceLocale and TargetLocale say which side is under check; an empty
	// TargetLocale checks the source.
	SourceLocale string
	TargetLocale string
	// Blocks streams the blocks to check. PartsSource adapts parts.
	Blocks protocol.BlockSource
	// Inputs names blobs the function may read, held in Blobs.
	Inputs map[string]*functionv1.Blob
	Blobs  protocol.BlobStore
	// OnFinding receives each finding as the function emits it. When nil,
	// Check collects the findings and returns them. Either way the session
	// caps the findings of one invocation (protocol.Limits.MaxFindings and
	// MaxFindingBytes), so what a function emits cannot outgrow the host.
	OnFinding func(BlockFinding) error
}

// BlockFinding is a finding with the block it applies to.
type BlockFinding struct {
	BlockID string
	// Locale is the side the position refers to: empty for the source.
	Locale  string
	Finding check.Finding
}

// Check runs a check function over a stream of blocks. Findings arrive as the
// function emits them; a finding on a block not yet delivered is an ABI
// violation and ends the run. When the function fails part way, findings
// already passed to OnFinding stand and the error says why the rest are
// missing.
func (m *Module) Check(ctx context.Context, c CheckCall) ([]BlockFinding, *Invocation, error) {
	var collected []BlockFinding
	sink := c.OnFinding
	if sink == nil {
		sink = func(f BlockFinding) error {
			collected = append(collected, f)
			return nil
		}
	}
	inv, err := m.Invoke(ctx, protocol.Config{
		Request: &functionv1.InvokeRequest{
			AbiVersion: functionv1.AbiVersion_ABI_VERSION_1,
			Function:   c.Function,
			Config:     c.Config,
			Inputs:     c.Inputs,
			Kind: &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{
				SourceLocale: c.SourceLocale,
				TargetLocale: c.TargetLocale,
			}},
		},
		Blocks: c.Blocks,
		Blobs:  c.Blobs,
		OnFindings: func(found []*functionv1.Finding) error {
			for _, f := range found {
				if err := sink(BlockFinding{
					BlockID: f.GetBlockId(),
					Locale:  f.GetLocale(),
					Finding: toCheckFinding(c.Function, f),
				}); err != nil {
					return err
				}
			}
			return nil
		},
	})
	return collected, inv, err
}

// toCheckFinding converts a wire finding. A finding with no position applies
// to the whole block.
func toCheckFinding(function string, f *functionv1.Finding) check.Finding {
	pos := model.Anchor{Kind: model.AnchorBlock}
	if f.GetPosition() != nil {
		pos = protoconvert.ProtoToAnchor(f.GetPosition())
	}
	return check.Finding{
		Category:     f.GetCategory(),
		Fails:        f.GetFails(),
		Message:      f.GetMessage(),
		Suggestion:   f.GetSuggestion(),
		Position:     pos,
		OriginalText: f.GetOriginalText(),
		Check:        function,
		Metadata:     f.GetMetadata(),
	}
}

// PartsSource streams the blocks among parts, converting each to its wire
// form only when the function asks for it. Parts that hold no block are
// skipped.
func PartsSource(parts []*model.Part) protocol.BlockSource { return &partsSource{parts: parts} }

type partsSource struct {
	parts []*model.Part
	next  int
}

func (s *partsSource) Next(context.Context) (*contentv1.ContentBlock, error) {
	for s.next < len(s.parts) {
		p := s.parts[s.next]
		s.next++
		if _, ok := p.Resource.(*model.Block); ok {
			return protoconvert.PartToContentBlock(p), nil
		}
	}
	return nil, io.EOF
}
