package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/governing"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	sqlterms "github.com/neokapi/neokapi/terms"
)

// navHistory reconstructs the local project's governing context at an
// instant, for the decision context (the block state and the decision record AD). It reproduces the inputs a decision
// records its fingerprint from (governingFingerprintFor): the point the file
// resolves to, the voice profile bound there and the term rules in force for
// the locale. For the past, each input is read as the log left it at the
// instant. The point is resolved with every profile's window applied then. The
// voice profile is the revision in force then (projector.VoicesAsOf), read from
// the store's archived versions. The terms are the project's terms writes
// folded up to the instant (projector.ConceptsAsOf).
//
// Everything here reads. The stores open on first use and are released with
// the sources.
type navHistory struct {
	a      *App
	cmd    Command
	proj   *project.KapiProject
	root   string
	recipe string

	opened  bool
	err     error
	store   coreprofile.Store
	release func()
	ws      *workspace.Workspace
	key     workspace.ProjectKey
	logged  bool
	source  string
}

func (h *navHistory) open(ctx context.Context) error {
	if h.opened {
		return h.err
	}
	h.opened = true
	h.store, h.release, h.err = h.a.VoiceLookupStore(h.cmd)
	if h.err != nil {
		return h.err
	}
	// The log is the one the project's writer records into: the store's own
	// workspace, under the key the store was opened with.
	w, err := h.a.Projector(ctx, h.root)
	if err != nil {
		h.err = err
		return err
	}
	h.key, h.logged = w.Key(), w.Logged()
	if h.ws, h.err = h.a.Workspace(ctx); h.err != nil {
		return h.err
	}
	h.source = ResolveSourceLocale(h.a.SourceLang, h.proj.Defaults.SourceLanguage)
	return nil
}

func (h *navHistory) close() {
	if h.release != nil {
		h.release()
	}
}

// rel turns a decision's file into the project-relative path a governance
// point names.
func (h *navHistory) rel(document string) string {
	if filepath.IsAbs(document) {
		if r, ok := projectRelPath(h.root, document); ok {
			return r
		}
	}
	return filepath.ToSlash(document)
}

func (h *navHistory) GoverningAt(ctx context.Context, document, variant string, at time.Time) (*contextnav.GoverningInputs, error) {
	if err := h.open(ctx); err != nil {
		return nil, err
	}
	key, err := model.ParseEditionKey(variant)
	if err != nil {
		return nil, fmt.Errorf("read the decision's variant %q: %w", variant, err)
	}
	past := !at.IsZero()
	if !past {
		at = h.a.GovernanceInstant()
	}
	var limits []string
	if past && !h.logged {
		// A store under a read-only workspace records no log to fold.
		past = false
		limits = append(limits, "This project's store keeps no operation log, so its voice profiles and terms are read as they are now.")
	}
	point := h.a.GovernancePointFor("", h.rel(document))
	point.At = at

	rc, err := h.proj.ResolveGovernanceFor(point)
	if err != nil {
		return nil, err
	}
	in := &contextnav.GoverningInputs{
		Point: contextnav.PointKey(rc.Profile, rc.Channel), TermStore: rc.TermStore, Limits: limits,
		// The constraint in force at the point, resolved for the locale, as
		// every producer is handed it.
		Limit: rc.Constraints.For(string(key.Locale)),
	}
	if rc.Fallback != nil {
		in.Fallback = rc.Fallback.String()
	}

	store := h.store
	if past && store != nil {
		voices, verr := projector.VoicesAsOf(ctx, h.ws, h.key, at)
		if verr != nil {
			return nil, fmt.Errorf("fold the voice writes: %w", verr)
		}
		store = voiceAsOf{Store: store, voices: voices}
	}
	voice, src, found, err := h.a.ResolveVoiceProfile(ctx, h.proj, h.root, VoiceResolveOptions{Store: store, Point: point,
		Locale: governing.VoiceLanguage(h.source, string(key.Locale))})
	switch {
	case err != nil && past && errors.Is(err, ErrVoiceProfileNotFound):
		// The bound voice was not in the log at the instant: no voice
		// governed then (governing.VoiceNotHeldThen).
		in.Limits = append(in.Limits, governing.VoiceNotHeldThen(contextnav.VoiceName(rc.Voice)))
	case err != nil:
		return nil, fmt.Errorf("resolve the voice profile: %w", err)
	}
	if found {
		in.Voice, in.VoiceSource = voice, src
	}

	if !past {
		in.Rules, err = h.a.resolveTermRules(h.cmd, h.source, string(key.Locale), point)
		if err != nil {
			return nil, fmt.Errorf("resolve the term rules: %w", err)
		}
		return in, nil
	}
	sel, err := h.a.ResolveTermsStore(h.cmd, point)
	if err != nil {
		return nil, err
	}
	if !sel.InProject() {
		in.Limits = append(in.Limits, "The terms came from a named terms store the operation log does not record, so they are read as they are in that store now.")
		in.Rules, err = h.a.resolveTermRules(h.cmd, h.source, string(key.Locale), point)
		return in, err
	}
	concepts, err := projector.ConceptsAsOf(ctx, h.ws, h.key, at)
	if err != nil {
		return nil, fmt.Errorf("fold the terms writes: %w", err)
	}
	if held := sel.Holding(concepts); len(held) > 0 {
		in.Rules = sqlterms.RulesFromConcepts(held, model.LocaleID(h.source), key.Locale)
	}
	if in.Voice != nil && strings.HasPrefix(in.VoiceSource, "pack:") {
		in.Limits = append(in.Limits, "The voice is a starter pack, which ships with kapi rather than the log, so it is read as it is in this release.")
	}
	in.Limits = append(in.Limits, "kapi.yaml is read as it is now: its history is in version control, not the operation log.")
	return in, nil
}

