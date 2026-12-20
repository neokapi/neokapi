// Package review holds the platform's answer to one question: may this user
// decide this unit, at this rung, in this project and this language?
//
// There is one answer because there is one question, and it is asked from
// three places that must not drift apart: the review endpoint a reviewer
// clicks, the bulk route a selection goes through, and the sync worker that
// applies a push. A push moves content; it does not decide. What it carries in
// the way of approvals is held to the same permission and the
// same workspace separation-of-duties policy as a decision made on the
// platform, because otherwise anyone who may write files may also approve
// them, from a laptop, in one command.
//
// The gate resolves what a whole pass needs up front: the workspace policy
// once, the authorship of every (block, locale) pair the pass may touch in one
// query, and each language's permission once. A pass over a thousand blocks
// then costs the same as a pass over one.
package review

import (
	"context"
	"fmt"
	"slices"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// Refusal is one unit's refused verdict, carrying the reason a surface renders
// and a report counts. It is an error so a caller can pass it up through a
// per-unit path that already speaks in errors, and a typed one so the caller
// can tell a refusal from a failure to ask.
type Refusal struct {
	Reason string
	Locale string
	// SelfReview says the actor directed the translation, in a team under a
	// warn or block policy: their approval is a self-review, and a peer's
	// approval decides it. Reason is separation of duties, which is what a
	// surface that records no self-review, a push among them, reports.
	SelfReview bool
}

func (r Refusal) Error() string { return r.Reason + " for " + r.Locale }

// PolicySource reads a workspace's separation-of-duties policy.
type PolicySource interface {
	GetSoDMode(ctx context.Context, workspaceID string) (platauth.SoDMode, error)
}

// AuthorSource names who last wrote each target by hand, and who else is
// credited with writing the wording it holds. It is
// platstore.TargetAuthorStore, declared here so this package depends on the
// capability rather than on a store.
type AuthorSource interface {
	LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error)
	TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.TargetCredit, error)
}

// Query names one permission question: may this user exercise this permission
// on this language, in this project?
type Query struct {
	ProjectID   string
	WorkspaceID string
	UserID      string
	Permission  platauth.Permission
	Locale      string
}

// Authority answers the permission question for a caller with no request to
// read it from. The web routes read the answer off the request, where the
// access middleware has already resolved it; the sync worker runs long after
// the request is gone and asks an Authority instead.
type Authority interface {
	PolicySource
	// AllowsLanguage reports whether the user holds the permission for the
	// language. An error means the question could not be answered, which is
	// never the same as "no": the caller must refuse to act rather than record
	// a refusal it cannot justify.
	AllowsLanguage(ctx context.Context, q Query) (bool, error)
}

// DirectedSource reports which targets the member AuthorSource names directed
// rather than wrote by hand (platstore.TargetAuthorStore). An AuthorSource
// without it reads every author as a hand author.
type DirectedSource interface {
	DirectedTargets(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]bool, error)
}

// SoloSource answers whether the actor is the workspace's only member who may
// review. Open asks the Policy for it when the caller has not set Config.Solo.
type SoloSource interface {
	SoleReviewer(ctx context.Context, workspaceID, actor string) bool
}

// Config is what one pass needs to open a gate over it.
type Config struct {
	// Actor is the user whose decision is being judged: the reviewer on the
	// web, the authenticated pusher on a push.
	Actor       string
	WorkspaceID string
	ProjectID   string
	Stream      string

	// BlockIDs and Locales bound the authorship query: the cross product is
	// every pair this pass may judge. A tone or channel variant has an entry
	// of its own in Locales, as the history names it.
	BlockIDs []string
	Locales  []string

	// Policy reads the workspace separation-of-duties mode. Nil leaves the
	// policy off, which is what a deployment with no auth store has.
	Policy PolicySource
	// Authors names the last hand author of each target. Nil is a store that
	// keeps no authorship: it knows of no author, so every pair passes.
	Authors AuthorSource

	// Permits answers the language permission. Nil refuses every language: a
	// gate with no way to ask whether the actor may review must not answer
	// yes.
	Permits func(locale string) bool

	// Record files a separation-of-duties violation. Nil records none, which
	// costs the audit trail rather than the gate.
	Record func(resource string, mode platauth.SoDMode, count int)
	// Silent holds back the per-target violation record, for a pass that files
	// one for the whole run.
	Silent bool
	// Solo says the actor is the workspace's only member who may review. Their
	// approval of work they directed then decides it: no peer exists to
	// decide after a self-review.
	Solo bool
}

