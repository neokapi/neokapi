// Package transfer moves a project's content between the checkout and a venue.
//
// It is orchestration rather than transport: a push composes the source
// connector, the declared context and the resolved governance into one
// consistent upload, and a pull applies what comes back. The transport itself
// lives in host/venue/client, and walking the checkout lives in
// host/venue/source; keeping the composition out of both is what lets one
// implementation serve every route a transfer arrives by.
//
// There are three such routes, and they must not diverge: the `push` and `pull`
// verbs a person types, the venue's `up` plumbing (which is a push, a server-run
// and a pull), and the automation that runs the same pair on a schedule. A
// second copy of this logic is how a push ends up carrying content while
// leaving the collections it belongs to behind.
package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
	coreproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
)

// PushOptions selects what a push sends and how.
type PushOptions struct {
	// Paths narrows the push to these files; empty pushes everything the
	// project tracks.
	Paths []string
	// Force pushes every block, ignoring the sync cache.
	Force bool
	// DryRun resolves and reports without sending.
	DryRun bool
	// Waiting, when set, is called once when the venue is still applying the
	// push a few seconds after it took it (connector.PushOptions.Waiting).
	Waiting func(pushID string)
	// Until, when set, ends the wait for the venue to apply the push
	// (connector.PushOptions.Until).
	Until time.Time
	// Stream overrides the stream the connector would otherwise resolve from
	// config or auto-detection. Empty leaves that resolution alone.
	Stream string
	// Terms are the project's terminology edits, classified against the
	// workspace baseline. They travel in the push and apply in its
	// transaction; nil carries none.
	Terms *apiclient.TermsEdits
	// Preview pushes the content only, into the overlay stream named by
	// Stream, over main, which the venue drafts nothing in (#4487). It carries no
	// declared context, governance, context ledger, terms or decisions.
	Preview bool
	// Origin is where a preview's overlay came from (overlay.Resolve names
	// the stream and the origin from the flags and the CI job).
	Origin venue.OverlayOrigin
	// Head is the commit a preview's content was built from, or "".
	Head string
	// ReplaceSettings writes the governance and project settings in kapi.yaml
	// over the ones the venue holds, also when this checkout never took those
	// (host.ReplaceGovernance).
	ReplaceSettings bool
}

// ErrPreviewNeedsStream refuses a preview push that names no overlay stream.
var ErrPreviewNeedsStream = errors.New("a preview push writes an overlay stream, and none was named: pass --stream <name>, or --pr for a GitHub pull request")

// PushResult holds the structured result of a push.
type PushResult struct {
	BlocksPushed   int
	BlocksUploaded int
	WordCount      int
	FilesScanned   int
	ChunkCount     int
	PushID         string
	DryRun         bool
	UpToDate       bool

	// AssetsPushed/AssetsFailed/AssetErrors carry the media half of the push.
	// The failures are carried, not folded into the success count, because an
	// asset that never arrived is content the reader will not see.
	AssetsPushed int
	AssetsFailed int
	AssetErrors  []string
	// AssetsFirst and AssetsTooLarge are those of venueconn.PushResult.
	AssetsFirst    []string
	AssetsTooLarge []string

	// Ingest is what the server did with the upload: applied, queued, or
	// unknown. A failed ingest never reaches here: it is an error from the
	// connector's Push, which also leaves the sync cache unwritten.
	Ingest string

	// Brand reports what the governance carried in the push amounted to. Nil
	// when the project binds no voice.
	Brand *PushVoiceResult

	// UndeclaredCollections names recipe-owned collections the server holds
	// that this push no longer declares. Reported, never deleted.
	UndeclaredCollections []string

	// Governance is what the venue's review gate did not accept, and
	// VerdictsRetired how many of the project's own records were brought
	// into line with that answer.
	Governance      *venue.PushGovernance
	VerdictsRetired int

	// RecipeGovernance is what the push did with the recipe's governance and
	// recipe-owned settings (host.StageGovernanceWrite): agreed with the
	// venue, unchanged, behind the venue, or written. A governance write
	// lands only through admission: one its pusher may not make stands as a
	// suggestion on the venue.
	RecipeGovernance host.GovernanceStage

	// Terms is what the terminology part did, and Ledger what the context
	// ledger part did. Each is the venue's answer once the push applied; when
	// the venue has not confirmed it yet, or on a dry run, it counts what the
	// push carried and PartsPending says so. Nil for a part the push did not
	// carry.
	Terms        *venue.PushTermsOutcome
	Ledger       *venue.PushLedgerOutcome
	PartsPending bool

	// CollectionsDeclared counts the collections the push declared.
	CollectionsDeclared int

	// Retired, Returned, Kept and Outside say what became of the files the
	// venue holds and the checkout does not have (connector.PushResult).
	Retired  []string
	Returned []string
	Kept     []string
	Outside  *venue.PushOutside

	// Translations says what became of the translations the project's files
	// have and the venue lacked, and with those that somebody corrected in the
	// files (connector.PushResult.Translations).
	Translations *connector.PushedTranslations

	// Merges is what the push left of the originals that somebody changed on
	// the venue (connector.PushResult.Merges).
	Merges *venue.PushMerges
}

