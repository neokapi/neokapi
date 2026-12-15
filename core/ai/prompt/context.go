package prompt

import "context"

// Prompt IDs. A rendered prompt carries its ID so a call can be identified
// without inspecting its text. Every LLM call kapi makes on a user's behalf
// carries one, so --explain can name it and the prompt reference can enumerate
// it, an unlabelled call would be an undocumented use of someone's content.
const (
	IDTranslateSingle = "translate.single"
	IDTranslateBatch  = "translate.batch"
	IDVoiceCheck      = "voice.check"
	IDVoiceInfer      = "voice.infer"
	IDTermForms       = "term.forms"
	IDTermTranslate   = "term.translate"
	IDAxisDiscover    = "axis.discover"
	IDEntityExtract   = "entity.extract"
	IDTermExtract     = "term.extract"
	IDQualityCheck    = "quality.check"
	IDReview          = "review"
	IDSegment         = "segment"

	// media-refine sends a different prompt per modality, and each ships a
	// different kind of the user's data, a cropped image, a speech clip, a video
	// frame. One "media.refine" ID would hide that distinction from --explain and
	// from the reference, which is precisely the distinction a user cares about.
	IDMediaRefineImage = "media.refine.image"
	IDMediaRefineAudio = "media.refine.audio"
	IDMediaRefineVideo = "media.refine.video"
)

// IDs returns every prompt ID kapi ships, in a stable order. The prompt
// reference is generated from it, so a new prompt appears in the docs by
// existing rather than by someone remembering to write it up.
func IDs() []string {
	return []string{
		IDTranslateSingle,
		IDTranslateBatch,
		IDVoiceCheck,
		IDVoiceInfer,
		IDTermForms,
		IDTermTranslate,
		IDAxisDiscover,
		IDQualityCheck,
		IDReview,
		IDTermExtract,
		IDEntityExtract,
		IDMediaRefineImage,
		IDMediaRefineAudio,
		IDMediaRefineVideo,
		IDSegment,
	}
}

// For builds metadata for a prompt that does not (yet) render through a typed
// builder. Params are optional structured inputs a consumer may need.
func For(id string, params map[string]string) Meta {
	return Meta{ID: id, Version: Version, Params: params}
}

// WithID attaches metadata for a prompt with no structured params, the common
// case for the prompts still built inline at their call site.
func WithID(ctx context.Context, id string) context.Context {
	return WithMeta(ctx, For(id, nil))
}

// CorpusDelimiter separates a prompt's instructions from a bulk corpus appended
// after it. It is a declared part of the prompt contract, the demo provider
// locates the corpus by it, rather than incidental wording, so it must not be
// changed casually.
const CorpusDelimiter = "\nCorpus:\n"

// Meta describes what a call is doing, independent of the prompt's wording.
//
// Consumers read a call's intent here rather than parsing the prompt text. The
// demo provider reads the target locale and rejected drafts from it, and the
// --explain recorder labels captured calls with it.
type Meta struct {
	// ID identifies the prompt, e.g. IDTranslateSingle.
	ID string
	// Version is the prompt revision that rendered the call (see Version).
	Version string
	// Params carries the structured inputs a consumer may need, for translate,
	// "source_locale" and "target_locale".
	Params map[string]string
	// PreferredTerms is the term map the prompt pins, source term to the
	// rendering the translation must use: the same map the prompt renders as its
	// terminology section. The demo provider applies it so its drafts carry the
	// project's terms the way a model given the prompt is asked to.
	PreferredTerms map[string]string
	// DoNotTranslate is the terms the prompt tells the model to keep exactly as
	// written: the list the prompt renders as its do-not-translate section. The
	// pseudo-ai provider keeps them, as a model given the prompt is asked to.
	DoNotTranslate []string
	// RejectedDrafts are the wordings of earlier drafts of the block a
	// reviewer rejected, which the prompt tells the model not to return. The
	// demo provider avoids them so its redraft differs the way a model's is
	// asked to.
	RejectedDrafts []string
}

// Param returns a parameter, or "" when absent.
func (m Meta) Param(key string) string { return m.Params[key] }

type metaKey struct{}

// WithMeta attaches prompt metadata to ctx. Every prompt-rendering call site
// should do this, so providers and the prompt recorder see structured intent
// alongside the rendered messages.
func WithMeta(ctx context.Context, m Meta) context.Context {
	return context.WithValue(ctx, metaKey{}, m)
}

// MetaFrom returns the prompt metadata attached to ctx, if any.
func MetaFrom(ctx context.Context) (Meta, bool) {
	m, ok := ctx.Value(metaKey{}).(Meta)
	return m, ok
}

// Meta describes this translate call.
func (t Translate) Meta(id string) Meta {
	return Meta{
		ID:      id,
		Version: Version,
		Params: map[string]string{
			"source_locale": string(t.SourceLocale),
			"target_locale": string(t.TargetLocale),
		},
		PreferredTerms: t.PreferredTerms,
		DoNotTranslate: keepVerbatimList(t.DoNotTranslate),
	}
}
