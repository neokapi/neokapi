package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/tool"
)

// A re-draft drafts one block again into one language, at a person's request.
//
// It is the convergence run narrowed to one pass over the block's file in that
// language. The drafting step drafts the block with what governs it now, its
// prior version and any reviewer feedback; recycling and kept drafts do not
// answer it, and no other block costs a provider call
// (tool.ReviewFeedbackGrant). The draft waits for review, and the edit is
// recorded with the origin flow:redraft. The server's re-draft route takes
// the same two ways of naming the block.

// redraftFlowName names a re-draft's pass in its events and in the record of
// the edit it writes.
const redraftFlowName = "redraft"

// RedraftRequest names the block to draft again and the language: a decision
// (document|unit|variant, which names all three), or a block by its content
// key with the language, and the file when the key alone is ambiguous.
type RedraftRequest struct {
	Decision string
	Block    string
	Document string
	Locale   string
	// Local drafts on this machine in a project whose recipe declares a
	// server. Without it such a project is refused, since the draft would not
	// reach the server until the next push.
	Local bool
	// RunConfig is the run's explicit AI settings (provider, credential,
	// model), as `kapi up --provider` gives them (RunFlagToolConfig).
	RunConfig map[string]any
}

// RedraftResult is the draft a re-draft made.
type RedraftResult struct {
	// Document is the project-relative source file, Unit the block's key in
	// it, and Locale the language drafted.
	Document string `json:"document"`
	Unit     string `json:"unit"`
	Locale   string `json:"locale"`
	// Target is the new draft, with inline codes as placeholders.
	Target string `json:"target"`
	// Status is the draft's rung on the target ladder: draft until a person
	// reviews it.
	Status string `json:"status"`
	// Producer is what drafted it (ai or mt) and Engine the model or engine.
	Producer string `json:"producer"`
	Engine   string `json:"engine,omitempty"`
	// Flow is the origin the edit is recorded under, without its flow:
	// prefix.
	Flow string `json:"flow"`
}

// FormatText renders the result for a person.
func (r RedraftResult) FormatText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "Drafted %s in %s again for %s. The draft waits for review.\n  %s\n",
		r.Unit, r.Document, r.Locale, r.Target)
	return err
}

// redraftUnit is the one unit a convergence run drafts again
// (ConvergeOptions.redraft).
type redraftUnit struct {
	// Document is the project-relative source path, Unit the unit's key.
	Document string
	Unit     string
	Locale   model.LocaleID
	// source is the absolute source path.
	source string

	// over is the translation the file had when somebody asked for the draft.
	over askedOver

	mu      sync.Mutex
	drafted *redraftedTarget
}

func newRedraftUnit(root, document, unit string, loc model.LocaleID) (*redraftUnit, error) {
	abs, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(document)))
	if err != nil {
		return nil, err
	}
	return &redraftUnit{Document: document, Unit: unit, Locale: loc, source: abs}, nil
}

// narrowSources keeps the unit's file among the run's sources.
func (r *redraftUnit) narrowSources(sources []string) ([]string, error) {
	for _, s := range sources {
		if abs, err := filepath.Abs(s); err == nil && abs == r.source {
			return []string{s}, nil
		}
	}
	return nil, fmt.Errorf("%s is not a file this project translates", r.Document)
}

// unitKey is the unit as the drafting step's grant names it.
func (r *redraftUnit) unitKey(projectDir string) string {
	return tool.FeedbackUnitKey(blockstore.SourceNamespace(projectDir, r.source), r.Unit)
}

// noteDrafted keeps what the pass's tap saw the unit leave the pipeline with.
func (r *redraftUnit) noteDrafted(tap *convergeTap) {
	tap.redraftMu.Lock()
	seen := tap.redrafted
	tap.redraftMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if seen != nil {
		r.drafted = seen
	}
}

// result is what the run drafted, nil before it did.
func (r *redraftUnit) result() *redraftedTarget {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drafted
}

