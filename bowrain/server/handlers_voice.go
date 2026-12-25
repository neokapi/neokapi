package server

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/profile/packs"
)

// VoiceProfileRequest is the request body for creating/updating a voice profile.
type VoiceProfileRequest struct {
	Name        string                                        `json:"name"`
	Description string                                        `json:"description,omitempty"`
	Tone        coreprofile.ToneProfile                       `json:"tone"`
	Style       coreprofile.StyleRules                        `json:"style"`
	Examples    []coreprofile.VoiceExample                    `json:"examples"`
	Locales     map[model.LocaleID]coreprofile.LocaleOverride `json:"locales,omitempty"`
	Channels    map[string]coreprofile.ChannelOverride        `json:"channels,omitempty"`
	Personas    map[string]coreprofile.PersonaOverride        `json:"personas,omitempty"`
	// MinScore is the profile's own compliance bar (0–100); 0 means the default
	// (coreprofile.DefaultMinScore). It is authored content, not server-managed
	// metadata: the bar decides which blocks the ship gate and bulk
	// approve-passing count as compliant.
	MinScore int `json:"min_score,omitempty"`
	// BaseRevision is the revision of the profile an update was based on: the
	// one the writer read. A create names none; an update of an existing
	// profile without one is refused.
	BaseRevision string `json:"base_revision,omitempty"`
}

// validMinScore reports whether a requested compliance bar is in range. 0 is
// valid and means "use the default"; the accepted band mirrors
// coreprofile.ValidateProfile's min_score rule.
func validMinScore(minScore int) bool {
	return minScore >= 0 && minScore <= 100
}

// errMinScoreRange is the 400 a bar outside 0–100 earns, worded the way
// coreprofile.ValidateProfile words it.
const errMinScoreRange = "min_score must be between 0 and 100"

// VoiceSuggestedResponse answers a voice profile write the review gate
// refused: it is recorded in the projects' logs as a suggestion, and a member
// who manages voice keeps or drops it.
type VoiceSuggestedResponse struct {
	Suggestion string `json:"suggestion"`
}

// voiceSuggested answers a write that stands as a suggestion.
func voiceSuggested(c *echo.Context, res voicewrite.Result) error {
	return c.JSON(http.StatusAccepted, VoiceSuggestedResponse{Suggestion: res.Op})
}

// VoiceCheckRequest is the request body for checking text against a voice profile.
type VoiceCheckRequest struct {
	Text   string `json:"text"`
	Locale string `json:"locale,omitempty"`
}

// VoiceCheckResponse is the response for a voice check.
type VoiceCheckResponse struct {
	Score    coreprofile.ComplianceScore `json:"score"`
	Findings []coreprofile.VoiceFinding  `json:"findings"`
}

// StarterPackResponse describes an available starter pack template.
type StarterPackResponse struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// CreateFromStarterRequest is the request body for creating a profile from a starter pack.
type CreateFromStarterRequest struct {
	Pack string `json:"pack"`
	Name string `json:"name,omitempty"`
}

