// Package convergence is the framework-owned model of a project's localization
// convergence: the per-(collection, locale) target coverage and ship-gate
// standing, the source authoring readiness, and the review queue, the derived
// picture `kapi status`, `kapi status --review`, and `kapi check --ship` report.
//
// It owns the report TYPES and the per-block ladder helpers (the meaning of the
// draft→translated→established and written→established ladders), so
// any surface (the CLI over files, a future server over its store) derives the
// same shape from the same rules (rolled up via core/gate). The IO-bound
// orchestration (resolving content units, reading blocks, loading review state)
// lives with each surface's IO, not here.
package convergence

import (
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
)

// Report is the full derived convergence picture for a project.
type Report struct {
	Project string            `json:"project,omitempty"`
	Source  *SourceCoverage   `json:"source,omitempty"`
	Locales []LocaleCoverage  `json:"locales"`
	Review  []ReviewQueueItem `json:"review"`
	// Warnings name content the report could not measure, such as a declared
	// file in a format no installed reader opens (check.WarningFormatNoReader).
	Warnings []check.Warning `json:"warnings,omitempty"`
}

// ShipState is a scope's standing against its ship and established gates, in
// the words of the unit ladder: a scope ships `established` (a person
// established the content) or `translated` (translated, with its checks green,
// and shipped as AI translation), or it is withheld, or no gate speaks for it.
type ShipState string

const (
	// ShipStateEstablished: an established gate matches the scope, the scope
	// clears it, and nothing withholds it.
	ShipStateEstablished ShipState = "established"
	// ShipStateTranslated: a ship gate matches the scope and the scope clears
	// it, nothing withholds it, and no established gate is met. The scope ships
	// as AI translation.
	ShipStateTranslated ShipState = "translated"
	// ShipStateWithheld: the scope does not ship. Either a ship gate matches and
	// the scope is short of it, or the scope holds stale wording, a translation a
	// reviewer turned down, a unit failing the bound checks, or a unit the terms
	// govern with no terminology result. Those withhold a scope whether or not a
	// gate matches.
	ShipStateWithheld ShipState = "withheld"
	// ShipStateNotGated: no ship gate matches the scope and nothing withholds it.
	// The project set no bar for it, so no surface reports it as shippable. It is
	// delivered and offered as a shippable scope is.
	ShipStateNotGated ShipState = "not_gated"
)

