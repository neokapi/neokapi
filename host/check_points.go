package host

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/ignore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms"
)

// atPoint is the governance a check holds blocks to at one point.
type atPoint struct {
	// point is where the project resolved it, nil outside a project.
	point        *check.Point
	profile      *profile.VoiceProfile
	voiceContext check.VoiceContext
	terms        terms.Terminology
	// context is what the project's context operations add here: rules a person
	// widened to the whole workspace, which bind, and candidates nobody has
	// decided on, which only report (core/contextop).
	context contextop.Resolution
	// keep is the renames held elsewhere that leave the old wording correct
	// here, as rules against the new wording (checkTerms.keepAt).
	keep []profile.TermRuleSet
	// coordinates are the point's coordinates, which an established rule's
	// scope is matched against when a check counts its uses.
	coordinates map[string]string
	// constraints are the length and modality constraints in force at the
	// point (project.ResolvedGovernance.Constraints). A point for a file's
	// comments carries none.
	constraints constraint.Constraint
}

// fileGovernance is what one file's blocks are held to: the governance at the
// file's own point, at the point its comments sit at, and at each point a
// selector of the file's content item places some of its blocks at.
type fileGovernance struct {
	content  atPoint
	comments atPoint
	placed   []placedAt
	entries  []project.BlockEntry
	// wording is the project's `defaults.wording`.
	wording project.WordingDefaults
}

// placedAt is the governance at one point a content item's selectors place
// blocks at, and which blocks sit there.
type placedAt struct {
	at    atPoint
	place project.BlockPlacement
}

// apart reports that the file's comments sit at a point of their own.
func (g fileGovernance) apart() bool {
	a, b := g.content.point, g.comments.point
	if a == nil || b == nil {
		return false
	}
	return a.Profile != b.Profile || a.Channel != b.Channel
}

// governFile resolves the governance at both of a file's points. voice is nil
// when the invocation named a profile, and fixed then carries that profile to
// both points. vocab is nil when the caller supplied terms in fixed, which then
// govern both points too.
func (a *App) governFile(ctx context.Context, voice *checkVoice, vocab *checkTerms, file string, fixed atPoint) (fileGovernance, error) {
	var g fileGovernance
	// The file's point is resolved once per project root: resolving it reads
	// the project's ignore rules from disk, and both halves ask for it at both
	// of the file's points.
	points := map[string]project.GovernancePoint{}
	var paths *runPaths
	switch {
	case vocab != nil:
		paths = &vocab.paths
	case voice != nil:
		paths = &voice.paths
	}
	pointIn := func(root string, comments bool) project.GovernancePoint {
		point, ok := points[root]
		if !ok {
			point = a.governancePointIn(paths, root, file)
			points[root] = point
		}
		point.Comments = comments
		return point
	}
	// resolveAt resolves the governance at the file's point for its content or
	// its comments, placed by place when it is set.
	resolveAt := func(comments bool, place *project.BlockPlacement) (atPoint, error) {
		at := fixed
		var err error
		pointOf := func(root string) project.GovernancePoint {
			point := pointIn(root, comments)
			if place != nil {
				point = place.At(point)
			}
			return point
		}
		if voice != nil {
			at.profile, at.voiceContext, err = voice.at(ctx, pointOf(voice.root))
			if err != nil {
				return atPoint{}, err
			}
		}
		if vocab.governs() {
			point := pointOf(vocab.root)
			if at.terms, err = vocab.forPoint(ctx, point, file); err != nil {
				return atPoint{}, err
			}
			rc, err := vocab.resolve(point)
			if err != nil {
				return atPoint{}, err
			}
			// Outside a project the named store governs and no point does.
			if rc != nil {
				at.point = &check.Point{Profile: rc.Profile, Channel: rc.Channel}
				at.constraints = rc.Constraints
			}
			if at.context, err = vocab.contextAt(point); err != nil {
				return atPoint{}, err
			}
			if !comments {
				if at.keep, err = vocab.keepAt(point); err != nil {
					return atPoint{}, err
				}
			}
			if at.coordinates, err = vocab.coordinatesAt(point); err != nil {
				return atPoint{}, err
			}
		}
		return at, nil
	}
	var err error
	if g.content, err = resolveAt(false, nil); err != nil {
		return fileGovernance{}, err
	}
	if g.comments, err = resolveAt(true, nil); err != nil {
		return fileGovernance{}, err
	}
	// A selector of the file's content item may place some of its blocks at
	// points of their own. Only a project places blocks, so a run that named
	// its terms or its profile resolves none.
	var proj *project.KapiProject
	root := ""
	switch {
	case vocab != nil && vocab.proj != nil:
		g.wording = vocab.proj.Defaults.Wording
	case voice != nil && voice.proj != nil:
		g.wording = voice.proj.Defaults.Wording
	}
	switch {
	case vocab != nil && vocab.proj != nil:
		proj, root = vocab.proj, vocab.root
	case voice != nil && voice.proj != nil && voice.fixed == nil:
		proj, root = voice.proj, voice.root
	}
	if proj != nil {
		for _, place := range proj.BlockPlacements(pointIn(root, false)) {
			at, err := resolveAt(false, &place)
			if err != nil {
				return fileGovernance{}, err
			}
			if at.point == nil {
				rc, err := proj.ResolveGovernanceFor(place.At(pointIn(root, false)))
				if err != nil {
					return fileGovernance{}, err
				}
				at.point = &check.Point{Profile: rc.Profile, Channel: rc.Channel}
				at.constraints = rc.Constraints
			}
			g.placed = append(g.placed, placedAt{at: at, place: place})
		}
		g.entries = proj.BlockEntries(pointIn(root, false))
	}
	if g.apart() {
		g.comments.point.Comments = true
	}
	return g, nil
}

