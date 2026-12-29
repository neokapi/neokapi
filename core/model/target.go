package model

import (
	"errors"
	"fmt"
	"strings"
)

// This file defines the key every edition of a block is filed under (AD-002),
// the target lifecycle ladder and the provenance record. Locale is the only
// required key dimension; tone and channel are optional, so locale-only code
// carries no extra ceremony. Candidate/alternative translations stay as
// stand-off alt-translation annotations; an edition is the chosen one.

// EditionKey names one edition of a block: its language, and optionally a tone
// and a channel (empty = unspecified). The zero key names the edition the
// block was read in. A locale-only key is the common case, and every form is a
// valid Go map key.
type EditionKey struct {
	Locale  LocaleID `json:"locale"`
	Tone    string   `json:"tone,omitempty"`
	Channel string   `json:"channel,omitempty"`
}

// Variant returns a locale-only EditionKey, the common case.
//
// The locale is normalized (NormalizeLocale), so a target set under "nb_NO" is
// the target read under "nb-NO": the key is where a locale spelling becomes an
// identity, and two spellings of one locale must not become two variants.
func Variant(locale LocaleID) EditionKey { return EditionKey{Locale: NormalizeLocale(locale)} }

// Canonical returns the key with its locale normalized, the form every
// Editions map is keyed by. A key built as a struct literal, or decoded from a
// wire shape that spelled the locale another way, passes through here before
// it addresses an edition.
func (k EditionKey) Canonical() EditionKey {
	k.Locale = NormalizeLocale(k.Locale)
	return k
}

// IsZero reports whether the key is the zero value.
func (k EditionKey) IsZero() bool { return k == EditionKey{} }

// MarshalText encodes an EditionKey as text so it can serve as a JSON/YAML map
// key. A locale-only key encodes as the bare locale ("fr"); optional
// dimensions append as ";tone=…" / ";channel=…". It is the one printer of the
// text form; SplitEditionKey is the one splitter every reader of it uses.
//
// A "%", ";" or "=" inside a part is written as "%25", "%3B" or "%3D", so the
// encoding is one-to-one: a block can hold a target under a string that is
// not a locale (a reader files what a document says), and that string must
// not decode as another key. A part without those characters keeps its text.
func (k EditionKey) MarshalText() ([]byte, error) {
	s := editionKeyEscaper.Replace(string(k.Locale))
	if k.Tone != "" {
		s += ";tone=" + editionKeyEscaper.Replace(k.Tone)
	}
	if k.Channel != "" {
		s += ";channel=" + editionKeyEscaper.Replace(k.Channel)
	}
	return []byte(s), nil
}

var (
	editionKeyEscaper   = strings.NewReplacer("%", "%25", ";", "%3B", "=", "%3D")
	editionKeyUnescaper = strings.NewReplacer("%25", "%", "%3B", ";", "%3D", "=")
)

// EditionKeyDimension is one ";name=value" part of an edition key's text
// form. Text is the part as written; Name and Value are split at its first
// "=" and Value is unescaped. HasValue is false for a part with no "=".
type EditionKeyDimension struct {
	Text     string
	Name     string
	Value    string
	HasValue bool
}

// SplitEditionKey splits the text form MarshalText writes into the locale
// and the dimensions, each part unescaped. The locale is returned as written,
// not normalized; each reader decides how strictly to read it.
func SplitEditionKey(text string) (locale string, dims []EditionKeyDimension) {
	parts := strings.Split(text, ";")
	for _, p := range parts[1:] {
		name, val, ok := strings.Cut(p, "=")
		dims = append(dims, EditionKeyDimension{Text: p, Name: name, Value: editionKeyUnescaper.Replace(val), HasValue: ok})
	}
	return editionKeyUnescaper.Replace(parts[0]), dims
}

