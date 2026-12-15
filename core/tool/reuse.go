package tool

import (
	"context"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
)

// StoredTargetReuser is a producer that serves a target the project block store
// already holds instead of producing one again, and can say, for one block,
// whether it would.
//
// The decision rests on three anchors the producer computes for itself: the
// source wording, its own configuration fingerprint (engine, model, prompt, and
// whatever reference material the block's prompt carries) and the governing
// context fingerprint. Only the producer knows the middle one, because it is
// assembled from the configuration the producer was built with, so the question
// is asked of the producer rather than reconstructed beside it. A run asks it
// on every block before calling out, and `kapi up --plan` asks it of a producer
// built the way the run builds one, so the two cannot answer differently.
type StoredTargetReuser interface {
	// ReusesStoredTarget reports whether the producer would serve stored for b
	// rather than produce a new target. It reads nothing but the block's source
	// side and the producer's own configuration, and calls no provider.
	ReusesStoredTarget(ctx context.Context, b *model.Block, stored blockstore.TargetOverlay) bool
}

// OlderPrompt is what a drafting step does with a stored AI translation made
// with an older prompt contract: one that answers the block under the
// configuration and governing context in force, made when the prompt asked
// the model for something else.
type OlderPrompt string

const (
	// OlderPromptKeep serves it, and stamps it with the current contract so
	// the question comes up once per contract. A step handed no policy keeps.
	OlderPromptKeep OlderPrompt = "keep"
	// OlderPromptRedraft translates the block again.
	OlderPromptRedraft OlderPrompt = "redraft"
)

// OlderPromptKey is the step-config key a host hands a drafting step its
// OlderPrompt under. The value is typed, so a recipe cannot set it.
const OlderPromptKey = "older_prompt"

// OlderPromptReuser is a producer that can say, for one block, whether its
// stored target was made with an older prompt contract and would serve if it
// were kept. The plan asks it, to report what translating them again costs.
type OlderPromptReuser interface {
	// OlderPromptContract returns the prompt contract the stored target was
	// made under, when that contract is older than the producer's and the
	// target would serve under OlderPromptKeep.
	OlderPromptContract(ctx context.Context, b *model.Block, stored blockstore.TargetOverlay) (contract int, ok bool)
}