func (h *navHistory) OperationsSince(ctx context.Context, since time.Time, limit int) ([]contextnav.Operation, int, error) {
	if err := h.open(ctx); err != nil {
		return nil, 0, err
	}
	records, err := h.a.contextLedgerAt(ctx, h.ws, h.key, h.proj).Records(ctx, contextop.Filter{
		Project: h.key, Since: since, Subjects: true,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]contextnav.Operation, 0, min(len(records), limit))
	for _, r := range records[:min(len(records), limit)] {
		out = append(out, contextnav.Operation{
			ID: r.ID, Kind: string(r.Kind), Subject: r.Subject.Describe(),
			Actor: r.Actor.String(), Status: string(r.Status), At: r.At,
		})
	}
	return out, len(records), nil
}

// voiceAsOf reads a voice store as it stood at an instant: each profile at the
// revision in force then, and no profile the store did not hold then. The
// revision is the profile's current one less the revisions the log recorded
// for it since (projector.VoicesAsOf), and the store keeps each replaced
// revision as an archived version. A profile the log records nothing about was
// written outside it and is read as it is.
type voiceAsOf struct {
	coreprofile.Store
	voices map[string]projector.VoiceAt
}

// errNotYet is a profile the store did not hold at the instant.
var errNotYet = fmt.Errorf("%w at the instant", coreprofile.ErrProfileNotFound)

func (v voiceAsOf) GetProfile(ctx context.Context, id string) (*coreprofile.VoiceProfile, error) {
	p, err := v.Store.GetProfile(ctx, id)
	if err != nil {
		return nil, err
	}
	return v.asOf(ctx, p)
}

func (v voiceAsOf) ListProfiles(ctx context.Context, scope string) ([]*coreprofile.VoiceProfile, error) {
	all, err := v.Store.ListProfiles(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]*coreprofile.VoiceProfile, 0, len(all))
	for _, p := range all {
		then, err := v.asOf(ctx, p)
		if errors.Is(err, errNotYet) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, then)
	}
	return out, nil
}

func (v voiceAsOf) asOf(ctx context.Context, p *coreprofile.VoiceProfile) (*coreprofile.VoiceProfile, error) {
	st, logged := v.voices[p.ID]
	switch {
	case !logged:
		return p, nil
	case !st.Held:
		return nil, errNotYet
	case st.Later == 0:
		return p, nil
	}
	ver, err := v.Store.GetProfileVersion(ctx, p.ID, p.Version-st.Later)
	if err != nil {
		return nil, fmt.Errorf("voice profile %s revision %d: %w", p.ID, p.Version-st.Later, err)
	}
	snap := ver.Snapshot
	return &snap, nil
}

// ConceptOperations lists the context operations on a concept's term rules,
// the newest first (contextnav.ConceptDecisionReader).
func (h *navHistory) ConceptOperations(ctx context.Context, conceptID string, limit int) ([]contextnav.Operation, int, error) {
	if err := h.open(ctx); err != nil {
		return nil, 0, err
	}
	// The project's context operations, read from the log `kapi context log`
	// reads.
	ops, err := h.a.contextOps(ctx, h.recipe)
	if err != nil {
		return nil, 0, err
	}
	records, err := ops.ledger.Records(ctx, contextop.Filter{Project: ops.key, Subjects: true})
	if err != nil {
		return nil, 0, err
	}
	concept := contextnav.ConceptOf(nil, conceptID)
	if h.logged {
		concepts, err := projector.ConceptsAsOf(ctx, h.ws, h.key, time.Time{})
		if err != nil {
			return nil, 0, fmt.Errorf("fold the terms writes: %w", err)
		}
		concept = contextnav.ConceptOf(concepts, conceptID)
	}
	page, total := contextnav.OperationsOnConcept(records, concept, limit)
	return page, total, nil
}