// govern holds the options to the governance resolved for one file: the file's
// own point, and the comments' point when they sit apart.
func (o checkRunOptions) govern(g fileGovernance) checkRunOptions {
	o.profile, o.voiceContext, o.terms, o.point = g.content.profile, g.content.voiceContext, g.content.terms, g.content.point
	o.context = g.content.context
	o.keep = g.content.keep
	o.constraints = g.content.constraints
	o.comments = nil
	if g.apart() {
		comments := g.comments
		o.comments = &comments
	}
	o.placed = g.placed
	o.entries = g.entries
	o.wording = g.wording
	o.coordinates = g.content.coordinates
	return o
}

// here is the governance at the file's own point.
func (o checkRunOptions) here() atPoint {
	return atPoint{point: o.point, profile: o.profile, voiceContext: o.voiceContext, terms: o.terms, context: o.context, keep: o.keep,
		constraints: o.constraints, coordinates: o.coordinates}
}

// pointGroup is the blocks of one file held to one point.
type pointGroup struct {
	blocks []*model.Block
	// doc is the document the group's document-scope rules read.
	doc []*model.Block
	at  atPoint
	// apart reports that the file's comments sit at a point of their own, so
	// the file has a group for each point.
	apart bool
}

// pointGroups divides a file's blocks by the point each is checked at. A file
// whose comments share its point is one group. Otherwise the comments form one
// group and the other content another, and a group holding no block is left
// out.
//
// A block a selector places sits in the group of each point it is placed at
// instead of the file's own, so a block placed at two points is checked under
// both, and a finding of each names its point.
func (o checkRunOptions) pointGroups(blocks, doc []*model.Block) []pointGroup {
	if o.comments == nil && len(o.placed) == 0 {
		return []pointGroup{{blocks: blocks, doc: doc, at: o.here()}}
	}
	content, comments := splitCommentBlocks(blocks)
	contentDoc, commentsDoc := splitCommentBlocks(doc)
	if o.comments == nil {
		content, comments = blocks, nil
		contentDoc = doc
	}
	var groups []pointGroup
	// A block placed at the file's own point is checked in the file's group.
	own := content
	if len(o.placed) > 0 {
		own = nil
		for _, b := range content {
			if !o.isPlaced(b) || o.placedAtOwnPoint(b) {
				own = append(own, b)
			}
		}
	}
	if len(own) > 0 {
		groups = append(groups, pointGroup{blocks: own, doc: contentDoc, at: o.here(), apart: true})
	}
	for _, p := range o.placed {
		if sameAt(p.at, o.here()) {
			continue
		}
		var at []*model.Block
		for _, b := range content {
			if p.place.Matches(constraint.BlockOf(b)) {
				at = append(at, b)
			}
		}
		if len(at) > 0 {
			groups = append(groups, pointGroup{blocks: at, doc: at, at: p.at, apart: true})
		}
	}
	if len(comments) > 0 {
		groups = append(groups, pointGroup{blocks: comments, doc: commentsDoc, at: *o.comments, apart: true})
	}
	return groups
}