// PullResult holds the structured result of a pull.
type PullResult struct {
	BlocksPulled    int
	DecisionsStaged int
	// DecisionsSkipped counts the decisions the pull could not read and so
	// did not record. The server does not offer them again.
	DecisionsSkipped int
	LocalesCount     int
	FilesWritten     int
	ItemsRetired     int
	// Skipped names the items ItemsRetired counts (connector.PullResult.Skipped).
	Skipped  []connector.SkippedItem
	DryRun   bool
	UpToDate bool

	// CollectionsObserved and GovernanceDiverged carry the context content
	// type's pull half: how many collections the server reported, and which
	// recipe-owned ones it governs differently, with the differing part named.
	// Observed, never applied.
	CollectionsObserved  int
	GovernanceDiverged   []string
	GovernanceDivergence []string

	// Unwritten lists the translations the pull could not write into their
	// files. Every other translation was written, and each of these is kept
	// and tried again by the next pull of its language.
	Unwritten []connector.UnwrittenEdition

	// Held lists the translations the pull gate held back
	// (connector.PullResult.Held). None of them fails the pull.
	Held []connector.UnwrittenEdition

	// Filled lists the translations of earlier pulls that this one wrote into
	// files that lacked them (connector.PullResult.Filled).
	Filled []connector.FilledEdition

	// Level says which translations the pull wrote (connector.LevelLive,
	// LevelLastKnown or LevelSource), and LevelReason why it fell back.
	Level       string
	LevelReason string
}

// Push uploads proj's changed content to its venue and returns both the result
// and the open connector, so a caller that continues the exchange (`up` pulls
// straight back) reuses the same connection rather than opening a second one.
// The caller closes it. proj is the project the caller resolved; a transfer
// never looks for one of its own.
//
// The context content type is built here rather than at each call site, so
// every route carries the project's declared structure and governance by
// construction: there is no push path that moves content while leaving the
// collections it belongs to behind.
func Push(ctx context.Context, app *host.App, proj *project.Project, opts PushOptions) (*PushResult, *source.Connector, error) {
	if proj == nil {
		return nil, nil, errors.New("push: no project")
	}
	if err := proj.Recipe.RefuseRedactedPush(); err != nil {
		return nil, nil, err
	}
	conn, err := source.NewSourceConnectorOnStream(ctx, app, proj, app.FormatReg, opts.Stream)
	if err != nil {
		return nil, nil, err
	}
	pr, err := PushProject(ctx, app, proj, conn, opts)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return pr, conn, nil
}