// LocaleCoverage is the ship-gate view for one (collection, locale) scope: the
// state distribution of its translatable units, whether it clears its gate, and
// which thresholds are still pending. Collection is empty for content not in a
// named collection (the common case), where the rows are effectively per-locale.
type LocaleCoverage struct {
	Locale     string         `json:"locale"`
	Collection string         `json:"collection,omitempty"`
	Total      int            `json:"total"`
	Pct        map[string]int `json:"pct"` // ladder state → "at least" percent (Percent)
	// AtLeast is the number of units at each ladder state or higher, the
	// count behind Pct. A count over units reads it rather than deriving one
	// from a rounded percentage.
	AtLeast   map[string]int   `json:"at_least,omitempty"`
	Gated     bool             `json:"gated"`             // a ship gate matches this scope
	Shippable bool             `json:"shippable"`         // nothing withholds the scope: its gate is met, or none matches
	Pending   []gate.Shortfall `json:"pending,omitempty"` // unmet ship-gate thresholds
	// ShipState is the scope's standing in one value: established, translated,
	// withheld or not_gated. Shippable is true for every state but withheld,
	// because nothing holds the others back, so a reader that only asks "does
	// it ship" offers and delivers them all. Only ShipState tells established
	// content from translated content and a met gate from no gate, and every
	// surface that states a verdict reads it.
	ShipState ShipState `json:"ship_state"`
	// ShipProgress is how far the scope has come toward its ship gate, in
	// [0,100], as gate.Progress reports it: the mean fractional attainment of the gate's
	// required thresholds. It is a distance to the bar, not a lifecycle
	// percentage (those are in Pct), so it answers exactly one question: how
	// much of the ship gate is left. 100 for an ungated scope.
	ShipProgress int `json:"ship_progress"`
	// Blocking names the lowest unmet rung of the ship gate: the one gate to
	// clear next. Empty when the scope ships.
	Blocking string `json:"blocking,omitempty"`
	// Stale counts units whose translation was decided, or written where nobody
	// decided it, for source wording that has since changed
	// (state.UnitState.SourceStale). They tally at `draft`,
	// because a target exists that is not a translation of the current source;
	// the ones StaleRedrafted counts have one that is.
	// They hold the scope out of Shippable however the percentages read, since
	// a gate is a bar on quantity and a stale translation is no shortfall of
	// quantity.
	Stale int `json:"stale,omitempty"`
	// StaleAwaitingDraft and StaleAwaitingReview split Stale by what the unit is
	// waiting on, and sum to it. A stale unit is waiting for the loop to draft a
	// translation of the source the project holds now, where its record describes
	// the translation on disk and nobody wrote that one. It is waiting for a
	// person where the translation has been replaced since the decision on it, and
	// where somebody wrote the translation: the loop keeps that wording. The two
	// are the same count to a gate and different work to a reader.
	StaleAwaitingDraft  int `json:"stale_awaiting_draft,omitempty"`
	StaleAwaitingReview int `json:"stale_awaiting_review,omitempty"`
	// StaleRedrafted counts the units among StaleAwaitingReview that have a
	// translation of the current source already. Only the decision on them is of
	// an earlier source, so they tally at `translated`, and a review of the new
	// translation is all they wait for. They hold the scope out of Shippable like
	// every stale unit, whatever the gate requires: a person approved or rejected
	// other wording than the one that would ship.
	StaleRedrafted int `json:"stale_redrafted,omitempty"`
	// StaleDecisions counts the approvals and the rejections among Stale, by source
	// document. They were made for source wording that the document does not have
	// now, so none of them applies. The document can read differently without an
	// edit, when a reader finds text in it that an earlier version left out.
	StaleDecisions []StaleDecisions `json:"stale_decisions,omitempty"`
	// RejectedAwaitingDraft counts units a reviewer turned down that the loop
	// has not drafted again since. Their basis may well name the source the
	// project still holds, so Stale does not count them and the two never
	// overlap, but a person has said the wording will not do and the work is a
	// convergence pass either way. They hold the scope out of Shippable for the same reason a stale unit does: a translation somebody
	// refused is not shippable at any coverage.
	RejectedAwaitingDraft int `json:"rejected_awaiting_draft,omitempty"`
	// RejectedLeftForPerson counts units whose drafts a reviewer rejected as
	// many times as the loop allows (tool.MaxRejections): the loop drafts them no more, and a
	// person writes their translation. They are not convergence work, and
	// like a rejected unit they hold the scope out of Shippable.
	RejectedLeftForPerson int `json:"rejected_left_for_person,omitempty"`
	// FailingChecks counts produced units that fail the project's bound
	// target-side checks (placeholder and tag integrity, terminology). They
	// count at their true rung in Pct (the unit is translated, and a percentage
	// that denied it would be false) and they hold the scope out of Shippable
	// however the percentages read, whether or not a gate applies.
	//
	// It is populated only when the caller supplies the check findings; a
	// surface that does not run the checks reports 0 and would therefore call a
	// failing scope shippable. Every surface that publishes a verdict runs them.
	FailingChecks int `json:"failing_checks,omitempty"`
	// TermsNotChecked counts produced units in a locale the project's terms
	// govern that have no terminology result, such as a target in a format kapi
	// cannot read back. They hold the scope out of Shippable as a
	// failing check does: a check that did not run is not one that passed.
	TermsNotChecked int `json:"terms_not_checked,omitempty"`
	// OutdatedFiles counts the translated files of the scope that still hold a
	// text their source no longer has, or have their texts in another order than
	// the source. Every unit can be translated and approved then, so no
	// percentage shows it. A run writes such a file again from the source, and
	// the scope is held out of Shippable until it has.
	OutdatedFiles int `json:"outdated_files,omitempty"`
	// UnpairedFiles lists the translated files of the scope that hold more or
	// fewer texts than their source, where nothing recorded says which text some
	// of their translations belong to. A run that cannot draft leaves such a file
	// as it is. It withholds nothing.
	UnpairedFiles []string `json:"unpaired_files,omitempty"`
	// NotGoverned names the dimensions that govern nothing in the scope's
	// locale: "terms" when no concept in the project's terms answers for it.
	// It withholds nothing, and it is reported so a reader does not take the
	// scope for a governed one. Empty when every dimension governs, or when the
	// surface did not run the checks and so did not resolve the terms.
	NotGoverned []string `json:"not_governed,omitempty"`
	// BasisUnknown counts units holding a decision recorded before its basis
	// was tracked. Such a decision says nothing about the source it blessed, so
	// it keeps its rung and the scope ships: the count is what makes that
	// assumption visible rather than silent.
	BasisUnknown int `json:"basis_unknown,omitempty"`
	// OriginalChanged counts units with a translation that somebody wrote outside
	// kapi, whose original has changed since kapi first read the two. A person has
	// to look at them, and the loop leaves the wording as it is. They count at
	// their rung and withhold nothing: no record shows that the translation was
	// made for the earlier original, only that it was beside it.
	OriginalChanged int `json:"original_changed,omitempty"`
}