// HandleListVoiceProfiles lists all voice profiles in a workspace.
func (s *Server) HandleListVoiceProfiles(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()
	profiles, err := s.VoiceStore.ListProfiles(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	out, err := s.withVoiceRevisions(ctx, profiles...)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

// HandleCreateVoiceProfile creates a new voice profile.
func (s *Server) HandleCreateVoiceProfile(c *echo.Context) error {
	if err := s.requireVoiceWrite(c); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	var req VoiceProfileRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Name == "" {
		return apiErr(c, http.StatusBadRequest, "name is required")
	}
	if !validMinScore(req.MinScore) {
		return apiErr(c, http.StatusBadRequest, errMinScoreRange)
	}

	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	now := time.Now().UTC()

	profile := &coreprofile.VoiceProfile{
		Name:        req.Name,
		Description: req.Description,
		Tone:        req.Tone,
		Style:       req.Style,
		Examples:    req.Examples,
		Locales:     req.Locales,
		Channels:    req.Channels,
		Personas:    req.Personas,
		MinScore:    req.MinScore,
		Scope:       wsID,
		Version:     1,
		CreatedAt:   now,
		UpdatedAt:   now,
		CreatedBy:   userID,
	}

	res, err := s.writeVoiceProfile(c.Request().Context(), wsID, memberVoiceWrite(requestActorOf(c), nil, profile, "created in Bowrain"))
	if err != nil {
		return s.refuseVoiceWrite(c, err)
	}
	if res.Suggested {
		return voiceSuggested(c, res)
	}
	resp, err := s.withVoiceRevision(c.Request().Context(), res.Profile)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, resp)
}

// The three outcomes of a voice profile upsert.
const (
	voiceUpsertCreated   = "created"
	voiceUpsertUpdated   = "updated"
	voiceUpsertUnchanged = "unchanged"
	// voiceUpsertSuggested is a write the review gate refused: it stands as
	// a suggestion until a person who manages voice keeps or drops it.
	voiceUpsertSuggested = "suggested"
)

// voiceProfileUpsert is the outcome of upsertVoiceProfile: the stored profile,
// and which of the three actions produced it.
type voiceProfileUpsert struct {
	Profile  *coreprofile.VoiceProfile
	Response *VoiceProfileResponse
	Action   string
}

// upsertVoiceProfile stores the profile a person approved from a context scan:
// it creates or updates the workspace profile of that name, matched
// case-insensitively, and reports which it did. An update names the revision
// the person saw, and archives what it replaces as an immutable version;
// identical content is a no-op. A create or an update is recorded on the
// ledger as actor's (writeVoiceProfile). The caller emits any audit event.
func (s *Server) upsertVoiceProfile(ctx context.Context, wsID string, actor requestActor, req VoiceProfileRequest) (voiceProfileUpsert, error) {
	const note = "approved from a context scan"
	profiles, err := s.VoiceStore.ListProfiles(ctx, wsID)
	if err != nil {
		return voiceProfileUpsert{}, err
	}
	var existing *coreprofile.VoiceProfile
	for _, p := range profiles {
		if strings.EqualFold(p.Name, req.Name) {
			existing = p
			break
		}
	}

	if existing == nil {
		if req.BaseRevision != "" {
			// The writer read a profile under this name, and it is gone:
			// renamed or removed since. Creating one would bring it back.
			return voiceProfileUpsert{}, errVoiceProfileGone
		}
		now := time.Now().UTC()
		profile := &coreprofile.VoiceProfile{
			Name:        req.Name,
			Description: req.Description,
			Tone:        req.Tone,
			Style:       req.Style,
			Examples:    req.Examples,
			Locales:     req.Locales,
			Channels:    req.Channels,
			Personas:    req.Personas,
			MinScore:    req.MinScore,
			Scope:       wsID,
			Version:     1,
			CreatedAt:   now,
			UpdatedAt:   now,
			CreatedBy:   actor.UserID,
		}
		res, err := s.writeVoiceProfile(ctx, wsID, memberVoiceWrite(actor, nil, profile, note))
		if err != nil {
			return voiceProfileUpsert{}, err
		}
		if res.Suggested {
			return voiceProfileUpsert{Action: voiceUpsertSuggested}, nil
		}
		resp, err := s.withVoiceRevision(ctx, res.Profile)
		if err != nil {
			return voiceProfileUpsert{}, err
		}
		return voiceProfileUpsert{Profile: res.Profile, Response: resp, Action: voiceUpsertCreated}, nil
	}

	incoming := voiceContentOf(voiceProfileContent{
		Name: req.Name, Description: req.Description, Tone: req.Tone, Style: req.Style,
		Examples: req.Examples, Locales: req.Locales,
		Channels: req.Channels, Personas: req.Personas, MinScore: req.MinScore,
	})
	current := voiceContentOf(voiceProfileContent{
		Name: existing.Name, Description: existing.Description, Tone: existing.Tone, Style: existing.Style,
		Examples: existing.Examples, Locales: existing.Locales,
		Channels: existing.Channels, Personas: existing.Personas, MinScore: existing.MinScore,
	})
	if reflect.DeepEqual(incoming, current) {
		resp, err := s.withVoiceRevision(ctx, existing)
		if err != nil {
			return voiceProfileUpsert{}, err
		}
		return voiceProfileUpsert{Profile: existing, Response: resp, Action: voiceUpsertUnchanged}, nil
	}
	if req.BaseRevision == "" {
		return voiceProfileUpsert{}, voicewrite.ErrNoBase
	}

	before := *existing
	existing.Name = req.Name
	existing.Description = req.Description
	existing.Tone = req.Tone
	existing.Style = req.Style
	existing.Examples = req.Examples
	existing.Locales = req.Locales
	existing.Channels = req.Channels
	existing.Personas = req.Personas
	existing.MinScore = req.MinScore
	existing.VersionNote = "superseded by a brand-scan approval"
	existing.UpdatedAt = time.Now().UTC()

	// UpdateProfile archives the current state as an immutable ProfileVersion
	// and bumps existing.Version, so the incoming change lands as a new version.
	res, err := s.writeVoiceProfile(ctx, wsID, memberVoiceUpdate(actor, &before, existing, req.BaseRevision, note))
	if err != nil {
		return voiceProfileUpsert{}, voiceStale(err, existing.ID)
	}
	if res.Suggested {
		return voiceProfileUpsert{Action: voiceUpsertSuggested}, nil
	}
	resp, err := s.withVoiceRevision(ctx, res.Profile)
	if err != nil {
		return voiceProfileUpsert{}, err
	}
	return voiceProfileUpsert{Profile: res.Profile, Response: resp, Action: voiceUpsertUpdated}, nil
}

// voiceProfileContent is the authored surface of a voice profile the push
// upsert compares: exactly the field set VoiceProfileRequest carries.
// Server-managed metadata (ID, workspace, version, autonomy, timestamps) is
// excluded: a push never touches it.
type voiceProfileContent struct {
	Name        string
	Description string
	Tone        coreprofile.ToneProfile
	Style       coreprofile.StyleRules
	Examples    []coreprofile.VoiceExample
	Locales     map[model.LocaleID]coreprofile.LocaleOverride
	Channels    map[string]coreprofile.ChannelOverride
	Personas    map[string]coreprofile.PersonaOverride
	MinScore    int
}

// voiceContentOf normalizes a comparable view: every empty top-level collection
// maps to nil so a YAML-decoded pushed profile (nil slices/maps) compares equal
// to a stored one that round-tripped through the database.
func voiceContentOf(c voiceProfileContent) voiceProfileContent {
	tone, style := c.Tone, c.Style
	examples, locales, channels, personas := c.Examples, c.Locales, c.Channels, c.Personas
	if len(tone.Personality) == 0 {
		tone.Personality = nil
	}
	if len(style.ProhibitedPatterns) == 0 {
		style.ProhibitedPatterns = nil
	}
	if len(style.RequiredPatterns) == 0 {
		style.RequiredPatterns = nil
	}
	if len(examples) == 0 {
		examples = nil
	}
	if len(locales) == 0 {
		locales = nil
	}
	if len(channels) == 0 {
		channels = nil
	}
	if len(personas) == 0 {
		personas = nil
	}
	return voiceProfileContent{
		Name: c.Name, Description: c.Description, Tone: tone, Style: style,
		Examples: examples, Locales: locales, Channels: channels, Personas: personas,
		MinScore: c.MinScore,
	}
}

// profileInRequestWorkspace reports whether the voice profile belongs to the
// workspace the request is scoped to. The handlers read profiles through the
// store of the request's workspace (requestVoice), and this check guards a
// store that keys profiles by id alone, so an owner or admin of workspace A
// never reads, updates or deletes workspace B's profile by addressing it
// through A (/api/v1/<A>/voice-profiles/<id>). Callers respond 404
// (anti-enumeration) on a mismatch, matching the project-level cross-tenant
// guard in ProjectAccessMiddleware. Fails closed when the workspace context is
// missing (wsID empty).
func profileInRequestWorkspace(c *echo.Context, profile *coreprofile.VoiceProfile) bool {
	wsID, _ := c.Get("workspace_id").(string)
	return wsID != "" && profile != nil && profile.Scope == wsID
}

// HandleGetVoiceProfile returns a single voice profile by ID.
func (s *Server) HandleGetVoiceProfile(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	profile, err := s.requestProfile(c, c.Param("id"))
	if err != nil {
		return err
	}
	resp, err := s.withVoiceRevision(c.Request().Context(), profile)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

// HandleDeleteVoiceProfile deletes a voice profile.
func (s *Server) HandleDeleteVoiceProfile(c *echo.Context) error {
	if err := s.requireVoiceWrite(c); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	// Fetch first to assert workspace ownership: DeleteProfile takes a global id,
	// so an unscoped delete would let a caller destroy another tenant's profile.
	ctx := c.Request().Context()
	profile, err := s.requestVoice(c).GetProfile(ctx, c.Param("id"))
	if err != nil {
		return s.refuseMovedOrGone(c, c.Param("id"))
	}
	if !profileInRequestWorkspace(c, profile) {
		return notFound(c, "voice profile not found")
	}
	// Asked only of a profile the caller can see.
	base := c.QueryParam("base_revision")
	if base == "" {
		return refuseUnversioned(c, "voice profiles")
	}
	res, err := s.writeVoiceProfile(ctx, profile.Scope, memberVoiceUpdate(requestActorOf(c), profile, nil, base, "removed in Bowrain"))
	if err != nil {
		return s.refuseVoiceWrite(c, voiceStale(err, profile.ID))
	}
	if res.Suggested {
		return voiceSuggested(c, res)
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleCheckVoice checks text against a voice profile and returns findings and score.
func (s *Server) HandleCheckVoice(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	var req VoiceCheckRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Text == "" {
		return apiErr(c, http.StatusBadRequest, "text is required")
	}

	profile, err := s.requestProfile(c, c.Param("id"))
	if err != nil {
		return err
	}

	// Run the whole deterministic gate: whole-word, Unicode-aware matching of the
	// workspace's word rules (so "use" never matches inside "user") with
	// concept_id propagation, plus the profile's prohibited style patterns,
	// identical to the MCP tool. A single text run anchors each finding's
	// position to the checked text.
	//
	// The request carries a whole text rather than one block of one, so the
	// document-scope rules apply too (profile.DocumentFindings): the required
	// patterns this endpoint's own profile card counts as rules.
	rules, err := s.wordRulesInView(c, model.LocaleID(req.Locale))
	if err != nil {
		return err
	}
	findings := voiceGateFindings(rules, profile, req.Text)
	findings = append(findings, coreprofile.DocumentFindings(profile, req.Text)...)
	score := coreprofile.CalculateScore(findings)
	score.ProfileID = profile.ID

	return c.JSON(http.StatusOK, VoiceCheckResponse{
		Score:    score,
		Findings: findings,
	})
}

// HandleListStarterPacks lists available starter pack templates.
func (s *Server) HandleListStarterPacks(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	names, err := packs.List()
	if err != nil {
		return serverErr(c, err)
	}

	result := make([]StarterPackResponse, 0, len(names))
	for _, name := range names {
		p, err := packs.Load(name)
		if err != nil {
			continue
		}
		result = append(result, StarterPackResponse{
			Name:        name,
			Description: p.Description,
		})
	}
	return c.JSON(http.StatusOK, result)
}

// HandleCreateFromStarter creates a voice profile from a starter pack template.
func (s *Server) HandleCreateFromStarter(c *echo.Context) error {
	if err := s.requireVoiceWrite(c); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	var req CreateFromStarterRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Pack == "" {
		return apiErr(c, http.StatusBadRequest, "pack name is required")
	}

	template, err := packs.Load(req.Pack)
	if err != nil {
		return apiErr(c, http.StatusNotFound, "starter pack not found: "+req.Pack)
	}

	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	now := time.Now().UTC()

	// The pack's word rules are terms: they land in the workspace terms store,
	// and the stored profile holds the voice alone.
	if _, err := s.landWordRules(c.Request().Context(), c.Param("ws"), wsID, template.CarriedTerms().Rules); err != nil {
		return s.refuseVoiceWrite(c, err)
	}

	profile := template.VoiceOnly()
	profile.ID = ""
	profile.Scope = wsID
	profile.Version = 1
	profile.CreatedAt = now
	profile.UpdatedAt = now
	profile.CreatedBy = userID
	if req.Name != "" {
		profile.Name = req.Name
	}

	res, err := s.writeVoiceProfile(c.Request().Context(), wsID,
		memberVoiceWrite(requestActorOf(c), nil, profile, "created from the "+req.Pack+" starter pack"))
	if err != nil {
		return s.refuseVoiceWrite(c, err)
	}
	if res.Suggested {
		return voiceSuggested(c, res)
	}
	resp, err := s.withVoiceRevision(c.Request().Context(), res.Profile)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, resp)
}