// PushProject is Push over a project and connector the caller already holds,
// such as a daemon that keeps one connector per checkout. The caller keeps
// ownership of conn.
func PushProject(ctx context.Context, app *host.App, proj *project.Project, conn *source.Connector, opts PushOptions) (*PushResult, error) {
	// The context below is read from the server before the connector pushes.
	if err := proj.Recipe.RefuseRedactedPush(); err != nil {
		return nil, err
	}
	if opts.Stream != "" {
		conn.SetStream(opts.Stream)
	}
	if opts.Preview {
		return pushPreview(ctx, conn, opts)
	}

	pushCtx, brand, err := BuildPushContext(ctx, app, proj, opts.DryRun)
	if err != nil {
		return nil, err
	}
	conn.SetPushContext(pushCtx)

	// When the project's context lives on the venue, the ledger operations the
	// venue does not hold travel in the push too, and land in its transaction.
	ledger, err := app.StageVenueContextPush(ctx, proj.Root)
	if err != nil {
		return nil, err
	}
	objects := ledgerObjects(ledger)

	// The recipe's governance travels as a governance write in the same
	// ledger, when the recipe changed since the checkout last agreed with the
	// venue. A dry run decides and sends nothing.
	gov, err := stageRecipeGovernance(ctx, app, proj, conn, pushCtx, opts)
	if err != nil {
		return nil, err
	}
	if !opts.DryRun {
		for _, obj := range gov.Objects {
			objects = append(objects, apiclient.ContextObjectWire{Name: obj.Name, Data: obj.Data})
		}
		conn.SetGovernanceAgreement(gov.Agreement, gov.State == host.GovernanceWritten)
	}
	conn.SetPushParts(opts.Terms, objects)

	result, err := conn.Push(ctx, connector.PushOptions{
		Paths:   opts.Paths,
		Force:   opts.Force,
		DryRun:  opts.DryRun,
		Waiting: opts.Waiting,
		Until:   opts.Until,
	})
	if err != nil {
		return nil, explainRefusal(app.AskAgain(ctx, proj.Root, err), ledger)
	}

	// A profile the venue already holds lives there: people edit it on the
	// venue, and the push left it as it is.
	if brand != nil && slices.ContainsFunc(result.VoiceLeft, func(name string) bool { return strings.EqualFold(name, brand.Name) }) {
		brand.Action = VoiceActionLeft
	}

	pr := &PushResult{
		BlocksPushed:          result.BlocksPushed,
		BlocksUploaded:        result.BlocksUploaded,
		WordCount:             result.WordCount,
		FilesScanned:          result.FilesScanned,
		ChunkCount:            result.ChunkCount,
		PushID:                result.PushID,
		Brand:                 brand,
		UndeclaredCollections: result.UndeclaredCollections,
		AssetsPushed:          result.AssetsPushed,
		AssetsFailed:          result.AssetsFailed,
		AssetErrors:           result.AssetErrors,
		AssetsFirst:           result.AssetsFirst,
		AssetsTooLarge:        result.AssetsTooLarge,
		Ingest:                result.Ingest,
		Governance:            result.Governance,
		VerdictsRetired:       result.VerdictsRetired,
		RecipeGovernance:      gov,
		Retired:               result.Retired,
		Returned:              result.Returned,
		Kept:                  result.Kept,
		Outside:               result.Outside,
		Translations:          result.Translations,
		Merges:                result.Merges,
	}
	if opts.DryRun {
		pr.DryRun = true
	} else if result.BlocksPushed == 0 && !sentTranslations(result.Translations) && len(result.Gone) == 0 && opts.Terms.Empty() && ledger == nil && len(gov.Objects) == 0 {
		pr.UpToDate = true
	}
	if pushCtx != nil {
		pr.CollectionsDeclared = len(pushCtx.Entries)
	}
	settleParts(ctx, pr, result, opts, ledger)
	return pr, nil
}

// sentTranslations reports whether a push changed a translation on the venue.
func sentTranslations(t *connector.PushedTranslations) bool {
	return t != nil && venue.CountTranslations(t.Sent)+venue.CountTranslations(t.Corrected) > 0
}

// pushPreview pushes the project's content alone into the overlay stream
// opts.Stream names.
func pushPreview(ctx context.Context, conn *source.Connector, opts PushOptions) (*PushResult, error) {
	if opts.Stream == "" || opts.Stream == "main" {
		return nil, ErrPreviewNeedsStream
	}
	if err := opts.Origin.Validate(); err != nil {
		return nil, err
	}
	conn.SetStream(opts.Stream)
	// A daemon keeps the connector, so the next push through it is no
	// preview unless it asks to be.
	conn.SetPreview(opts.Origin, opts.Head)
	defer conn.ClearPreview()
	conn.SetPushParts(nil, nil)
	result, err := conn.Push(ctx, connector.PushOptions{
		Paths:   opts.Paths,
		Force:   opts.Force,
		DryRun:  opts.DryRun,
		Waiting: opts.Waiting,
		Until:   opts.Until,
	})
	if err != nil {
		return nil, err
	}
	return &PushResult{
		BlocksPushed:   result.BlocksPushed,
		BlocksUploaded: result.BlocksUploaded,
		WordCount:      result.WordCount,
		FilesScanned:   result.FilesScanned,
		ChunkCount:     result.ChunkCount,
		PushID:         result.PushID,
		AssetsPushed:   result.AssetsPushed,
		AssetsFailed:   result.AssetsFailed,
		AssetErrors:    result.AssetErrors,
		AssetsFirst:    result.AssetsFirst,
		AssetsTooLarge: result.AssetsTooLarge,
		Ingest:         result.Ingest,
		Kept:           result.Kept,
		Merges:         result.Merges,
		DryRun:         opts.DryRun,
		UpToDate:       !opts.DryRun && result.BlocksPushed == 0 && len(result.Gone) == 0,
	}, nil
}