// EditionKeyDimensions reads the dimensions of a key strictly: each part is
// name=value with a value, the name is tone or channel, and neither is named
// twice. The error names the offending part; the caller adds the key.
func EditionKeyDimensions(dims []EditionKeyDimension) (tone, channel string, err error) {
	for _, d := range dims {
		if !d.HasValue || d.Value == "" {
			return "", "", fmt.Errorf("%q is not name=value", d.Text)
		}
		switch d.Name {
		case "tone":
			if tone != "" {
				return "", "", errors.New("it has two tones")
			}
			tone = d.Value
		case "channel":
			if channel != "" {
				return "", "", errors.New("it has two channels")
			}
			channel = d.Value
		default:
			return "", "", fmt.Errorf("a dimension this build does not read: %q; an edition has a language, a tone and a channel", d.Name)
		}
	}
	return tone, channel, nil
}

// UnmarshalText decodes an EditionKey produced by MarshalText. The locale is
// normalized on the way in, so a document that spelled it another way still
// keys the variant every reader looks up. It is lenient: a part it does not
// understand is skipped.
func (k *EditionKey) UnmarshalText(b []byte) error {
	locale, dims := SplitEditionKey(string(b))
	*k = EditionKey{Locale: NormalizeLocale(LocaleID(locale))}
	for _, d := range dims {
		if !d.HasValue {
			continue
		}
		switch d.Name {
		case "tone":
			k.Tone = d.Value
		case "channel":
			k.Channel = d.Value
		}
	}
	return nil
}

// TargetStatus is the lifecycle state of a committed translation: draft, then
// translated (it exists and passes its checks), then established once a person
// reviewed or edited it. An agent's decision never establishes a unit.
type TargetStatus string

const (
	TargetStatusNew         TargetStatus = ""
	TargetStatusDraft       TargetStatus = "draft"
	TargetStatusTranslated  TargetStatus = "translated"
	TargetStatusEstablished TargetStatus = "established"
)

// TargetStatusLadder is the lifecycle order, lowest to highest. Membership and
// order define "at least this status" coverage (used by ship gates). New ("") is
// not listed: it means "no committed status yet" and sits below every rung.
func TargetStatusLadder() []TargetStatus {
	return []TargetStatus{
		TargetStatusDraft,
		TargetStatusTranslated,
		TargetStatusEstablished,
	}
}

// Rank returns the 0-based position of s on the ladder, or -1 for New ("") or an
// unknown status. A higher rank is a more advanced lifecycle state.
func (s TargetStatus) Rank() int {
	for i, t := range TargetStatusLadder() {
		if t == s {
			return i
		}
	}
	return -1
}