// StaleDecisions is how many decisions on the translations of one source document
// no longer apply, because the source reads differently now.
type StaleDecisions struct {
	// File is the source document, relative to the project.
	File     string `json:"file"`
	Approved int    `json:"approved,omitempty"`
	Rejected int    `json:"rejected,omitempty"`
}

// SourceCoverage is the source-readiness view for the project: how far its source
// content has progressed along the authoring ladder (written →
// approved) and whether it clears the optional source gate. Source content is
// shared across all target locales, so this rolls up project-wide over the
// distinct source files (deduped), not per-locale.
type SourceCoverage struct {
	Total     int              `json:"total"`
	Pct       map[string]int   `json:"pct"`
	Gated     bool             `json:"gated"`
	Shippable bool             `json:"shippable"`
	Pending   []gate.Shortfall `json:"pending,omitempty"`
	// Unreadable names the formats this machine has no reader for, so the files
	// declaring them contributed nothing to the numbers above. A format can come
	// from a plugin, so a recipe that reads on one machine may not on another;
	// the rollup continues rather than aborting, and says so here. Empty is the
	// normal case. Never let this go unreported: coverage computed over content
	// that was never opened reads as progress.
	Unreadable []string `json:"unreadable,omitempty"`
}

// ReviewQueueItem is one unit awaiting human review, with short previews for
// listing. A translated unit not yet approved is one row; a source unit the
// project's translate_after level holds is another, carrying IsSource. Named for
// the queue it is a row of, so it reads apart from the governance review item a
// connected workspace holds.
type ReviewQueueItem struct {
	Locale string `json:"locale"`
	File   string `json:"file"`
	Key    string `json:"key"`
	// Language is the language this unit belongs to: the target locale for a
	// translation, and the project's source language for a source unit. It
	// repeats Locale, and it is the field a surface listing one queue across
	// languages reads, because `locale` names a target on one row and the
	// source on the next.
	Language string `json:"language,omitempty"`
	// IsSource marks a unit in the project's source language: the author's own
	// wording awaiting attention, rather than a translation of it.
	IsSource bool `json:"is_source,omitempty"`
	// Status is the unit's rung on its own ladder: `translated` for a queued
	// translation, and the settled source rung (written|established) for
	// a source unit.
	Status string `json:"status,omitempty"`
	// Held reports a source unit the project's translate_after level holds, so the loop
	// holds its translations. False for a translation.
	Held bool `json:"held,omitempty"`
	// Stale reports a translation made or decided on for a source that has
	// changed since. A person can keep one after reading it beside the new
	// source. An approval of many rows at once leaves it out.
	Stale bool `json:"stale,omitempty"`
	// LeftForPerson reports a stale translation that somebody wrote. A run leaves
	// it as it is, where it translates the other stale ones again.
	LeftForPerson bool `json:"left_for_person,omitempty"`
	// Collection is the parent content-collection name (empty for a bare
	// entry), so a review surface can filter the queue to one collection.
	Collection string `json:"collection,omitempty"`
	// Relative is the SOURCE file's project-relative path. File is the target
	// file, which is what a reviewer is looking at but not what a path filter
	// is written against: a filter says `web/**` about the content, and the
	// target of that content lives under a locale directory the filter never
	// mentions. Both halves have to reach a surface for it to scope a queue the
	// way it scopes everything else.
	Relative string `json:"relative,omitempty"`
	// Position is the unit's index in its file, counted from 1, so a queue
	// lists a file the way a reader reads it. A key is what a format calls a
	// unit, and sorting by it puts a page's heading wherever its name happens
	// to fall. 0 means the surface producing the row knows no position, and the
	// key then orders those rows among themselves.
	Position int `json:"position,omitempty"`
	// SourceLocale is the project's source language, so a review surface can
	// render the source preview in its own writing direction.
	SourceLocale string `json:"source_locale,omitempty"`
	Source       string `json:"source"`           // short source preview
	Target       string `json:"target,omitempty"` // short target preview
	// HasFindings reports whether the unit currently has check findings:
	// enrichment a surface may add when it can compute findings cheaply. Nil
	// means "not computed" (the base derivation never runs checkers).
	HasFindings *bool `json:"has_findings,omitempty"`
	// Rev and Basis are the revisions of the translation and of the source
	// beside it that HasFindings was computed on, set when a listing asks for
	// them. The previews show the beginning of a long text, so a surface that
	// approves listed rows compares these to tell that both still read as
	// listed.
	Rev   string `json:"rev,omitempty"`
	Basis string `json:"basis,omitempty"`
	// AIScore is the unit's AI pre-review score (0–100) when a fresh annotation
	// exists for the current translation; nil when none was recorded (queue
	// listing never calls a provider: the score is read from the state store).
	AIScore *int `json:"ai_score,omitempty"`
	// AIModel names the model that produced AIScore.
	AIModel string `json:"ai_model,omitempty"`
}

