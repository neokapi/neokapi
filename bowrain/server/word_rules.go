package server

import (
	"context"
	"errors"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// workspaceWordRules returns the word rules the workspace's terms store imposes
// on content written in loc, or in every language when loc is empty. With a
// project id, only the concepts that apply in that project impose rules; an
// empty one reads every concept. A server with no terms store has none.
func (s *Server) workspaceWordRules(ctx context.Context, wsSlug, projectID string, loc model.LocaleID) ([]coreprofile.TermRule, error) {
	if s.wsStores == nil || wsSlug == "" {
		return nil, nil
	}
	tb, err := s.wsStores.getProjectTerms(ctx, wsSlug, projectID)
	if errors.Is(err, errNoPgDB) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return voicescope.WordRules(ctx, tb, loc)
}

// wordRulesInView is workspaceWordRules for a request that names no project:
// the rules of the concepts the caller may read (termsInView). It answers a
// read that failed itself.
func (s *Server) wordRulesInView(c *echo.Context, loc model.LocaleID) ([]coreprofile.TermRule, error) {
	if s.wsStores == nil || c.Param("ws") == "" {
		return nil, nil
	}
	ctx := c.Request().Context()
	held, err := s.wsStores.getTerms(ctx, c.Param("ws"))
	if errors.Is(err, errNoPgDB) {
		return nil, nil
	}
	if err != nil {
		return nil, serverErr(c, err)
	}
	tb, err := s.readableTerms(c, held)
	if err != nil {
		return nil, err
	}
	rules, err := voicescope.WordRules(ctx, tb, loc)
	if err != nil {
		return nil, serverErr(c, err)
	}
	return rules, nil
}

// voiceGateFindings is what the deterministic voice gate raises on text under
// profile: the word rules given and any the profile's file carries, then
// the profile's patterns. A request carries text and no runs, so the word
// rules are matched as plain text (coreprofile.MatchTermRulesInText) and each
// finding is anchored to one text run over the text.
func voiceGateFindings(rules []coreprofile.TermRule, profile *coreprofile.VoiceProfile, text string) []coreprofile.VoiceFinding {
	sets := append(voicescope.WordRuleSets(rules), coreprofile.CarriedRuleSets(profile)...)
	runs := []model.Run{{Text: &model.TextRun{Text: text}}}
	findings := coreprofile.HitsToFindings(coreprofile.MatchTermRulesInText(sets, text), text, runs)
	return append(findings, coreprofile.PatternFindings(profile, text, runs)...)
}
