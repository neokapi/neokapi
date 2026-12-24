package mcp

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// termsInView is the workspace's terms store as the caller may read it: the
// concepts that apply in the project a call is about, or for an empty
// projectID, every concept but those limited to projects the caller may not
// view.
func (s *MCPServer) termsInView(ctx context.Context, workspaceID, projectID string) (terms.Store, error) {
	tb, err := s.tbResolver.GetTB(workspaceID)
	if err != nil {
		return nil, fmt.Errorf("open terms store: %w", err)
	}
	if projectID != "" {
		return termscope.StoreView(tb, projectID), nil
	}
	view, err := s.inView(ctx, workspaceID)
	if err != nil || view.All {
		return tb, err
	}
	return termscope.VisibleStoreView(tb, view.has), nil
}

// workspaceWordRules returns the word rules the workspace's terms store imposes
// on content written in loc, or in every language when loc is empty, read
// through termsInView. A server with no terms resolver has none.
func (s *MCPServer) workspaceWordRules(ctx context.Context, workspaceID, projectID string, loc model.LocaleID) ([]coreprofile.TermRule, error) {
	if s.tbResolver == nil || workspaceID == "" {
		return nil, nil
	}
	tb, err := s.termsInView(ctx, workspaceID, projectID)
	if err != nil {
		return nil, err
	}
	rules, err := voicescope.WordRules(ctx, tb, loc)
	if err != nil {
		return nil, fmt.Errorf("read word rules: %w", err)
	}
	return rules, nil
}

// wordRuleSets is every word rule text written under profile answers to: the
// workspace terms store's (workspaceWordRules), then any the profile's voice
// file carries.
func (s *MCPServer) wordRuleSets(ctx context.Context, profile *coreprofile.VoiceProfile, projectID string, loc model.LocaleID) ([]coreprofile.TermRuleSet, error) {
	rules, err := s.workspaceWordRules(ctx, profile.Scope, projectID, loc)
	if err != nil {
		return nil, err
	}
	return append(voicescope.WordRuleSets(rules), coreprofile.CarriedRuleSets(profile)...), nil
}

// voiceFindings is what the deterministic gate raises on text under profile:
// the word rules wordRuleSets gathers, then the profile's patterns. A tool
// call carries text and no runs, so the word rules are matched as plain text
// (coreprofile.MatchTermRulesInText) and each finding is anchored to one text
// run over the text.
func (s *MCPServer) voiceFindings(ctx context.Context, profile *coreprofile.VoiceProfile, projectID string, loc model.LocaleID, text string) ([]coreprofile.VoiceFinding, error) {
	sets, err := s.wordRuleSets(ctx, profile, projectID, loc)
	if err != nil {
		return nil, err
	}
	runs := []model.Run{{Text: &model.TextRun{Text: text}}}
	findings := coreprofile.HitsToFindings(coreprofile.MatchTermRulesInText(sets, text), text, runs)
	return append(findings, coreprofile.PatternFindings(profile, text, runs)...), nil
}