// Gate is one pass's answer to the question, with everything the answer needs
// already resolved.
type Gate struct {
	cfg      Config
	mode     platauth.SoDMode
	authors  map[platstore.TargetRef]string
	directed map[platstore.TargetRef]bool
	// credits names, per target, the people credited with writing the
	// revision it holds (platstore.TargetCredit).
	credits map[platstore.TargetRef]platstore.TargetCredit

	violations   map[platstore.TargetRef]bool
	selfReviewed map[platstore.TargetRef]bool
}

// Open reads the workspace policy and, when it is on, the authorship for the
// pass.
//
// It reports an error only when a store that keeps target authorship failed to
// answer. A discarded error would disable the four-eyes check rather than
// tighten it, so the caller refuses the pass instead. An unreadable policy is
// different: it is not a reason to refuse a review, so it leaves the policy
// off, exactly as a workspace that never set one.
func Open(ctx context.Context, cfg Config) (*Gate, error) {
	g := &Gate{cfg: cfg, mode: platauth.SoDOff}
	if cfg.Actor == "" || cfg.Policy == nil {
		return g, nil
	}
	mode, err := cfg.Policy.GetSoDMode(ctx, cfg.WorkspaceID)
	if err != nil {
		return g, nil // an unreadable policy is not a reason to refuse a review
	}
	g.mode = mode
	if ss, ok := cfg.Policy.(SoloSource); ok && !cfg.Solo && mode != platauth.SoDOff {
		g.cfg.Solo = ss.SoleReviewer(ctx, cfg.WorkspaceID, cfg.Actor)
	}
	if mode == platauth.SoDOff || cfg.Authors == nil || len(cfg.BlockIDs) == 0 || len(cfg.Locales) == 0 {
		return g, nil
	}
	authors, err := cfg.Authors.LastTargetAuthors(ctx, cfg.ProjectID, cfg.Stream, cfg.BlockIDs, cfg.Locales)
	if err != nil {
		return nil, fmt.Errorf("read target authorship for separation of duties: %w", err)
	}
	g.authors = authors
	credits, err := cfg.Authors.TargetCredits(ctx, cfg.ProjectID, cfg.Stream, cfg.BlockIDs, cfg.Locales)
	if err != nil {
		return nil, fmt.Errorf("read who else wrote the translations for separation of duties: %w", err)
	}
	g.credits = credits
	if ds, ok := cfg.Authors.(DirectedSource); ok {
		directed, err := ds.DirectedTargets(ctx, cfg.ProjectID, cfg.Stream, cfg.BlockIDs, cfg.Locales)
		if err != nil {
			return nil, fmt.Errorf("read who directed the targets for separation of duties: %w", err)
		}
		g.directed = directed
	}
	return g, nil
}

// Quiet stops Allow from filing a violation record per target. A pass over a
// corpus the caller wrote would otherwise file one per block, on a bus that
// drops what it cannot keep up with; the caller files one with the count.
func (g *Gate) Quiet() *Gate {
	if g != nil {
		g.cfg.Silent = true
	}
	return g
}

// Violations is how many pairs the separation-of-duties policy caught, whether
// it blocked them or only recorded them.
func (g *Gate) Violations() int {
	if g == nil {
		return 0
	}
	return len(g.violations)
}

// Mode is the workspace policy this pass is judged under.
func (g *Gate) Mode() platauth.SoDMode {
	if g == nil {
		return platauth.SoDOff
	}
	return g.mode
}

// Allow answers the question for one block's target: may this actor promote it
// to a rung above translated?
//
// Two conditions, in the order a person would ask them. The actor must hold
// review permission for that language in that project. And the workspace
// separation-of-duties policy must pass with the actor as the decider: whoever
// last wrote the translation by hand may not be the one who blesses it, unless
// the workspace has the policy off (nobody is checked) or set to warn (the
// conflict is recorded and allowed).
//
// A pair the store attributes to nobody passes. That is the machine-authored
// case: a draft a run produced was written outside any request, carries no
// acting user, and stays approvable by the one person in a small workspace.
//
// The refusal is a Refusal, so one protected block is recorded against that
// block rather than answering for a whole selection.
func (g *Gate) Allow(blockID, locale string) error {
	return g.AllowVariant(blockID, locale, locale)
}