// Origin records how content was produced, and under what context. On a
// derived edition it records how the committed translation was made; on the
// edition a block was read in it records how a *recognized* source was
// extracted (ocr, asr). Source and target provenance are the same record on
// two editions of the Block.
//
// The Kind/Engine/Tool/Reference/Timestamp/Confidence group answers *how* it was
// made. The Profile group answers *what governed it*: which named context was in
// force at the moment of production. That second half cannot be reconstructed
// after the fact: a profile is edited in place and a timestamp is only a proxy
// for it, one that breaks for imported content and for anything produced while a
// pilot shadowed a stream. So it is recorded at production time or approximated
// forever.
type Origin struct {
	Kind      string `json:"kind,omitempty"`      // human | agent | memory | mt | ai | ocr | asr
	Engine    string `json:"engine,omitempty"`    // MT/AI/OCR/ASR engine name
	Tool      string `json:"tool,omitempty"`      // tool id that produced it
	Reference string `json:"reference,omitempty"` // batch id, content-memory entry, etc.
	Timestamp string `json:"timestamp,omitempty"` // RFC 3339
	// Confidence is the recognizer's confidence in [0,1] for content produced by
	// extraction (ocr, asr); 0 = unset/not applicable. A confidence-gated
	// refinement step reads this to decide which units to re-examine.
	Confidence float64 `json:"confidence,omitempty"`
	// Profile identifies the context profile that governed production, and
	// ProfileVersion pins the revision of it that was in force. Both are opaque
	// to the model: the producer stamps whatever its resolver handed it, and
	// nothing here parses them. Empty when the producer resolved no profile:
	// an ad-hoc run, or a tool that takes no context (pseudo-translation).
	Profile        string `json:"profile,omitempty"`
	ProfileVersion string `json:"profile_version,omitempty"`
	// ContextFingerprint is a content hash of the governing context as it
	// actually reached the producer: the rendered voice guidance and the
	// terminology it was given. It exists because Profile/ProfileVersion pin
	// only half of that: terminology reaches a producer separately from the
	// profile and carries no version of its own, so a profile stamp alone
	// cannot tell whether the terms have moved since.
	//
	// It answers "have the governing inputs changed since this was produced?"
	// It is a change detector, not a snapshot: it cannot reconstruct what the
	// context was, only tell you this target no longer matches it.
	//
	// Deliberately NOT the engine's config fingerprint. That one also covers
	// provider, model and prompt wording, so swapping models would move it and
	// destroy its meaning as a statement about governance. Empty when no
	// context governed production at all.
	ContextFingerprint string `json:"context_fingerprint,omitempty"`
	// PromptContract is the version of the translate prompt's contract an AI
	// target was made under (prompt.TranslateContract). A later contract asks
	// the model for something different, so a target made under an older one
	// is offered for translating again. Zero for any other kind of target, and
	// for an AI target recorded before contracts were stamped, which was made
	// under contract 1.
	PromptContract int `json:"prompt_contract,omitempty"`
	// VoiceLocale is the language that the governing context was resolved for
	// when the target was made, so what the voice profile sets for the language
	// is in it. It is empty for a target that an engine made without a profile,
	// and for one recorded by a kapi that left out what a profile sets for a
	// language. Such a target is judged by the voice without it
	// (profile.Stamp.Governs).
	VoiceLocale LocaleID `json:"voice_locale,omitempty"`
}

// Origin Kind values. The translation kinds (human, tm, mt, ai) describe how a
// derived edition was produced; the extraction kinds (ocr, asr) describe how a recognized
// source was produced. OriginLLMRefined is a derived extraction kind: a recognized
// source (ocr/asr) that a multimodal LLM re-read and rewrote (media-refine), the
// least-verified recognition tier, distinguished so refined units are queryable
// without parsing the Engine string. The original recognizer's engine is
// preserved in Origin.Engine; the refining tool/provider lives in Tool/Reference.
const (
	OriginHuman = "human"
	// OriginAgent is content an agent wrote through kapi's agent surfaces: an
	// AI working for a person, named in Engine, its session in Reference.
	OriginAgent      = "agent"
	OriginMemory     = "memory"
	OriginMT         = "mt"
	OriginAI         = "ai"
	OriginOCR        = "ocr"
	OriginASR        = "asr"
	OriginLLMRefined = "llm-refined"
)

// IsRecognized reports whether an Origin Kind denotes machine-recognized source
// content (ocr, asr, or an llm-refined recognition): content a review/refine
// tier treats as provisional, as opposed to losslessly parsed or human-authored
// source.
func IsRecognized(kind string) bool {
	switch kind {
	case OriginOCR, OriginASR, OriginLLMRefined:
		return true
	default:
		return false
	}
}

// AnnoSourceOrigin is the block-scoped annotation key carrying a Block's source
// *Origin: how its source content was produced when it was extracted rather
// than parsed (the source-side counterpart of a derived edition's Origin).
// Absent for content read losslessly from a text format.
const AnnoSourceOrigin = "source-origin"

// TypeName implements Payload, so an *Origin can ride the block annotation map as
// the source-provenance facet.
func (*Origin) TypeName() string { return AnnoSourceOrigin }

// SourceOrigin returns the block's source Origin (recognition provenance), or
// (nil, false) for content that was parsed rather than recognized.
func (b *Block) SourceOrigin() (*Origin, bool) {
	return AnnoAs[*Origin](b, AnnoSourceOrigin)
}

// SetSourceOrigin stores the block's source Origin.
func (b *Block) SetSourceOrigin(o *Origin) { b.SetAnno(AnnoSourceOrigin, o) }
