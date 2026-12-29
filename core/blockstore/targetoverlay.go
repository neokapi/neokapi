package blockstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
)

// targetOverlayPrefix is the namespace of the committed-translation overlays;
// the sub-key is the variant, a locale in the common case (model.EditionKey).
const targetOverlayPrefix = "targets/"

// TargetOverlayKind names the overlay a locale's committed translations live
// under. The locale is written in canonical form (model.NormalizeLocale), so
// every writer and every reader spell one locale's kind one way, whichever
// spelling they were handed.
func TargetOverlayKind(locale model.LocaleID) string {
	return targetOverlayPrefix + string(model.NormalizeLocale(locale))
}

// CanonicalOverlayKind returns kind with the locale of a `targets/<variant>`
// kind in canonical form, and any other kind unchanged. The stores apply it to
// every overlay they write, read or list, so a kind built from a locale spelled
// another way still addresses the row the producers wrote.
func CanonicalOverlayKind(kind string) string {
	sub, ok := strings.CutPrefix(kind, targetOverlayPrefix)
	if !ok || sub == "" {
		return kind
	}
	var key model.EditionKey
	if err := key.UnmarshalText([]byte(sub)); err != nil {
		return kind
	}
	text, err := key.MarshalText()
	if err != nil {
		return kind
	}
	return targetOverlayPrefix + string(text)
}

// TargetOverlayLocale reports the locale a `targets/<variant>` kind names, in
// canonical form. ok is false for a kind outside the targets namespace.
func TargetOverlayLocale(kind string) (locale model.LocaleID, ok bool) {
	sub, found := strings.CutPrefix(kind, targetOverlayPrefix)
	if !found || sub == "" {
		return "", false
	}
	var key model.EditionKey
	if err := key.UnmarshalText([]byte(sub)); err != nil {
		return "", false
	}
	return key.Locale, true
}

// TargetOverlay is the payload of a `targets/<locale>` overlay: one block's
// translation as the store holds it, what produced it, and what a later run
// needs to decide whether it can serve it again.
//
// Four writers reach this key. The AI and MT translate tools write it as they
// translate, and the trailing commit-targets step re-affirms it for the merge
// round-trip. commit-targets runs last, so a second shape written there would
// replace the producers' record with one they cannot decode, and the next run
// would re-translate the whole locale at full provider cost while the store held
// its answers (#2356). One shape, written by all of them, keeps each write
// legible to every reader.
//
// Runs are preferred over Text on read so inline markup round-trips; Text and
// the legacy Target alias serve run-free targets.
type TargetOverlay struct {
	Runs   []model.Run `json:"runs,omitempty"`
	Text   string      `json:"text,omitempty"`
	Target string      `json:"target,omitempty"`
	Status string      `json:"status,omitempty"`

	// Provider names the engine that produced the translation, and Config is
	// that producer's fingerprint of everything the answer depended on besides
	// the source: model, prompt, voice profile, term rules, neighbourhood. A
	// producer reuses a stored target only when Config still matches what it
	// would send now, so a changed model or a moved governing context re-drafts.
	Provider string `json:"provider,omitempty"`
	Config   string `json:"config,omitempty"`

	// Source is the stamp of the block's source as its reader produced it
	// (BlockSourceStamp): the text a later merge reads from the file, whatever
	// a step of the flow did to the source before the translation was made.
	// The overlay key namespaces a block by file and id but not by wording
	// (StoreKey), so an edited sentence keeps the key its old translation sits
	// under; this is what tells the two apart. A merge applies an overlay only
	// while its stamp names the source the merge reads (StaleFor). The
	// translate tools, commit-targets, pseudo-translate and the content-memory
	// prefill of a .kpz extract stamp what they write. An overlay carrying no
	// source stamp was written by an earlier kapi, or imported by block hash
	// with no source text (Unstamped). A producer treats it as no answer and
	// drafts the block again, and a merge treats it as stale.
	Source string `json:"source,omitempty"`

	// SourceCodes are the inline codes of that source, without its words
	// (edit.CodesOnly): the links and images the translation was made beside.
	// Source stands for the words alone, so a link corrected in a text that
	// reads the same is told by these (For). None are recorded for a source
	// that has none, by an earlier kapi, or by an import.
	SourceCodes []model.Run `json:"source_codes,omitempty"`

	// Origin is the provenance the producer stamped: how the target was made,
	// and the governing context it was made under (#2344). It travels here
	// because most target formats have nowhere to keep it. A plain JSON catalog
	// holds strings and nothing else, so for those the overlay is the only
	// durable record of what governed the answer, and both the staleness gate
	// and the recycle decision read the stamp from here. A pointer, so an
	// unstamped target writes no `origin` key at all and reads back as the
	// absence it is.
	Origin *model.Origin `json:"origin,omitempty"`

	// Replaces is the revision of the translation that the file had when
	// somebody asked for this draft, and ReplacesApproval the time of its
	// approval, empty where it had none. The next merge writes the draft over
	// that translation while both are the same, although it otherwise leaves an
	// edit or an approved translation, and clears the fields. Both are empty for
	// a draft that nobody asked for.
	Replaces         string `json:"replaces,omitempty"`
	ReplacesApproval string `json:"replaces_approval,omitempty"`

	// InPlaceOf is the stamp (TranslationStamp) of the translation that the
	// file had for the text when a producer made this one, where the file needed
	// a new one (tool.ReviewFeedbackGrant.Owed). It is empty for any other
	// translation. An overlay that has the wording of that translation and no
	// such stamp was copied from the file, and no producer made it for the
	// source it is stamped with (CopiedFrom).
	InPlaceOf string `json:"in_place_of,omitempty"`
}

