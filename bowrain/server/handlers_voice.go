package server

import (
	"context"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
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
	// approve-passing count as compliant, so it round-trips through every write
	// surface: create, update, and the `kapi push` upsert.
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

// VoiceProfileUpsertResponse reports what HandleUpsertVoiceProfile did.
// Action is "created", "updated", or "unchanged"; Profile is the stored
// workspace profile after the action.
type VoiceProfileUpsertResponse struct {
	Action  string                `json:"action"`
	Profile *VoiceProfileResponse `json:"profile"`
	// Suggestion names the operation that records a write the review gate
	// refused (Action "suggested").
	Suggestion string `json:"suggestion,omitempty"`
}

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

// HandleUpsertVoiceProfile creates or updates the workspace voice profile
// matching the request by name: the idempotent endpoint behind `kapi push`.
// The linkage key is the profile name within the workspace (the store already
// enforces UNIQUE(workspace_id, name)), matched case-insensitively:
//
//   - no workspace profile with that name → create it (version 1);
//   - a match whose authored content equals the pushed content → no-op;
//   - a match that differs → apply the pushed content through the store's
//     UpdateProfile, which archives the current state as an immutable
//     ProfileVersion before bumping the version. Server-side edits are never
//     lost, only superseded by a new, revertible version.
func (s *Server) HandleUpsertVoiceProfile(c *echo.Context) error {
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

	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)

	result, err := s.upsertVoiceProfile(ctx, wsID, requestActorOf(c), req, "superseded by kapi push", "written through the voice profile upsert")
	if err != nil {
		return s.refuseVoiceWrite(c, err)
	}
	switch result.Action {
	case voiceUpsertSuggested:
		return c.JSON(http.StatusAccepted, VoiceProfileUpsertResponse{Action: result.Action, Suggestion: result.Op})
	case voiceUpsertCreated:
		return c.JSON(http.StatusCreated, VoiceProfileUpsertResponse{Action: result.Action, Profile: result.Response})
	case voiceUpsertUpdated:
		s.emitAudit(c, auditEvent{
			Type:         platev.EventVoiceProfileUpdated,
			ResourceType: "voice_profile",
			ResourceID:   result.Profile.ID,
			Data:         voiceProfileData(c, result.Profile.ID, map[string]string{"name": result.Profile.Name, "via": "push"}),
			Before:       map[string]string{"version": strconv.Itoa(result.BeforeVersion)},
			After:        map[string]string{"version": strconv.Itoa(result.Profile.Version)},
		})
	}
	return c.JSON(http.StatusOK, VoiceProfileUpsertResponse{Action: result.Action, Profile: result.Response})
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
// which of the three actions produced it, and the version an update superseded
// (zero unless Action is "updated").
type voiceProfileUpsert struct {
	Profile       *coreprofile.VoiceProfile
	Response      *VoiceProfileResponse
	Action        string
	BeforeVersion int
	// Op is the operation that records a suggested write.
	Op string
}

// upsertVoiceProfile creates or updates the workspace profile matching req by
// name, case-insensitively, and reports which it did. An update archives the
// current state as an immutable version under versionNote before bumping;
// identical content is a no-op. A create or an update is recorded on the
// ledger as userID's, with note (writeVoiceProfile).
//
// The caller emits any audit event: the same upsert is reached from the
// upsert endpoint and from a context-scan approval, and those are not the
// same act.
func (s *Server) upsertVoiceProfile(ctx context.Context, wsID string, actor requestActor, req VoiceProfileRequest, versionNote, note string) (voiceProfileUpsert, error) {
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
			return voiceProfileUpsert{Action: voiceUpsertSuggested, Op: res.Op}, nil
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

	beforeVersion := existing.Version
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
	existing.VersionNote = versionNote
	existing.UpdatedAt = time.Now().UTC()

	// UpdateProfile archives the current state as an immutable ProfileVersion
	// and bumps existing.Version, so the incoming change lands as a new version.
	res, err := s.writeVoiceProfile(ctx, wsID, memberVoiceUpdate(actor, &before, existing, req.BaseRevision, note))
	if err != nil {
		return voiceProfileUpsert{}, voiceStale(err, existing.ID)
	}
	if res.Suggested {
		return voiceProfileUpsert{Action: voiceUpsertSuggested, Op: res.Op}, nil
	}
	resp, err := s.withVoiceRevision(ctx, res.Profile)
	if err != nil {
		return voiceProfileUpsert{}, err
	}
	return voiceProfileUpsert{Profile: res.Profile, Response: resp, Action: voiceUpsertUpdated, BeforeVersion: beforeVersion}, nil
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

	profile, err := s.requestVoice(c).GetProfile(c.Request().Context(), c.Param("id"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}
	if !profileInRequestWorkspace(c, profile) {
		return apiErr(c, http.StatusNotFound, "voice profile not found")
	}
	resp, err := s.withVoiceRevision(c.Request().Context(), profile)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

// HandleUpdateVoiceProfile updates an existing voice profile.
func (s *Server) HandleUpdateVoiceProfile(c *echo.Context) error {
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
	if !validMinScore(req.MinScore) {
		return apiErr(c, http.StatusBadRequest, errMinScoreRange)
	}
	ctx := c.Request().Context()
	profile, err := s.requestVoice(c).GetProfile(ctx, c.Param("id"))
	if err != nil {
		return s.refuseMovedOrGone(c, c.Param("id"))
	}
	if !profileInRequestWorkspace(c, profile) {
		return apiErr(c, http.StatusNotFound, "voice profile not found")
	}
	// Asked only of a profile the caller can see, so the answer says nothing
	// about a profile in another workspace.
	if req.BaseRevision == "" {
		return refuseUnversioned(c, "voice profiles")
	}
	beforeVersion := strconv.Itoa(profile.Version)
	before := *profile

	profile.Name = req.Name
	profile.Description = req.Description
	profile.Tone = req.Tone
	profile.Style = req.Style
	profile.Examples = req.Examples
	profile.Locales = req.Locales
	profile.Channels = req.Channels
	profile.Personas = req.Personas
	profile.MinScore = req.MinScore
	profile.UpdatedAt = time.Now().UTC()

	res, err := s.writeVoiceProfile(ctx, profile.Scope, memberVoiceUpdate(requestActorOf(c), &before, profile, req.BaseRevision, "edited in Bowrain"))
	if err != nil {
		return s.refuseVoiceWrite(c, voiceStale(err, profile.ID))
	}
	if res.Suggested {
		return voiceSuggested(c, res)
	}
	profile = res.Profile
	s.emitAudit(c, auditEvent{
		Type:         platev.EventVoiceProfileUpdated,
		ResourceType: "voice_profile",
		ResourceID:   profile.ID,
		Data:         voiceProfileData(c, profile.ID, map[string]string{"name": profile.Name}),
		Before:       map[string]string{"version": beforeVersion},
		After:        map[string]string{"version": strconv.Itoa(profile.Version)},
	})
	resp, err := s.withVoiceRevision(ctx, profile)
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
		return apiErr(c, http.StatusNotFound, "voice profile not found")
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

	ctx := c.Request().Context()
	profile, err := s.requestVoice(c).GetProfile(ctx, c.Param("id"))
	if err != nil {
		return apiErr(c, http.StatusNotFound, err.Error())
	}
	if !profileInRequestWorkspace(c, profile) {
		return apiErr(c, http.StatusNotFound, "voice profile not found")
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

// HandleGetVoiceScores returns voice compliance scores for a project.
func (s *Server) HandleGetVoiceScores(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	projectID := c.Param("id")
	scores, err := s.VoiceStore.GetScores(c.Request().Context(), projectID, "")
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, scores)
}

// HandleGetVoiceScoresByLocale returns voice compliance scores filtered by locale.
func (s *Server) HandleGetVoiceScoresByLocale(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	projectID := c.Param("id")
	locale := model.LocaleID(c.Param("locale"))
	scores, err := s.VoiceStore.GetScores(c.Request().Context(), projectID, locale)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, scores)
}

// HandleGetVoiceTrends returns voice compliance score trends for a project.
func (s *Server) HandleGetVoiceTrends(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}

	projectID := c.Param("id")
	days := 30
	if d := c.QueryParam("days"); d != "" {
		if parsed, err := strconv.Atoi(d); err == nil && parsed > 0 {
			days = parsed
		}
	}

	trends, err := s.VoiceStore.GetScoreTrends(c.Request().Context(), projectID, days)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, trends)
}
