package contextnav

import (
	"context"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// ConstraintResolver resolves the length and modality constraint that binds at
// a file's point, in its collection, at an instant (the coordinates and governance AD): the surface and its
// guidance, the allowance per language and any hard limit.
type ConstraintResolver interface {
	ConstraintAt(collection, document string, at time.Time) (constraint.Constraint, error)
}

// RecipeConstraints resolves constraints through a recipe's governance, with
// the context store's surface profiles and allowance attached
// (project.KapiProject.UseContextAssets). Both venues resolve through it: a
// checkout over its recipe, a hosted venue over the governance document a
// push carried and the surface writes its operation log holds.
type RecipeConstraints struct {
	Project *project.KapiProject
}

// ConstraintAt implements ConstraintResolver.
func (r RecipeConstraints) ConstraintAt(collection, document string, at time.Time) (constraint.Constraint, error) {
	if r.Project == nil {
		return constraint.Constraint{}, nil
	}
	rc, err := r.Project.ResolveGovernanceFor(project.GovernancePoint{Collection: collection, Path: document, At: at})
	if err != nil || rc == nil {
		return constraint.Constraint{}, err
	}
	return rc.Constraints, nil
}

// BlockLimit is one edition of a block measured against the limit it is held
// to in its language: the hard limit and the surface's guidance
// (constraint.Limit), what the text counts, and whether it runs over.
type BlockLimit struct {
	// Locale is the edition's language, as BlockContent names it.
	Locale string           `json:"locale,omitempty"`
	Limit  constraint.Limit `json:"limit"`
	Chars  int              `json:"chars"`
	Lines  int              `json:"lines"`
	Words  int              `json:"words"`
	// Over is set when the text runs past a hard limit, OverGuidance when it
	// runs past the surface's guidance only.
	Over         bool `json:"over,omitempty"`
	OverGuidance bool `json:"over_guidance,omitempty"`
	// Fails is set when an overrun fails a check: always past a hard limit,
	// and past guidance a person marked `fails: true`.
	Fails bool `json:"fails,omitempty"`
}

// limitsOf measures each edition of a block against the constraint at its
// place, the way `kapi check` holds it (check.LengthLimits): the point's
// constraint with the slot kind read from the block's key, the source with no
// allowance and each translation with its language's. A comment block is held
// to nothing.
func (n *nav) limitsOf(b *blockstore.Block, collection string, ans *NeighboursAnswer) error {
	if n.src.Constraints == nil {
		n.note("%s does not resolve limits here: it holds no governance for this project.", capitalize(n.src.venue()))
		return nil
	}
	if string(b.Type) == comment.BlockType {
		return nil
	}
	point, err := n.src.Constraints.ConstraintAt(collection, b.Properties.File, n.src.At)
	if err != nil {
		return fmt.Errorf("contextnav: resolve the limit of block %s: %w", b.Hash, err)
	}
	// A stored block carries no reader properties, so only key selectors
	// apply here; a signal selector needs the block its reader produced.
	c := constraint.Resolve(point, constraint.Constraint{}, constraint.BlockRef{Key: b.ID})
	if !c.Measures() {
		n.note("No limit binds at this block's place.")
		return nil
	}
	src, _ := b.Edition(kbf.SourceEdition)
	ans.Limits = append(ans.Limits, measure(string(n.src.SourceLocale), c.For(""), src))
	for _, key := range b.TargetKeys() {
		e, _ := b.Edition(key)
		ek, err := model.ParseEditionKey(key)
		lang := key
		if err == nil {
			lang = string(ek.Locale)
		}
		ans.Limits = append(ans.Limits, measure(key, c.For(lang), e))
	}
	return nil
}

func measure(locale string, l constraint.Limit, e kbf.Edition) BlockLimit {
	text := model.FlattenRuns(e.Runs)
	chars, lines := constraint.Count(text)
	out := BlockLimit{Locale: locale, Limit: l, Chars: chars, Lines: lines, Words: model.CountWords(text)}
	for _, v := range l.Exceeds(text) {
		if v.Guidance {
			out.OverGuidance = true
		} else {
			out.Over = true
		}
		out.Fails = out.Fails || v.Fails
	}
	return out
}

// FileOverLimit counts the blocks of one file whose source runs past a limit,
// as the venue last checked the file.
type FileOverLimit struct {
	Collection string
	Document   string
	Blocks     int
}

// OverLimitIndex counts the blocks over a limit per file in one query, from
// the venue's last check of each file. Files the venue has not checked are
// left out.
type OverLimitIndex interface {
	FileOverLimits(ctx context.Context) ([]FileOverLimit, error)
}