// Redraft drafts one block again into one language through the convergence
// run of the project at projectPath, and returns the draft. It fails when
// the block is not found, the language is not a target of the project, or
// the run produced no new draft for the block.
func (a *App) Redraft(ctx context.Context, projectPath string, req RedraftRequest) (*RedraftResult, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	if v, ok := serverBinding(proj); ok && !req.Local {
		return nil, fmt.Errorf("this project converges on the server in its %s: block, so re-draft the block there, or pass --local to draft it on this machine (the draft reaches the server with the next push)", v.Key)
	}
	defer a.scopeSourceLang()()

	cmd := NewEnvCommand(ctx, "redraft")
	AddProjectFlag(cmd)
	if err := cmd.Flags().Set(projectFlagName, projectPath); err != nil {
		return nil, err
	}
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if len(req.RunConfig) > 0 {
		AddRunConfigFlags(cmd)
		for _, f := range runConfigFlags {
			v, ok := req.RunConfig[f.key].(string)
			if !ok || v == "" {
				continue
			}
			if err := cmd.Flags().Set(f.flag, v); err != nil {
				return nil, err
			}
		}
	}

	document, unit, loc, err := a.resolveRedraft(ctx, cmd, req)
	if err != nil {
		return nil, err
	}
	target, err := newRedraftUnit(filepath.Dir(projectPath), document, unit, loc)
	if err != nil {
		return nil, err
	}

	left, err := a.leftOutOf(proj, filepath.Dir(projectPath), nil, string(loc))
	if err != nil {
		return nil, err
	}
	for _, l := range left {
		if l.err.source == document {
			return nil, l.err
		}
	}

	// The approval of a translation counts for the original it was made for, read
	// in the project's source language and encoding, as the run reads it.
	a.ResolveSourceLang(proj.Defaults.SourceLanguage)
	a.ResolveEncoding(proj.Defaults.Encoding)
	if target.over, err = a.wordingAskedOver(ctx, projectPath, document, unit, loc); err != nil {
		return nil, err
	}

	var out ConvergeOutput
	if err := a.RunDefaultFlowConverge(cmd, proj, projectPath, ConvergeOptions{
		MaxPasses: 1,
		capture:   &out,
		redraft:   target,
	}); err != nil {
		return nil, err
	}

	drafted := target.result()
	if drafted == nil {
		return nil, fmt.Errorf("no block %s in %s was drafted for %s: check the block's key, or whether its source is below the project's translate_after level", unit, document, loc)
	}
	switch drafted.Origin.Kind {
	case model.OriginAI, model.OriginMT:
	default:
		return nil, fmt.Errorf("the run left block %s in %s without a new %s draft: the provider returned none (a draft that repeats a rejected one is not kept)", unit, document, loc)
	}
	return &RedraftResult{
		Document: document,
		Unit:     unit,
		Locale:   string(loc),
		Target:   model.RunsPlaceholderText(drafted.Runs),
		Status:   string(drafted.Status),
		Producer: drafted.Origin.Kind,
		Engine:   drafted.Origin.Engine,
		Flow:     redraftFlowName,
	}, nil
}

// askedOver is the translation that a file has when somebody asks for a new
// draft of it.
type askedOver struct {
	// stored is the address of the block's draft in the block store, empty
	// where the file has no translation.
	stored   string
	revision string
	approval string
}

// wordingAskedOver reads the translation a file has now, and its approval. A
// draft in the workspace home is no part of it. The result is empty for a document
// or a block that does not exist; the run reports that.
func (a *App) wordingAskedOver(ctx context.Context, projectPath, document, unit string, loc model.LocaleID) (askedOver, error) {
	var has askedOver
	root := filepath.Dir(projectPath)
	svc, err := a.ChangeService(ctx, ChangeServiceOptions{Project: projectPath})
	if err != nil {
		return has, err
	}
	var block string
	if _, err := svc.ReadEach(ctx, change.ReadRequest{Doc: document, Blocks: []string{unit}}, func(b *model.Block, _ change.BlockRead) error {
		block = change.BlockKey(b)
		return nil
	}); err != nil {
		var missing *change.Error
		if errors.As(err, &missing) && missing.Code == change.CodeNotFound {
			return askedOver{}, nil
		}
		return has, fmt.Errorf("read the %s translation of %s: %w", loc, document, err)
	}
	key := model.EditionKey{Locale: loc}
	blocks, _, over, err := a.translationInFile(ctx, root, projectPath, document, key)
	if err != nil {
		return has, fmt.Errorf("read the %s translation of %s: %w", loc, document, err)
	}
	i := slices.IndexFunc(blocks, func(b *model.Block) bool { return change.BlockKey(b) == block })
	if i < 0 || !model.RunsHaveContent(blocks[i].TargetRuns(loc)) {
		return has, nil
	}
	b := blocks[i]
	has.stored = blockstore.StoreKey(blockstore.SourceNamespace(root, filepath.Join(root, filepath.FromSlash(document))), b.ID, b.SourceText())
	has.revision = model.EditionRevision(b, key)
	settled, err := a.settledAmong(ctx, root, document, loc, blocks, over)
	has.approval = settled[block].approval
	return has, err
}