// samePoint reports whether two points name the same profile and channel.
func samePoint(a, b *check.Point) bool {
	return a != nil && b != nil && a.Profile == b.Profile && a.Channel == b.Channel
}

// sameAt reports whether two resolved points are one: the same profile and
// channel, at the same coordinates. A block entry can place blocks at
// coordinates of their own on the file's channel.
func sameAt(a, b atPoint) bool {
	return samePoint(a.point, b.point) && maps.Equal(a.coordinates, b.coordinates)
}

// placedAtOwnPoint reports whether a selector places b at the file's own
// point, among others.
func (o checkRunOptions) placedAtOwnPoint(b *model.Block) bool {
	for _, p := range o.placed {
		if p.place.Matches(constraint.BlockOf(b)) && sameAt(p.at, o.here()) {
			return true
		}
	}
	return false
}

// isPlaced reports whether a selector places b at a point of its own.
func (o checkRunOptions) isPlaced(b *model.Block) bool {
	if comment.IsBlock(b) {
		return false
	}
	for _, p := range o.placed {
		if p.place.Matches(constraint.BlockOf(b)) {
			return true
		}
	}
	return false
}

// pointOf returns the point a block is checked at. A block placed at several
// points is reported at the first, for a finding no point's group produced.
func (o checkRunOptions) pointOf(b *model.Block) *check.Point {
	if o.comments != nil && comment.IsBlock(b) {
		return o.comments.point
	}
	if !comment.IsBlock(b) {
		for _, p := range o.placed {
			if p.place.Matches(constraint.BlockOf(b)) {
				return p.at.point
			}
		}
	}
	return o.point
}

// stampPoints gives each diagnostic that has no point the point of the block
// it sits in, or the file's own point when it sits in none of blocks.
func (o checkRunOptions) stampPoints(diags []check.Diagnostic, blocks []*model.Block) {
	byKey := make(map[string]*check.Point, len(blocks))
	for _, b := range blocks {
		byKey[blockKey(b)] = o.pointOf(b)
	}
	for i := range diags {
		if diags[i].Point != nil {
			continue
		}
		point := o.point
		if p, ok := byKey[diags[i].Location.Block]; ok && diags[i].Location.Block != "" {
			point = p
		}
		diags[i].Point = clonePoint(point)
	}
}

// recordContexts records the guidance applied to one file's blocks: the file's
// own point for its other content, the comments' point for its comments when
// they sit apart, and each point a selector places blocks at. A point that holds none of blocks is not recorded,
// unless it is the file's only one.
func (e *checkExecution) recordContexts(file, destination string, opts checkRunOptions, blocks []*model.Block) {
	content, comments := splitCommentBlocks(blocks)
	e.recordContextsFor(file, destination, opts, len(content) > 0, len(comments) > 0)
}

