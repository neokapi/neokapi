package service

import (
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/registry"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// allowDoubleTool lets the flows of one service use a tool that exists only in
// a test.
func (s *FlowService) allowDoubleTool(name registry.ToolID) {
	s.tools = maps.Clone(s.tools)
	s.tools[name] = toolLimits{}
}

// allowDoubleProvider lets a step of one service choose a provider that exists
// only in a test.
func (s *FlowService) allowDoubleProvider(name aiprovider.ProviderID) {
	s.stepProviders = append(slices.Clone(s.stepProviders), name)
}