// noteRequestedDraft marks the stored draft that a run made for r with the
// translation it was asked to replace (blockstore.TargetOverlay.Replaces), where
// the file still has it: a ship gate can withhold the language, and the delivery
// writes the draft. The run marks it before it keeps its drafts in the workspace
// home, so the mark is kept with the draft (draftStamp). Wording that was written
// or approved while the draft was made came after the request, so the draft gets
// no mark.
func (a *App) noteRequestedDraft(ctx context.Context, projectPath string, r *redraftUnit) error {
	if r == nil || r.over.stored == "" {
		return nil
	}
	if d := r.result(); d == nil || (d.Origin.Kind != model.OriginAI && d.Origin.Kind != model.OriginMT) {
		return nil // the run left the block as it was
	}
	asked, unit, loc := r.over, r.Unit, r.Locale
	if now, err := a.wordingAskedOver(ctx, projectPath, r.Document, unit, loc); err != nil || now != asked {
		return err
	}
	db, err := a.openExistingProjectDB(ctx, filepath.Dir(projectPath))
	if err != nil || db == nil {
		return err
	}
	sess, err := db.BlocksAutocommit().Begin(ctx)
	if err != nil {
		return err
	}
	defer sess.Close()
	o, err := sess.GetOverlay(blockstore.TargetOverlayKind(loc), asked.stored)
	if errors.Is(err, blockstore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the new draft of %s: %w", unit, err)
	}
	var draft blockstore.TargetOverlay
	if err := json.Unmarshal(o.Payload, &draft); err != nil {
		return fmt.Errorf("read the new draft of %s: %w", unit, err)
	}
	if model.RunsRevision(model.EditionKey{Locale: loc}, draft.Runs) == asked.revision {
		return nil
	}
	draft.Replaces, draft.ReplacesApproval = asked.revision, asked.approval
	if o.Payload, err = json.Marshal(draft); err != nil {
		return err
	}
	if err := sess.PutOverlay(o); err != nil {
		return fmt.Errorf("store the new draft of %s: %w", unit, err)
	}
	return sess.Commit()
}

// resolveRedraft reads the document, unit and language a request names.
func (a *App) resolveRedraft(ctx context.Context, cmd Command, req RedraftRequest) (document, unit string, loc model.LocaleID, err error) {
	if req.Locale != "" {
		c, cerr := locale.Canonical(req.Locale)
		if cerr != nil {
			return "", "", "", cerr
		}
		loc = c
	}
	switch {
	case req.Decision != "":
		id, derr := DecisionArg(req.Decision)
		if derr != nil {
			return "", "", "", derr
		}
		d, u, variant, perr := contextnav.ParseDecisionRefID(id)
		if perr != nil {
			return "", "", "", perr
		}
		key, kerr := model.ParseEditionKey(variant)
		if kerr != nil {
			return "", "", "", fmt.Errorf("read the decision's variant %q: %w", variant, kerr)
		}
		if loc != "" && loc != key.Locale {
			return "", "", "", fmt.Errorf("the decision is about %s, not %s", key.Locale, loc)
		}
		return d, u, key.Locale, nil
	case req.Block != "":
		if loc == "" {
			return "", "", "", errors.New("name the language to draft the block into")
		}
		key, kerr := blockKeyArg(req.Block)
		if kerr != nil {
			return "", "", "", kerr
		}
		src, done, serr := a.ContextNavSources(ctx, cmd)
		defer done()
		if serr != nil {
			return "", "", "", serr
		}
		cat, ok := src.Blocks.(blockstore.Catalog)
		if !ok {
			return "", "", "", errors.New("this project's block store cannot find a block by its content key")
		}
		listed, _, lerr := cat.ListBlocks(ctx, blockstore.ListQuery{Hashes: []string{key}, Document: req.Document, Limit: 2})
		if lerr != nil {
			return "", "", "", lerr
		}
		switch len(listed) {
		case 0:
			return "", "", "", fmt.Errorf("no block with the content key %s in this project", key)
		case 2:
			return "", "", "", errors.New("more than one file contains that content key: name the file")
		}
		return listed[0].Block.Properties.File, listed[0].UnitOf(), loc, nil
	}
	return "", "", "", errors.New("name a decision, as decision:<document|unit|variant>, or a block, as block:<content key>, with its language")
}

// redraftArgKind sorts a command-line argument into a decision or a block.
func redraftArgKind(arg string) (decision, block string) {
	arg = strings.TrimSpace(arg)
	if strings.HasPrefix(arg, "decision:") || strings.Count(arg, "|") == 2 {
		return arg, ""
	}
	return "", arg
}

// RedraftArg reads the one argument `kapi context redraft` takes into a
// request: a decision, or a block's content key.
func RedraftArg(arg string) RedraftRequest {
	d, b := redraftArgKind(arg)
	return RedraftRequest{Decision: d, Block: b}
}

// blockKeyArg reads a block argument written as block:<key> or as the bare
// key.
func blockKeyArg(s string) (string, error) {
	if ref, err := contextnav.ParseRef(s); err == nil {
		if ref.Kind != contextnav.KindBlock {
			return "", errors.New("name a block, as block:<content key>")
		}
		return ref.ID, nil
	}
	if s == "" {
		return "", errors.New("name a block, as block:<content key>")
	}
	return s, nil
}