// AllowVariant is Allow for one variant of a language: the permission is the
// language's, and the author is whoever last wrote that variant. The history
// files authorship by the variant as text, which for a language's own
// translation is the language.
func (g *Gate) AllowVariant(blockID, variant, locale string) error {
	if g == nil {
		return Refusal{Reason: venue.RefusedNoReviewPermission, Locale: locale}
	}
	ref := platstore.TargetRef{BlockID: blockID, Locale: variant}
	return g.allowBy(blockID, variant, locale, g.authors[ref], g.credits[ref].Authors, g.directed[ref])
}

// AllowVariantBy is AllowVariant for a translation the caller knows the author
// of: one the actor writes in the same pass, or one written by hand on a
// checkout, which the store's record of the target does not describe. The
// author answers for this one question, and the gate keeps nothing of it: the
// next question about the same target may be about other wording. An empty
// author is nobody.
func (g *Gate) AllowVariantBy(blockID, variant, locale, author string) error {
	return g.allowBy(blockID, variant, locale, author, nil, false)
}

// AllowRevisionBy is AllowVariantBy for one revision of the translation. The
// people credited with writing that revision count as its authors beside
// author, so none of them may approve it either.
func (g *Gate) AllowRevisionBy(blockID, variant, locale, revision, author string) error {
	return g.allowBy(blockID, variant, locale, author, g.creditedFor(blockID, variant, revision), false)
}

// creditedFor names the people credited with writing revision of the variant
// of blockID, or nobody when the target now holds another revision.
func (g *Gate) creditedFor(blockID, variant, revision string) []string {
	if g == nil || revision == "" {
		return nil
	}
	if c := g.credits[platstore.TargetRef{BlockID: blockID, Locale: variant}]; c.Revision == revision {
		return c.Authors
	}
	return nil
}

// allowBy answers for a translation written, or when directed is set
// directed, by author, which credited also count as having written.
func (g *Gate) allowBy(blockID, variant, locale, author string, credited []string, directed bool) error {
	if g == nil || g.cfg.Permits == nil || !g.cfg.Permits(locale) {
		return Refusal{Reason: venue.RefusedNoReviewPermission, Locale: locale}
	}
	return g.vetSoD(blockID, variant, locale, author, credited, directed)
}

// AllowVariantDirected is AllowVariant for a translation the caller knows
// director directed rather than wrote by hand. A director may review the work
// they directed. With the policy off, or when they are the workspace's only
// reviewer, their approval decides it (SelfReviewDecided). In a team under a
// warn or block policy it is a self-review, refused with SelfReview set, and
// a peer's approval decides it.
func (g *Gate) AllowVariantDirected(blockID, variant, locale, director string) error {
	return g.allowBy(blockID, variant, locale, director, nil, true)
}

// AllowRevisionDirected is AllowVariantDirected for one revision of the
// translation, which AllowRevisionBy credits: a revision a push brought in
// that the pusher directed. A credited writer of that revision is judged as
// its author, before the direction counts.
func (g *Gate) AllowRevisionDirected(blockID, variant, locale, revision, director string) error {
	return g.allowBy(blockID, variant, locale, director, g.creditedFor(blockID, variant, revision), true)
}

// SelfReviewDecided reports whether the actor's approval of the variant of
// blockID passed as a self-review that decides it: work they directed, as the
// workspace's only reviewer. The caller records it as a self-review.
func (g *Gate) SelfReviewDecided(blockID, variant string) bool {
	return g != nil && g.selfReviewed[platstore.TargetRef{BlockID: blockID, Locale: variant}]
}

// AllowOwn is Allow for a translation the actor writes in this pass: one a
// person edits and approves in one change is their own work, whoever wrote the
// wording before.
func (g *Gate) AllowOwn(blockID, locale string) error {
	if g == nil {
		return g.Allow(blockID, locale)
	}
	return g.AllowVariantBy(blockID, locale, locale, g.cfg.Actor)
}

// AllowWithdrawal answers the other review-level question for one language: may
// this actor lower a target the venue holds at established?
//
// One condition. The actor must hold review permission for that language in
// that project, which is what the web asks before an un-review or a rejection
// drops an established target (blockReviewInput.Elevate). The workspace
// separation-of-duties policy is not asked: it judges who may bless work, and
// withdrawing an established translation blesses nothing, so the author of a
// translation who also holds review may take back their own decision here as
// on the web.
func (g *Gate) AllowWithdrawal(locale string) error {
	if g == nil || g.cfg.Permits == nil || !g.cfg.Permits(locale) {
		return Refusal{Reason: venue.RefusedEstablishedWithdrawal, Locale: locale}
	}
	return nil
}