// LanguageTag is the language the item belongs to, falling back to Locale for
// an item built before Language was populated.
func (i ReviewQueueItem) LanguageTag() string {
	if i.Language != "" {
		return i.Language
	}
	return i.Locale
}

// ReviewQueue is the review queue as a whole: the units awaiting a person, and
// the languages they belong to. One queue holds every language, the source
// language among them.
type ReviewQueue struct {
	Pending []ReviewQueueItem `json:"pending"`
	// Languages counts the pending units per language, so a surface can offer
	// the languages that have work without scanning the rows. It summarises the
	// whole queue, before any language filter, so a filtered listing still
	// renders every choice.
	Languages []ReviewLanguage `json:"languages"`
	// Warnings name content the queue could not list, such as a declared file
	// in a format no installed reader opens (check.WarningFormatNoReader). An
	// empty queue with warnings is not a queue with nothing to review.
	Warnings []check.Warning `json:"warnings,omitempty"`
}

// ReviewLanguage is one language present in the review queue.
type ReviewLanguage struct {
	Language string `json:"language"`
	Pending  int    `json:"pending"`
	// Source marks the project's source language.
	Source bool `json:"source,omitempty"`
}

// SummarizeReviewLanguages counts a queue's pending units per language: the
// source language first, then the target languages in tag order.
func SummarizeReviewLanguages(items []ReviewQueueItem) []ReviewLanguage {
	if len(items) == 0 {
		return nil
	}
	index := map[string]int{}
	out := make([]ReviewLanguage, 0, 4)
	for _, it := range items {
		lang := it.LanguageTag()
		if at, ok := index[lang]; ok {
			out[at].Pending++
			out[at].Source = out[at].Source || it.IsSource
			continue
		}
		index[lang] = len(out)
		out = append(out, ReviewLanguage{Language: lang, Pending: 1, Source: it.IsSource})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source
		}
		return out[i].Language < out[j].Language
	})
	return out
}

// EnsureSourceLanguage guarantees the project's source language is a selectable
// entry, marked as the source, even when no source unit is pending. A caller
// invokes it when the project has a source lane: source review is the one lane a
// reviewer can always open, and selecting it with nothing waiting is an answer
// rather than a missing choice. Target languages stay queue-driven.
//
// An already-listed source language keeps its counted pending and only gains the
// marker; an added one starts at zero. The empty tag adds nothing. The list
// stays ordered source-first, then by tag.
func EnsureSourceLanguage(langs []ReviewLanguage, sourceLang string) []ReviewLanguage {
	if sourceLang == "" {
		return langs
	}
	for i := range langs {
		if langs[i].Language == sourceLang {
			langs[i].Source = true
			return langs
		}
	}
	langs = append(langs, ReviewLanguage{Language: sourceLang, Source: true})
	sort.Slice(langs, func(i, j int) bool {
		if langs[i].Source != langs[j].Source {
			return langs[i].Source
		}
		return langs[i].Language < langs[j].Language
	})
	return langs
}