// stageRecipeGovernance decides what the push carries for the recipe's
// governance (host.StageGovernanceWrite), from the push context's document
// and settings and the agreement the connector's sync cache records. A
// decision to write, or a recipe behind or in conflict with the checkout's
// head, is made again after a pull of the project's context, so it rests on
// the venue's head. A conflict refuses the push. With opts.ReplaceSettings a
// recipe behind or in conflict is written over the head instead. A dry run
// decides from what the checkout holds and pulls nothing.
func stageRecipeGovernance(ctx context.Context, app *host.App, proj *project.Project, conn *source.Connector, pushCtx *apiclient.PushContext, opts PushOptions) (host.GovernanceStage, error) {
	if pushCtx == nil || len(pushCtx.Governance) == 0 {
		return host.GovernanceStage{}, nil
	}
	g := projector.Governance{Document: pushCtx.Governance, Settings: map[string]string(pushCtx.Settings)}
	agreed := conn.GovernanceAgreement()
	at := governanceAt(proj.Root)
	stage, err := app.StageGovernanceWrite(ctx, proj.Root, g, agreed, at)
	if err != nil {
		return stage, fmt.Errorf("stage the governance in kapi.yaml: %w", err)
	}
	switch stage.State {
	case host.GovernanceWritten, host.GovernanceBehind, host.GovernanceConflict:
		if opts.DryRun {
			break
		}
		if _, err := app.PullProjectContext(ctx, proj.Root); err != nil {
			return stage, fmt.Errorf("read the server's governance: %w", err)
		}
		if stage, err = app.StageGovernanceWrite(ctx, proj.Root, g, agreed, at); err != nil {
			return stage, fmt.Errorf("stage the governance in kapi.yaml: %w", err)
		}
	}
	if opts.ReplaceSettings && (stage.State == host.GovernanceBehind || stage.State == host.GovernanceConflict) {
		if stage, err = app.ReplaceGovernance(ctx, proj.Root, g, at); err != nil {
			return stage, fmt.Errorf("stage the governance in kapi.yaml: %w", err)
		}
	}
	if stage.Conflict != nil {
		return stage, stage.Conflict
	}
	return stage, nil
}

// governanceAt reads the governance of a recipe's bytes as a push from root
// computes it: the governance document, with the context files it is given,
// and the project settings, with root as the directory a flows_dir is relative
// to (host.GovernanceAt).
func governanceAt(root string) host.GovernanceAt {
	return func(_ context.Context, data []byte, files fs.FS) (string, error) {
		r, err := project.ParseRecipe(data)
		if err != nil {
			return "", err
		}
		if err := r.LoadContextFiles(files); err != nil {
			return "", err
		}
		doc, _, err := coreproject.EncodeGovernance(&r.KapiProject)
		if err != nil {
			return "", err
		}
		settings, err := r.ProjectSettings(root)
		if err != nil {
			return "", err
		}
		return projector.GovernanceDigest(doc, map[string]string(settings)), nil
	}
}

// AgreeGovernanceAfterPull records the venue's governance head as agreed when
// the recipe holds what that head holds. A pull reads the project's context
// first, so the head is the venue's. Without the agreement, a checkout that
// only ever pulled finds a recipe it then edits behind the head and sends
// nothing. A recipe that differs from the head records nothing: the checkout
// cannot tell an edit made here from a head it has not taken.
func AgreeGovernanceAfterPull(ctx context.Context, app *host.App, proj *project.Project, conn *source.Connector) error {
	if app == nil || proj == nil || proj.Recipe == nil || conn == nil {
		return nil
	}
	doc, _, err := coreproject.EncodeGovernance(&proj.Recipe.KapiProject)
	if err != nil {
		return err
	}
	settings, err := proj.Recipe.ProjectSettings(proj.Root)
	if err != nil {
		return fmt.Errorf("resolve the project settings in kapi.yaml: %w", err)
	}
	g := projector.Governance{Document: doc, Settings: map[string]string(settings)}
	stage, err := app.StageGovernanceWrite(ctx, proj.Root, g, conn.GovernanceAgreement(), nil)
	if err != nil {
		return fmt.Errorf("compare the governance in kapi.yaml with the server's: %w", err)
	}
	if stage.State != host.GovernanceAgreed || stage.Agreement == nil {
		return nil
	}
	return conn.RecordGovernanceAgreement(ctx, *stage.Agreement)
}