// vetSoD applies the workspace policy to one pair, written or, when directed
// is set, directed by author, and credited to the people credited names. A
// credited writer is judged first: moving one's own hand-written wording to
// another path does not make it directed work.
func (g *Gate) vetSoD(blockID, variant, locale, author string, credited []string, directed bool) error {
	if g.cfg.Actor == "" || g.mode == platauth.SoDOff {
		return nil
	}
	reason := venue.RefusedSeparationOfDuties
	switch {
	case author != "" && author == g.cfg.Actor && !directed:
		// The actor wrote this wording by hand.
	case slices.Contains(credited, g.cfg.Actor):
		// The actor wrote this wording by hand at another path.
		reason = venue.RefusedMovedOwnWork
	case author == "" || author != g.cfg.Actor:
		return nil // machine-authored, or somebody else's writing
	case directed:
		ref := platstore.TargetRef{BlockID: blockID, Locale: variant}
		if !g.cfg.Solo {
			// In a team, a peer's approval decides work the actor directed.
			return Refusal{Reason: venue.RefusedSelfReview, Locale: locale, SelfReview: true}
		}
		if g.selfReviewed == nil {
			g.selfReviewed = map[platstore.TargetRef]bool{}
		}
		g.selfReviewed[ref] = true
		return nil
	}
	if g.violations == nil {
		g.violations = map[platstore.TargetRef]bool{}
	}
	g.violations[platstore.TargetRef{BlockID: blockID, Locale: variant}] = true
	if !g.cfg.Silent && g.cfg.Record != nil {
		g.cfg.Record("approve_block:"+blockID+":"+variant, g.mode, 1)
	}
	if g.mode == platauth.SoDBlock {
		return Refusal{Reason: reason, Locale: locale}
	}
	return nil // warn: recorded, but allowed
}

// LanguagePermits builds the per-language predicate a Gate needs from an
// Authority, resolving each language once and remembering the answer.
//
// An unanswerable question is a refusal in the predicate, and the error is kept
// so the caller can tell the two apart: a store that could not say whether the
// pusher may review has not said no, and a caller that treats it as no records
// a refusal it cannot justify. Err reports the first failure.
type LanguagePermits struct {
	ctx   context.Context //nolint:containedctx // the predicate takes only a locale
	auth  Authority
	base  Query
	cache map[string]bool
	err   error
	// failed holds the lookups Prepare could not answer, reported by Err once
	// their locale is asked about. sealed is set by Prepare.
	failed map[string]error
	sealed bool
}

// NewLanguagePermits prepares the predicate. A nil Authority permits nothing.
func NewLanguagePermits(ctx context.Context, auth Authority, base Query) *LanguagePermits {
	return &LanguagePermits{ctx: ctx, auth: auth, base: base, cache: map[string]bool{}, failed: map[string]error{}}
}

// Prepare looks each locale up now and seals the predicate: from then on it
// looks nothing up, and refuses a locale it was not prepared for. A caller
// that cannot wait on a lookup later, such as one holding a transaction, asks
// here first. A lookup that failed is reported by Err once Allows is asked
// about its locale, so a language the caller never needs does not fail it.
func (p *LanguagePermits) Prepare(locales []string) {
	if p == nil {
		return
	}
	if p.auth != nil {
		for _, locale := range locales {
			if _, ok := p.cache[locale]; ok {
				continue
			}
			q := p.base
			q.Locale = locale
			allowed, err := p.auth.AllowsLanguage(p.ctx, q)
			if err != nil {
				p.failed[locale] = fmt.Errorf("resolve review permission for %s: %w", locale, err)
				allowed = false
			}
			p.cache[locale] = allowed
		}
	}
	p.sealed = true
}

// Allows is the predicate a Config.Permits takes.
func (p *LanguagePermits) Allows(locale string) bool {
	if p == nil || p.auth == nil {
		return false
	}
	if allowed, ok := p.cache[locale]; ok {
		if err := p.failed[locale]; err != nil && p.err == nil {
			p.err = err
		}
		return allowed
	}
	if p.sealed {
		return false
	}
	q := p.base
	q.Locale = locale
	allowed, err := p.auth.AllowsLanguage(p.ctx, q)
	if err != nil {
		if p.err == nil {
			p.err = fmt.Errorf("resolve review permission for %s: %w", locale, err)
		}
		allowed = false
	}
	p.cache[locale] = allowed
	return allowed
}

// Err reports the first permission lookup that failed, or nil. A caller that
// acts on refusals must check it: a failed lookup is a reason to stop, not a
// reason to refuse.
func (p *LanguagePermits) Err() error {
	if p == nil {
		return nil
	}
	return p.err
}