// SourceLanguageOf returns the language a summary marks as the project's source,
// and whether one is present. A surface that rebuilds the summary from a
// narrowed listing reads it to carry the always-present source entry across.
func SourceLanguageOf(langs []ReviewLanguage) (string, bool) {
	for _, l := range langs {
		if l.Source {
			return l.Language, true
		}
	}
	return "", false
}

// SortReviewQueue orders a queue for listing: the source language first, then
// by language, file and unit key.
func SortReviewQueue(items []ReviewQueueItem) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.IsSource != b.IsSource {
			return a.IsSource
		}
		if a.LanguageTag() != b.LanguageTag() {
			return a.LanguageTag() < b.LanguageTag()
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.Key < b.Key
	})
}

// Unit is a resolved content unit to measure: a source file paired with one
// target locale. The IO orchestration on each surface produces these.
type Unit struct {
	SourcePath  string
	TargetPath  string
	Locale      string
	Collection  string // parent content-collection (empty for a bare entry); ship gates resolve against (collection, locale)
	DisplayPath string // path reported in findings/queue (the target file, relative to root when possible)
}

// BlockKey is a block's stable unit identity: its Name when set, else its ID. It
// is the key the document cache, the overlays, and the state store all address a
// unit by.
//
// Not the same ladder as model.Block.ChainKey, which prefers the structural
// address over the name and refuses to fall through to the ID. Both are right
// for their own question; see core/model/identity_ladders.go.
func BlockKey(b *model.Block) string {
	// A resolved unit wins, because it is the one of the three that is matched
	// rather than named: it survives a sibling being deleted, which is the
	// case the other two cannot answer. Absent, the reader's name is the best
	// available key, and the reader's id the last resort.
	return b.UnitKey()
}

// BlockAddress is a block's TRANSLATION-INVARIANT unit identity, or "" when it
// has none. It is the key that pairs a source file with its translation: a
// structural name carries its ancestors' words, so the same paragraph is named
// in each document's own language, while the address writes each of those
// ancestors as its own structural identity instead
// (model.StructureAnnotation.Address).
//
// Empty is the ordinary case, not a defect. A format whose names carry no
// ancestor text (a key path, an element path, a catalog id) is already
// invariant, and BlockKey pairs it.
func BlockAddress(b *model.Block) string { return b.StructuralAddress() }

// TargetState derives a translatable block's target-lifecycle state for a locale.
// A committed Edition.Status is authoritative; otherwise a present, non-empty
// target counts as `translated` (the presence baseline) and an absent/empty
// target is untranslated (below every rung).
//
// Presence is model.RunsHaveContent, so a target whose only run is an inline
// code counts as produced. Read through TargetText() it flattened to "" and the
// unit read as untranslated forever: below every rung, dragging its scope's
// coverage down, and so permanently short of the ship gate.
func TargetState(b *model.Block, locale string) string {
	t, ok := b.TargetEdition(model.LocaleID(locale))
	if !ok || !model.RunsHaveContent(t.Runs) {
		return ""
	}
	if t.Status != "" {
		return string(t.Status)
	}
	return string(model.TargetStatusTranslated)
}

// SourceState derives a translatable block's source state: a committed
// SourceStatus is authoritative, else a present, non-empty source counts as
// `written` (the presence baseline).
//
// Presence is model.RunsHaveContent, the same run-aware question the source
// settle step asks (check.SettleSourceStatus), so a placeholder-only unit is
// written content here too.
func SourceState(b *model.Block) string {
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	if !model.RunsHaveContent(src.Runs) {
		return ""
	}
	if src.Status != "" {
		return string(src.Status)
	}
	return string(model.SourceStatusWritten)
}

// Preview trims a string to a short single-line preview for queue listings.
func Preview(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const max = 72
	if len(s) > max {
		return s[:max-1] + "…"
	}
	return s
}