// TranslationStamp is the value TargetOverlay.InPlaceOf takes for a
// translation.
func TranslationStamp(runs []model.Run) string { return SourceStamp(model.RunsText(runs)) }

// CopiedFrom reports whether the overlay is a copy of replaced, a translation
// the file has for the text and that needs a new one: it has the same wording,
// and no producer made it in place of replaced.
func (o TargetOverlay) CopiedFrom(replaced []model.Run) bool {
	stamp := TranslationStamp(replaced)
	return o.InPlaceOf != stamp && SourceStamp(o.TargetText()) == stamp
}

// PutTarget stores o, the translation into target that a step of a flow has for
// b. A store that is read-only stays as it is, because the block has the
// translation already.
//
// What the store has for the block now changes what is stored:
//
//   - A draft that somebody asked for in place of a translation stays with its
//     request (Replaces) when b has that translation again. The step then read
//     it from the file and made nothing new. A step that has the draft itself
//     stores it with the request.
//   - A step with no fingerprint of its own (Config) keeps the one of the
//     producer, with InPlaceOf, while the text is the same. The next run needs
//     both to serve the translation. Without them, that run pays for the
//     translation again (#2356).
func PutTarget(ctx context.Context, sess Session, b *model.Block, target model.LocaleID, o TargetOverlay) error {
	kind, key := TargetOverlayKind(target), OverlayKey(ctx, b.ID, b.SourceText())
	if now, err := sess.GetOverlay(kind, key); err == nil && len(now.Payload) > 0 {
		var stored TargetOverlay
		if json.Unmarshal(now.Payload, &stored) == nil {
			asked := stored.Replaces != ""
			if asked {
				// A request ends when its draft is no longer for b's source.
				_, asked = stored.For(b, target)
			}
			if asked && stored.Replaces == model.TargetRevision(b, target) {
				return nil
			}
			if stored.TargetText() == o.TargetText() {
				if o.Config == "" {
					o.Provider, o.Config, o.InPlaceOf = stored.Provider, stored.Config, stored.InPlaceOf
				}
				if asked {
					o.Replaces, o.ReplacesApproval = stored.Replaces, stored.ReplacesApproval
				}
			}
		}
	}
	payload, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("encode the translation of block %s: %w", b.ID, err)
	}
	if err := sess.PutOverlay(Overlay{Kind: kind, BlockHash: key, Payload: payload}); err != nil && !errors.Is(err, ErrReadOnly) {
		return fmt.Errorf("store the translation of block %s: %w", b.ID, err)
	}
	return nil
}

// OverlayOrigin is the provenance an overlay carries for a target, or nil when
// the producer stamped none.
func OverlayOrigin(o model.Origin) *model.Origin {
	if o == (model.Origin{}) {
		return nil
	}
	return &o
}

// SourceStamp is the value TargetOverlay.Source takes for a given source text.
func SourceStamp(sourceText string) string { return model.ComputeContentHash(sourceText) }

// AsReadSourceText is the plain text of the source b's reader produced
// (model.Block.SourceAsRead). A step that rewrites the source keeps the source
// as read: redact puts placeholders in it and a script may edit it, and this
// still returns the text the file holds. A block no edit has touched keeps no
// separate source as read, and this returns its current source text, which is
// then the same text. A block rebuilt from a wire form or a store
// (SetSourceRuns) has no source as read either, and returns its current source
// text too.
func AsReadSourceText(b *model.Block) string {
	runs, _ := b.SourceAsRead()
	return model.RunsText(runs)
}

// BlockSourceStamp is the stamp of b's source as read (AsReadSourceText). A
// producer stamps a translation with it and a merge compares the stamp with
// the one of the block it reads from the file, so both name the same text.
func BlockSourceStamp(b *model.Block) string { return SourceStamp(AsReadSourceText(b)) }

// BlockSourceCodes are the inline codes of b's source as read, which a
// producer records beside the stamp (TargetOverlay.SourceCodes).
func BlockSourceCodes(b *model.Block) []model.Run {
	runs, _ := b.SourceAsRead()
	return edit.CodesOnly(runs)
}