// recordContextsFor is recordContexts for a file whose blocks are known only
// by whether any of them is content (hasContent) and any a comment
// (hasComments), as a file the check cache replays is.
func (e *checkExecution) recordContextsFor(file, destination string, opts checkRunOptions, hasContent, hasComments bool) {
	if e == nil {
		return
	}
	if opts.comments == nil || hasContent || !hasComments {
		e.recordContext(file, destination, opts)
	}
	if opts.comments != nil && hasComments {
		at := opts
		at.profile, at.voiceContext, at.terms, at.point = opts.comments.profile, opts.comments.voiceContext, opts.comments.terms, opts.comments.point
		at.context = opts.comments.context
		at.keep = opts.comments.keep
		at.comments = nil
		e.recordContext(file, destination, at)
	}
	if hasContent {
		for _, p := range opts.placed {
			if samePoint(p.at.point, opts.point) {
				continue
			}
			at := opts
			at.profile, at.voiceContext, at.terms, at.point = p.at.profile, p.at.voiceContext, p.at.terms, p.at.point
			at.context, at.keep, at.comments, at.placed = p.at.context, p.at.keep, nil, nil
			e.recordContext(file, destination, at)
		}
	}
}

// splitCommentBlocks separates the blocks a comment layer built from the rest,
// keeping each group in its order.
func splitCommentBlocks(blocks []*model.Block) (content, comments []*model.Block) {
	for _, b := range blocks {
		if comment.IsBlock(b) {
			comments = append(comments, b)
		} else {
			content = append(content, b)
		}
	}
	return content, comments
}

func clonePoint(p *check.Point) *check.Point {
	if p == nil {
		return nil
	}
	c := *p
	return &c
}

// analyzerCount is how many analyzers the execution has recorded.
func (e *checkExecution) analyzerCount() int {
	if e == nil {
		return 0
	}
	return len(e.Analyzers)
}

// pointAnalyzers sets point on the analyzers recorded since from.
func (e *checkExecution) pointAnalyzers(from int, point *check.Point) {
	if e == nil || point == nil {
		return
	}
	for i := from; i < len(e.Analyzers); i++ {
		e.Analyzers[i].Point = clonePoint(point)
	}
}

// RulePointsVoiceConflict is the finding for a block that selectors place at
// points binding different voice profiles. It reports and never fails: the
// block is checked under each point's voice, and a person decides which
// wording serves them all.
const RulePointsVoiceConflict = "voice.points-conflict"

// voiceConflicts reports each block placed at points that bind different
// voice profiles. The check holds the block to every one of them, and this
// finding says why its findings may disagree.
func (o checkRunOptions) voiceConflicts(blocks []*model.Block, file string) []check.Diagnostic {
	if len(o.placed) < 2 {
		return nil
	}
	var out []check.Diagnostic
	for _, b := range blocks {
		if comment.IsBlock(b) {
			continue
		}
		var points, voices []string
		for _, p := range o.placed {
			if !p.place.Matches(constraint.BlockOf(b)) {
				continue
			}
			points = append(points, p.place.Channel)
			name := "no voice profile"
			if p.at.profile != nil {
				name = p.at.profile.Name
			}
			voices = append(voices, name)
		}
		if len(slices.Compact(slices.Sorted(slices.Values(voices)))) < 2 {
			continue
		}
		var at []string
		for i := range points {
			at = append(at, fmt.Sprintf("%s (%s)", points[i], voices[i]))
		}
		out = append(out, check.Diagnostic{
			Rule:     RulePointsVoiceConflict,
			Check:    "voice",
			Message:  fmt.Sprintf("The block sits at points that bind different voice profiles: %s. It is checked under each.", strings.Join(at, ", ")),
			Location: check.Location{File: DisplayName(file), Block: blockKey(b)},
			Metadata: map[string]string{"points": strings.Join(points, ",")},
		})
	}
	return out
}

// RuleBlockEntryUnmatched is the finding for a block entry of a file's
// context file that matches no block of the file. Such an entry states
// nothing, and the usual cause is a misspelt key or signal, a key the file no
// longer holds, or a reader that does not record the signal. It reports and
// never fails.
const RuleBlockEntryUnmatched = "context.block-entry-unmatched"