// ledgerObjects is a staged ledger push as the objects a push carries.
func ledgerObjects(staged *workspace.StagedPush) []apiclient.ContextObjectWire {
	if staged == nil {
		return nil
	}
	out := make([]apiclient.ContextObjectWire, 0, len(staged.Objects))
	for _, obj := range staged.Objects {
		out = append(out, apiclient.ContextObjectWire{Name: obj.Name, Data: obj.Data})
	}
	return out
}

// settleParts fills in what the push's terminology and ledger parts did, and
// records the ledger as pushed once the venue applied the push. Recording it
// is best-effort: a ledger the venue holds and this checkout does not know it
// holds is staged again by the next push, and the venue takes the same bytes
// as nothing new.
func settleParts(ctx context.Context, pr *PushResult, result *connector.PushResult, opts PushOptions, ledger *workspace.StagedPush) {
	applied := !opts.DryRun && result.Ingest == connector.IngestApplied
	if applied {
		pr.Terms, pr.Ledger = result.Terms, result.Ledger
		if ledger != nil {
			_ = ledger.Confirm(ctx)
		}
		return
	}
	if !opts.Terms.Empty() {
		concepts, relations := opts.Terms.Applied()
		pr.Terms = &venue.PushTermsOutcome{
			ConceptsApplied:  concepts,
			RelationsApplied: relations,
			ConceptsProposed: opts.Terms.Proposed(),
		}
		pr.PartsPending = true
	}
	if ledger != nil {
		pr.Ledger = &venue.PushLedgerOutcome{Objects: len(ledger.Objects), Operations: ledger.Pushed}
		pr.PartsPending = true
	}
}

// Pull downloads translations and governed terminology into the checkout
// through conn, the connector the caller opened for its project and closes, so
// a push that has just finished is pulled through without reconnecting.
func Pull(ctx context.Context, conn *source.Connector, locales []string, force, dryRun bool) (*PullResult, error) {
	modelLocales := make([]model.LocaleID, len(locales))
	for i, l := range locales {
		modelLocales[i] = model.LocaleID(l)
	}
	return PullWith(ctx, conn, connector.PullOptions{Locales: modelLocales, Force: force, DryRun: dryRun})
}

// PullWith is Pull with every option the connector takes, such as the file
// the last known translations are kept in.
func PullWith(ctx context.Context, conn *source.Connector, opts connector.PullOptions) (*PullResult, error) {
	if conn == nil {
		return nil, errors.New("pull: no connector")
	}
	dryRun := opts.DryRun

	result, err := conn.Pull(ctx, opts)
	if err != nil {
		return nil, err
	}

	pr := &PullResult{
		BlocksPulled:         result.BlocksPulled,
		DecisionsStaged:      result.DecisionsStaged,
		DecisionsSkipped:     result.DecisionsSkipped,
		LocalesCount:         result.LocalesCount,
		FilesWritten:         result.FilesWritten,
		ItemsRetired:         result.ItemsRetired,
		Skipped:              result.Skipped,
		CollectionsObserved:  result.CollectionsObserved,
		GovernanceDiverged:   result.GovernanceDiverged,
		GovernanceDivergence: result.GovernanceDivergence,
		Unwritten:            result.Unwritten,
		Held:                 result.Held,
		Filled:               result.Filled,
		Level:                result.Level,
		LevelReason:          result.LevelReason,
	}
	// A pull that fell back read nothing from the server, which says nothing
	// about whether the checkout is up to date with it.
	if dryRun {
		pr.DryRun = true
	} else if result.Level == connector.LevelLive && result.BlocksPulled == 0 && result.DecisionsStaged == 0 && len(result.Filled) == 0 {
		pr.UpToDate = true
	}

	return pr, nil
}