// For returns the overlay as the translation of b into target. The words of
// the translation stand while the stamp names b's source (StaleFor). What its
// links and images hold belongs to the source as it is now, so where that
// changed, the runs carry the codes of b's source (edit.WithCodesOf) and the
// translation is a draft again when one leads elsewhere than before. ok is
// false for a stale overlay, which includes one whose codes no longer answer
// to those of the source.
func (o TargetOverlay) For(b *model.Block, target model.LocaleID) (overlay TargetOverlay, ok bool) {
	if o.StaleFor(b) {
		return o, false
	}
	now := BlockSourceCodes(b)
	if len(o.Runs) == 0 || bytes.Equal(model.CanonicalRunsJSON(now), model.CanonicalRunsJSON(o.SourceCodes)) {
		return o, true
	}
	source, _ := b.SourceAsRead()
	if len(o.SourceCodes) == 0 {
		// The original's codes are not known. The translation serves while
		// its own are those of the source.
		runs, same := edit.OwnCodes(source, o.Runs)
		o.Runs = runs
		return o, same
	}
	runs, recoded, fits := edit.WithCodesOf(source, o.SourceCodes, o.Runs, target)
	if !fits {
		return o, false
	}
	o.Runs, o.SourceCodes = runs, now
	if recoded {
		o.Status = string(model.TargetStatusDraft)
	}
	return o, true
}

// StaleFor reports whether the overlay is a translation of a source other
// than b's source as read: its stamp names a source the block no longer holds.
// A merge applies no stale overlay and counts it as stale. An overlay with no
// stamp is stale too (Unstamped): nothing in it says which source it
// answered. Every overlay is compared, including one for a block whose source
// is empty: an empty source is a source, and a translation of another one is
// stale for it. A block rebuilt from a skeleton carries no source to compare
// with, so the merge that reads one applies its stamped overlays without
// comparing and leaves out the unstamped ones (hydrateTargetsTool).
func (o TargetOverlay) StaleFor(b *model.Block) bool {
	return o.Source != BlockSourceStamp(b)
}

// Unstamped reports whether the overlay carries no source stamp: an earlier
// kapi wrote it, or an import gave it by block hash with no source text (see
// Source). A merge counts it as stale and names the file and locale it
// belongs to, and the next pass with a translating step drafts the block
// again.
func (o TargetOverlay) Unstamped() bool { return o.Source == "" }

// ReuseConfig is the configuration a producer records beside a translation of
// b and compares a stored one against (TargetOverlay.Config). The stamp names
// the source as read; when a step of the flow rewrote the source before the
// producer saw it, config is extended with the stamp of the text the producer
// sends, so a stored translation serves again only while the rewrite produces
// the same text. A block whose source no step rewrote returns config as it is.
func ReuseConfig(config string, b *model.Block) string {
	if sent := b.SourceText(); sent != AsReadSourceText(b) {
		return config + SentPrefix + SourceStamp(sent)
	}
	return config
}

// SentPrefix precedes the stamp of the text sent in a configuration that
// ReuseConfig extended.
const SentPrefix = ":sent="

// TargetText renders the overlay's translation: the runs when it has them,
// otherwise the plain text (or the legacy Target alias).
func (o TargetOverlay) TargetText() string {
	if len(o.Runs) > 0 {
		return model.RunsText(o.Runs)
	}
	if o.Text != "" {
		return o.Text
	}
	return o.Target
}

// ContextFingerprint is the governing context the producer stamped, empty when
// it stamped none.
func (o TargetOverlay) ContextFingerprint() string {
	if o.Origin == nil {
		return ""
	}
	return o.Origin.ContextFingerprint
}

// VoiceLocale is the language the producer's voice was resolved for
// (model.Origin.VoiceLocale), empty when it recorded none.
func (o TargetOverlay) VoiceLocale() model.LocaleID {
	if o.Origin == nil {
		return ""
	}
	return o.Origin.VoiceLocale
}

// ReusableFor reports whether a producer about to translate b into target can
// serve this stored target (For) instead of calling out. Three anchors must
// hold:
//
//   - the same source wording, with codes the translation's own answer to
//     (For), because the key says nothing about either;
//   - the same producer configuration (Config), which covers the engine, the
//     model and the prompt as well as the governance it sends, and the text
//     it sends when a step rewrote the source (ReuseConfig);
//   - the same governing context (Origin.ContextFingerprint), the stamp every
//     producer computes the same way, so a voice profile or term rule that has
//     moved re-drafts whichever engine made the original.
//
// An overlay carrying neither Config nor a source stamp is not reusable: it was
// written by a producer that recorded neither, and serving it would answer a
// question nobody asked.
func (o TargetOverlay) ReusableFor(b *model.Block, target model.LocaleID, config, contextFP string) bool {
	if o.Source == "" || o.Config == "" {
		return false
	}
	if o.TargetText() == "" {
		return false
	}
	if o.Config != config || o.ContextFingerprint() != contextFP {
		return false
	}
	_, current := o.For(b, target)
	return current
}