// unmatchedEntries reports each block entry of the file's context file that
// matches no block of the file.
func (o checkRunOptions) unmatchedEntries(blocks []*model.Block, file string) []check.Diagnostic {
	var out []check.Diagnostic
	for _, e := range o.entries {
		if slices.ContainsFunc(blocks, func(b *model.Block) bool { return e.Rule.Matches(constraint.BlockOf(b)) }) {
			continue
		}
		out = append(out, check.Diagnostic{
			Rule:     RuleBlockEntryUnmatched,
			Check:    check.FamilyHygiene,
			Message:  fmt.Sprintf("%s matches no block in the file (%s), so it states nothing. Check its keys and signals.", e.Field, e.Rule.Describe()),
			Location: check.Location{File: DisplayName(file)},
			Metadata: map[string]string{"entry": e.Field},
		})
	}
	return out
}

// RuleContextFileUnused is the finding for a context file that describes no
// content: a folder's whose folder holds no file of any collection, or a
// file's whose file no collection claims. It is most often left behind when
// content moved. It reports and never fails.
const RuleContextFileUnused = "context.file-unused"

// RuleContextFileInvalid is the finding for a context file away from every
// collection that does not read: one the recipe would refuse to load if it
// sat beside content. It fails, so a broken file is fixed before content
// moves next to it.
const RuleContextFileInvalid = "context.file-invalid"

// unusedContextFiles reports the project's context files that describe none
// of files, the content a check of the whole project read.
func (a *App) unusedContextFiles(cmd Command, files []string) []check.Diagnostic {
	recipe, err := ResolveProjectPath(cmd)
	if err != nil || recipe == "" {
		return nil
	}
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil
	}
	root := filepath.Dir(recipe)
	rels := make([]string, 0, len(files))
	for _, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			continue
		}
		if rel, ok := projectRelPath(root, abs); ok {
			rels = append(rels, rel)
		}
	}
	unused := proj.UnusedContextFiles(rels)
	// A context file away from every collection's directories is never read
	// with the recipe, and describes nothing either. It is read here, so one
	// that would not load is reported with what is wrong with it.
	invalid := map[string]error{}
	if r, err := os.OpenRoot(root); err == nil {
		ig := ignore.ForProjectDir(root)
		_ = fs.WalkDir(r.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			switch {
			case err != nil || name == ".":
				return nil //nolint:nilerr // an unreadable entry holds no context file
			case d.IsDir():
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || ig.Match(name, true) {
					return fs.SkipDir
				}
			case project.IsContextFileName(d.Name()):
				if _, read := proj.ContextFiles[name]; !read {
					unused = append(unused, name)
					if err := strayContextFile(proj, r, name); err != nil {
						invalid[name] = err
					}
				}
			}
			return nil
		})
		r.Close()
	}
	slices.Sort(unused)
	var out []check.Diagnostic
	for _, name := range unused {
		if err := invalid[name]; err != nil {
			out = append(out, check.Diagnostic{
				Rule:     RuleContextFileInvalid,
				Check:    check.FamilyHygiene,
				Fails:    true,
				Message:  err.Error(),
				Location: check.Location{File: name},
			})
		}
		out = append(out, check.Diagnostic{
			Rule:     RuleContextFileUnused,
			Check:    check.FamilyHygiene,
			Message:  name + " describes no content: no collection reads a file it applies to. Move it beside the content it describes, or remove it.",
			Location: check.Location{File: name},
		})
	}
	return out
}

// strayContextFile reads and checks the context file name, which the recipe
// did not load, as loading would: its keys, then its facts against the
// recipe.
func strayContextFile(proj *project.KapiProject, r *os.Root, name string) error {
	data, err := r.ReadFile(name)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	cf, err := project.ParseContextFile(name, data)
	if err != nil {
		return err
	}
	return proj.ValidateContextFile(name, cf)
}
