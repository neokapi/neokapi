package output

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	shared "github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/venue/schema"
)

// StatusOutput represents sync status.
type StatusOutput struct {
	Project     ProjectInfo `json:"project"`
	Stream      string      `json:"stream,omitempty"`
	ItemCount   int         `json:"item_count"`
	FileCount   int         `json:"file_count"`
	WordCount   int         `json:"word_count"`
	PendingPush int         `json:"pending_push"`
	PendingPull int         `json:"pending_pull"`
	LastSync    *time.Time  `json:"last_sync,omitempty"`
	Errors      []string    `json:"errors,omitempty"`
	UpToDate    bool        `json:"up_to_date"`
}

type ProjectInfo struct {
	Root      string `json:"root"`
	ConfigDir string `json:"config_dir"` // path to the project's .kapi recipe file
	Server    string `json:"server,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

func (s StatusOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Project root: %s\n", s.Project.Root)
	fmt.Fprintf(w, "Manifest:     %s\n", s.Project.ConfigDir)
	if s.Stream != "" && s.Stream != "main" {
		fmt.Fprintf(w, "Stream:       %s\n", s.Stream)
	}

	if s.Project.Server == "" {
		fmt.Fprintln(w, "\nNot connected to a server.")
		fmt.Fprintf(w, "  Run 'kapi init' with a server, or add a `%s:` block to kapi.yaml.\n", schema.VenueKey)
		return nil
	}

	fmt.Fprintf(w, "\nLocal: %d files, %d blocks (%d words)\n", s.FileCount, s.ItemCount, s.WordCount)

	if s.PendingPush > 0 {
		fmt.Fprintf(w, "Pending push: %d blocks changed locally\n", s.PendingPush)
	}
	if s.PendingPull > 0 {
		fmt.Fprintf(w, "Pending pull: %d remote changes available\n", s.PendingPull)
	} else if s.PendingPull < 0 {
		fmt.Fprintln(w, "Pending pull: remote changes available")
	}
	if s.UpToDate {
		fmt.Fprintln(w, "Up to date.")
	}

	if s.LastSync != nil && !s.LastSync.IsZero() {
		fmt.Fprintf(w, "Last sync:    %s\n", s.LastSync.Format("2006-01-02 15:04:05 UTC"))
	}

	if len(s.Errors) > 0 {
		fmt.Fprintln(w, "\nErrors:")
		for _, e := range s.Errors {
			fmt.Fprintf(w, "  - %s\n", e)
		}
	}

	return nil
}

// AuthStatusOutput represents auth status.
type AuthStatusOutput struct {
	LoggedIn  bool       `json:"logged_in"`
	Server    string     `json:"server,omitempty"`
	User      string     `json:"user,omitempty"`
	UserID    string     `json:"user_id,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (a AuthStatusOutput) FormatText(w io.Writer) error {
	if !a.LoggedIn {
		fmt.Fprintln(w, "Not logged in.")
		return nil
	}

	fmt.Fprintf(w, "Server: %s\n", a.Server)
	fmt.Fprintf(w, "User:   %s", a.User)
	if a.UserID != "" {
		fmt.Fprintf(w, " (ID: %s)", a.UserID)
	}
	fmt.Fprintln(w)
	if a.ExpiresAt != nil {
		fmt.Fprintf(w, "Token expires: %s\n", a.ExpiresAt.Format("2006-01-02 15:04:05"))
	}
	return nil
}

// InitOutput represents the result of kapi init.
type InitOutput struct {
	Root       string `json:"root"`
	ConfigDir  string `json:"config_dir"` // path to the new .kapi recipe file
	ProjectID  string `json:"project_id,omitempty"`
	Server     string `json:"server,omitempty"`
	Workspace  string `json:"workspace,omitempty"`
	ClaimToken string `json:"claim_token,omitempty"`
	ClaimURL   string `json:"claim_url,omitempty"`
	ClaimEmail string `json:"claim_email,omitempty"`
	// Collections are the globs proposed from the files in the tree.
	Collections []string `json:"collections,omitempty"`
	// AgentFiles are the agent wiring files written, one line each.
	AgentFiles []string `json:"agent_files,omitempty"`
}

func (o InitOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Initialized kapi project in: %s\n", o.Root)
	fmt.Fprintf(w, "Project manifest: %s\n", o.ConfigDir)
	for _, c := range o.Collections {
		fmt.Fprintf(w, "  collection: %s\n", c)
	}
	for _, f := range o.AgentFiles {
		fmt.Fprintf(w, "  %s\n", f)
	}

	if o.ProjectID != "" {
		fmt.Fprintf(w, "\nProject created: %s\n", o.ProjectID)
	}
	if o.Workspace != "" {
		fmt.Fprintf(w, "Workspace: %s\n", o.Workspace)
	}
	if o.ClaimEmail != "" {
		fmt.Fprintf(w, "kapi requested a claim link by email to %s\n", o.ClaimEmail)
	}
	if o.ClaimURL != "" {
		fmt.Fprintf(w, "Claim URL: %s\n", o.ClaimURL)
	}

	fmt.Fprintln(w)
	if o.Server != "" {
		fmt.Fprintln(w, "Next steps:")
		fmt.Fprintln(w, "  1. Run: kapi push    (upload content to the server)")
		if o.ClaimURL != "" {
			fmt.Fprintln(w, "  2. Open the claim URL to take ownership of the project")
			fmt.Fprintln(w, "  3. Invite translators from the web dashboard")
		} else {
			fmt.Fprintln(w, "  2. Invite translators from the web dashboard")
		}
	} else {
		fmt.Fprintln(w, "Next steps:")
		fmt.Fprintln(w, "  1. Edit kapi.yaml to configure your project")
		fmt.Fprintln(w, "  2. Add file mappings to sync with Bowrain Server")
		fmt.Fprintln(w, "  3. Run: kapi auth login")
		fmt.Fprintln(w, "  4. Run: kapi pull to sync translations")
	}

	return nil
}

// PullOutput represents the result of kapi pull.
type PullOutput struct {
	BlocksPulled int `json:"blocks_pulled"`
	LocalesCount int `json:"locales_count"`
	FilesWritten int `json:"files_written,omitempty"`
	// ItemsRetired: the server still streams these items but their source is
	// gone from this checkout; skipped rather than wedging the cursor.
	ItemsRetired int `json:"items_retired,omitempty"`
	// Skipped names each of those items and languages, with its collection
	// and why its source file is not here. The pull reports them on standard
	// error once per collection and reason, so the text output leaves them
	// out.
	Skipped []connector.SkippedItem `json:"skipped,omitempty"`
	// DecisionsStaged is how many server-ledger decisions the pull recorded
	// into the project's decision ledger. The field name is a rename
	// boundary: the wire keeps it. A recorded decision is durable the moment
	// it arrives.
	DecisionsStaged int `json:"decisions_staged,omitempty"`
	// DecisionsSkipped counts the decisions the pull could not read and so
	// did not record. The server does not offer them again.
	DecisionsSkipped int    `json:"decisions_skipped,omitempty"`
	Stream           string `json:"stream,omitempty"`
	DryRun           bool   `json:"dry_run,omitempty"`
	UpToDate         bool   `json:"up_to_date,omitempty"`

	// Context is the project context the pull read and the rules files it
	// rewrote. Nil when the pull read none: --dry-run, --at and --bundle.
	Context *connector.ContextExchange `json:"context,omitempty"`

	// Concept sync (governed terminology pulled into the local terms).
	ConceptsPulled         int `json:"concepts_pulled,omitempty"`
	ConceptRelationsPulled int `json:"concept_relations_pulled,omitempty"`

	// Context sync. CollectionsObserved is how many collections the server
	// reported; GovernanceDiverged names the recipe-owned ones the server
	// governs differently, and GovernanceDivergence says which part of each
	// differs: its point, its channel, its voice. A pull records all of it and
	// applies none of it: kapi.yaml is the authority for recipe-owned
	// governance, so a divergence is something to report and resolve in git.
	CollectionsObserved  int      `json:"collections_observed,omitempty"`
	GovernanceDiverged   []string `json:"governance_diverged,omitempty"`
	GovernanceDivergence []string `json:"governance_divergence,omitempty"`

	// Unwritten lists the translations the pull could not write into their
	// files, each with its file, block, language and the reason. Every other
	// translation was written, and the next pull tries these again.
	Unwritten []connector.UnwrittenEdition `json:"unwritten,omitempty"`

	// Held lists the translations the pull gate held back, each with its
	// file, block, language, rule and reason. None was written and none fails
	// the pull.
	Held []connector.UnwrittenEdition `json:"held,omitempty"`
	// Filled lists the translations of earlier pulls that this one wrote into
	// files that lacked them.
	Filled []connector.FilledEdition `json:"filled,omitempty"`
	// ListHeld lists each held and each filled in translation in text output
	// (--all); JSON always carries every one.
	ListHeld bool `json:"-"`

	// Level says which translations the pull wrote: "live" (the server's),
	// "pinned" (the ones a release tag holds, with --at), "last-known" (the last pull that reached the server, when this one could
	// not), or "source" (none: the server could not be reached and no pull had
	// recorded any). LevelReason says why a pull fell back.
	Level       string `json:"level,omitempty"`
	LevelReason string `json:"level_reason,omitempty"`
}

func (o PullOutput) FormatText(w io.Writer) error {
	if o.Stream != "" && o.Stream != "main" {
		fmt.Fprintf(w, "Stream: %s\n", o.Stream)
	}
	connector.WriteLevel(w, o.Level, o.LevelReason)
	switch {
	case o.Level == connector.LevelSource:
	case o.Level == connector.LevelLastKnown:
		if o.FilesWritten > 0 {
			fmt.Fprintf(w, "Updated %d file(s)\n", o.FilesWritten)
		}
	case o.DryRun:
		fmt.Fprintf(w, "Would pull %d blocks for %d locales\n", o.BlocksPulled, o.LocalesCount)
	case o.UpToDate:
		fmt.Fprintln(w, "Already up to date.")
	default:
		fmt.Fprintf(w, "Pulled %d blocks for %d locales\n", o.BlocksPulled, o.LocalesCount)
		if o.FilesWritten > 0 {
			fmt.Fprintf(w, "Updated %d file(s)\n", o.FilesWritten)
		}
		if o.DecisionsStaged > 0 {
			fmt.Fprintf(w, "Recorded %d decision(s) from the server ledger\n", o.DecisionsStaged)
		}
	}
	if o.DecisionsSkipped > 0 {
		fmt.Fprintf(w, "Could not read %d server decision(s), so they were not recorded; the server does not offer them again\n", o.DecisionsSkipped)
	}
	connector.WriteContext(w, o.Context)
	if o.ConceptsPulled > 0 {
		verb := "Pulled"
		if o.DryRun {
			verb = "Would pull"
		}
		fmt.Fprintf(w, "%s %d governed concept(s), %d relation(s) into the local terms\n",
			verb, o.ConceptsPulled, o.ConceptRelationsPulled)
	}
	connector.WriteFilled(w, o.Filled, o.ListHeld)
	connector.WriteUnwritten(w, o.Unwritten)
	connector.WriteHeld(w, o.Held, o.ListHeld)
	if len(o.GovernanceDiverged) > 0 {
		// The detail names the differing part; the bare names are the fallback
		// for a result that carries no detail (an older plugin over the daemon).
		listed := o.GovernanceDivergence
		if len(listed) == 0 {
			listed = o.GovernanceDiverged
		}
		fmt.Fprintf(w, "The server governs these collections differently from this project's kapi.yaml: %s\n",
			strings.Join(listed, "; "))
		fmt.Fprintln(w, "kapi.yaml still applies locally. Reconcile them there rather than by pulling.")
	}
	return nil
}

// PushOutput represents the result of kapi push.
type PushOutput struct {
	BlocksPushed int    `json:"blocks_pushed"`
	WordCount    int    `json:"word_count"`
	FilesScanned int    `json:"files_scanned"`
	Stream       string `json:"stream,omitempty"`
	DryRun       bool   `json:"dry_run,omitempty"`
	UpToDate     bool   `json:"up_to_date,omitempty"`

	// BlocksUploaded is what went on the wire after diff negotiation, as
	// opposed to BlocksPushed, the locally-changed candidates.
	BlocksUploaded int `json:"blocks_uploaded,omitempty"`

	// Media assets carried alongside the blocks. AssetsFailed is reported
	// separately from AssetsPushed because a push whose every image was refused
	// and a push with no images at all both report zero pushed, and only one of
	// them leaves the translated page missing its pictures.
	AssetsPushed int      `json:"assets_pushed,omitempty"`
	AssetsFailed int      `json:"assets_failed,omitempty"`
	AssetErrors  []string `json:"asset_errors,omitempty"`
	// AssetsFirst names the kinds of media the push sent, when it is the first of the
	// checkout that sent any, and AssetsTooLarge the media over the size limit of the
	// project.
	AssetsFirst    []string `json:"assets_first,omitempty"`
	AssetsTooLarge []string `json:"assets_too_large,omitempty"`

	// Ingest is what the SERVER did with the upload (applied, failed, queued
	// or unknown), as opposed to what the client sent it. The commit is answered
	// with 202 and the content is stored by a worker afterwards, so "uploaded"
	// is not "stored" and the report says which one it means.
	Ingest string `json:"ingest,omitempty"`
	// PushID names the push on the server. Empty when nothing was sent.
	PushID string `json:"push_id,omitempty"`
	// Reason is why the server did not apply the push, for an Ingest of
	// failed. Nothing of such a push was stored, and it counts nothing.
	Reason string `json:"reason,omitempty"`

	// Concept sync (governed terminology reconciled against the pulled baseline).
	ConceptsApplied  int    `json:"concepts_applied,omitempty"`
	RelationsApplied int    `json:"concept_relations_applied,omitempty"`
	ConceptsProposed int    `json:"concepts_proposed,omitempty"`
	ChangesetID      string `json:"changeset_id,omitempty"`
	ChangesetURL     string `json:"changeset_url,omitempty"`
	// ChangesetUnchanged: the ops matched the change-set already in review;
	// ChangesetID names it and nothing new was created.
	ChangesetUnchanged bool `json:"changeset_unchanged,omitempty"`
	// TermsSuggested counts the concept and relation edits the server saved
	// as suggestions, which a reviewer decides.
	TermsSuggested int `json:"terms_suggested,omitempty"`
	// TermsWaiting names the governed terms whose change waits for review in
	// the change-set; it takes effect when the change-set merges.
	TermsWaiting []string `json:"terms_waiting,omitempty"`

	// CollectionsDeclared counts the collections the push declared, the
	// structure the content is stored into.
	CollectionsDeclared int `json:"collections_declared,omitempty"`

	// The context ledger part, when the recipe keeps the project's context on
	// the server: the objects the push carried, the recorded operations the
	// server did not hold, and whether the push bound the server project's
	// context to this project's key.
	ContextObjects    int  `json:"context_objects,omitempty"`
	ContextOperations int  `json:"context_operations,omitempty"`
	ContextBound      bool `json:"context_bound,omitempty"`

	// Context is the project context the push read before it sent anything,
	// and how many recorded operations the server took. Nil on a dry run and
	// a preview, which exchange none.
	Context *connector.ContextExchange `json:"context,omitempty"`

	// PartsPending reports that the server has not yet confirmed applying the
	// push, so the terms and context counts are what the push carried.
	PartsPending bool `json:"parts_pending,omitempty"`

	// Voice (the recipe-bound profile carried in the push's context
	// content type and upserted by name on the server). VoiceAction is
	// carried | skipped | would-push (dry run); VoiceVersion is the stored
	// version when a synchronous upsert reported one, and 0 when the version
	// is the worker's to decide.
	VoiceProfile string `json:"voice_profile,omitempty"`
	VoiceAction  string `json:"voice_profile_action,omitempty"`
	VoiceVersion int    `json:"voice_profile_version,omitempty"`
	VoiceReason  string `json:"voice_profile_reason,omitempty"`

	// UndeclaredCollections names recipe-owned collections the server holds
	// that this push no longer declares. Reported so a recipe edit that drops
	// a collection is visible; the server keeps both the collection and the
	// content grouped under it.
	UndeclaredCollections []string `json:"undeclared_collections,omitempty"`

	// Translations is what the push did with the translations the project's
	// files have and the server had none of, and with those that somebody
	// corrected in the files. Nil when there were none.
	Translations *connector.PushedTranslations `json:"translations,omitempty"`

	// Merges is what the push left of the originals that somebody changed on
	// the server: the blocks that stay as the server has them, and those with
	// a conflict that a person decides. Nil when there were none.
	Merges *venue.PushMerges `json:"merges,omitempty"`

	PushItems

	// VerdictsRefused names the approvals the platform did not
	// accept, and the demotions it did not apply: the pusher held no review
	// permission for that language, or the workspace refuses a verdict on
	// work its author wrote. The content landed regardless, at translated for
	// a refused verdict and at the platform's own rung for a refused
	// demotion. VerdictsRetired counts the local records brought into line
	// with that answer.
	VerdictsRefused []venue.DecisionRefusal `json:"verdicts_refused,omitempty"`
	VerdictsRetired int                     `json:"verdicts_retired,omitempty"`
	// SourceApprovalsProposed counts, per language, the source approvals the
	// platform did not accept from the pusher and sent to a reviewer instead.
	// The local approval records stay until the reviewer decides.
	SourceApprovalsProposed []venue.ProposedApprovals `json:"source_approvals_proposed,omitempty"`
	// RejectionsRepeated counts the rejections the platform put on one more
	// text with the same words, which waits like the rejected one.
	RejectionsRepeated []venue.RepeatedRejections `json:"rejections_repeated,omitempty"`

	// RecipeGovernance is what the push did with the recipe's governance and
	// project settings. Nil when nothing travels for them.
	RecipeGovernance *RecipeGovernance `json:"recipe_governance,omitempty"`

	// Loop status (the recipe's server policy + web destinations): whether the
	// server converges on push, and where the pushed content lands.
	Converge   string `json:"converge,omitempty"` // on-push | manual | preview
	ProjectURL string `json:"project_url,omitempty"`
	ReviewURL  string `json:"review_url,omitempty"`
}

func (o PushOutput) FormatText(w io.Writer) error {
	if o.Stream != "" && o.Stream != "main" {
		fmt.Fprintf(w, "Stream: %s\n", o.Stream)
	}
	switch {
	case o.DryRun:
		fmt.Fprintf(w, "Would push %d blocks, %d words (scanned %d files)\n", o.BlocksPushed, o.WordCount, o.FilesScanned)
	case o.UpToDate:
		fmt.Fprintln(w, "Already up to date.")
	default:
		fmt.Fprintf(w, "Pushed %d blocks (%d uploaded), %d words (scanned %d files)\n", o.BlocksPushed, o.BlocksUploaded, o.WordCount, o.FilesScanned)
	}
	o.formatAssets(w)
	o.formatIngest(w)
	WriteTranslations(w, o.Translations, o.DryRun)
	WriteMerges(w, o.Merges)
	o.FormatItems(w)
	o.formatStructure(w)
	o.FormatVoice(w)
	o.formatUndeclared(w)
	o.formatConcepts(w)
	o.formatContext(w)
	o.formatContextLedger(w)
	o.formatPartsPending(w)
	o.FormatGovernance(w)
	o.FormatRecipeGovernance(w)
	o.formatLoopStatus(w)
	return nil
}

// RecipeGovernance is what a push did with the recipe's governance and
// project settings (host.GovernanceStage).
type RecipeGovernance struct {
	// State is agreed, unchanged, behind or written (host.GovernanceState).
	State string `json:"state"`
	// Write is the governance write the push carried, and Base the venue's
	// governance it was written over. Head is the newest governance this
	// checkout holds from the venue.
	Write string `json:"write,omitempty"`
	Base  string `json:"base,omitempty"`
	Head  string `json:"head,omitempty"`
	// MissingCommit is the git commit the server's governance came from, when
	// this clone does not have it and so cannot tell what changed since.
	MissingCommit string `json:"missing_commit,omitempty"`
	// Replaced names each setting of the server the write replaces, with the
	// server's value (`kapi push --replace-settings`).
	Replaced []string `json:"replaced,omitempty"`
	// DryRun reports that the write was decided and not sent.
	DryRun bool `json:"dry_run,omitempty"`
}

// FormatRecipeGovernance reports what the push did with the recipe's
// governance and project settings: a write it carried, or a venue whose
// governance kapi.yaml is behind. Silent when the two agree. Exported so
// `kapi up`'s push step reports the same lines.
func (o PushOutput) FormatRecipeGovernance(w io.Writer) {
	g := o.RecipeGovernance
	if g == nil {
		return
	}
	switch g.State {
	case "written":
		if g.DryRun {
			fmt.Fprintln(w, "Would send the governance and project settings in kapi.yaml.")
			g.formatReplaced(w, "They would replace")
			return
		}
		fmt.Fprintf(w, "Sent the governance and project settings in kapi.yaml (write %s). The server applies it for a member who may manage the project, and keeps anyone else's as a suggestion.\n",
			workspace.ShortOpID(g.Write))
		g.formatReplaced(w, "They replace")
	case "behind":
		fmt.Fprintf(w, "The server has other project settings than kapi.yaml (write %s). It keeps its own, and nothing in kapi.yaml was sent.\n",
			workspace.ShortOpID(g.Head))
		if g.MissingCommit != "" {
			fmt.Fprintf(w, "  The server's come from commit %.12s, which this clone does not have. Fetch the full history (fetch-depth: 0 for actions/checkout) and push again.\n", g.MissingCommit)
			return
		}
		fmt.Fprintln(w, "  `kapi push --replace-settings` sends yours in their place. Add --dry-run to see what differs first.")
	}
}

// replacedShown bounds the settings the text names. --json lists each one.
const replacedShown = 5

// formatReplaced names what the server had where the write replaces it.
func (g *RecipeGovernance) formatReplaced(w io.Writer, lead string) {
	if len(g.Replaced) == 0 {
		return
	}
	fmt.Fprintf(w, "  %s on the server: %s", lead, strings.Join(g.Replaced[:min(len(g.Replaced), replacedShown)], ", "))
	if n := len(g.Replaced) - replacedShown; n > 0 {
		fmt.Fprintf(w, ", and %d more", n)
	}
	fmt.Fprintln(w, ".")
}

// formatAssets reports the media that travelled with the blocks, and the
// media that did not, which is the point of the line. Each asset upload is best-effort
// so one refused blob does not abandon the content already stored, but a
// refusal that leaves no trace is an image the reader will never see and a
// transcript that says the push succeeded.
func (o PushOutput) formatAssets(w io.Writer) {
	defer connector.WriteAssetsTooLarge(w, o.AssetsTooLarge)
	defer connector.WriteFirstAssets(w, o.AssetsFirst)
	if o.AssetsPushed == 0 && o.AssetsFailed == 0 {
		return
	}
	if o.AssetsFailed == 0 {
		fmt.Fprintf(w, "Uploaded %d media asset(s)\n", o.AssetsPushed)
		return
	}
	fmt.Fprintf(w, "Uploaded %d media asset(s); %d FAILED and will be retried by the next push\n",
		o.AssetsPushed, o.AssetsFailed)
	for _, e := range o.AssetErrors {
		fmt.Fprintf(w, "  %s\n", e)
	}
}

// PushItems is what became of the files the server holds and the checkout does
// not have.
type PushItems struct {
	// Retired items left the project and keep their translations. While the
	// server has not confirmed the push they are the ones it was sent, and on
	// a dry run the ones it would retire.
	ItemsRetired int      `json:"items_retired,omitempty"`
	RetiredItems []string `json:"retired_items,omitempty"`
	// Returned items are files that came back, with their translations.
	ItemsReturned int      `json:"items_returned,omitempty"`
	ReturnedItems []string `json:"returned_items,omitempty"`
	// Kept items are missing here, and the push did not declare them removed:
	// no file matched their pattern, or git still tracks them.
	ItemsKept int      `json:"items_kept,omitempty"`
	KeptItems []string `json:"kept_items,omitempty"`
	// OutsideRecipe is what the server holds that no pattern of the recipe
	// mentions.
	OutsideRecipe *venue.PushOutside `json:"outside_recipe,omitempty"`
}

// FormatItems says what became of the files the server holds and the checkout
// does not have. Exported so `kapi up`'s push step reports the same lines.
func (o PushOutput) FormatItems(w io.Writer) {
	if n := len(o.RetiredItems); n > 0 {
		verb := "Retired"
		switch {
		case o.DryRun:
			verb = "Would retire"
		case o.Ingest != "applied":
			verb = "Retiring"
		}
		fmt.Fprintf(w, "%s %s whose source is gone: %s\n", verb, countFiles(n), nameSome(o.RetiredItems, n))
		if n == 1 {
			fmt.Fprintln(w, "  The server keeps its translations. Restore the file and push to bring them back")
		} else {
			fmt.Fprintln(w, "  The server keeps their translations. Restore a file and push to bring them back")
		}
	}
	if n := len(o.ReturnedItems); n > 0 {
		whose := "their"
		if n == 1 {
			whose = "its"
		}
		fmt.Fprintf(w, "Brought back %s with %s translations: %s\n", countFiles(n), whose, nameSome(o.ReturnedItems, n))
	}
	if n := len(o.KeptItems); n > 0 {
		fmt.Fprintf(w, "Kept %s on the server that this checkout does not have: %s\n", countFiles(n), nameSome(o.KeptItems, n))
		fmt.Fprintln(w, "  No file here matches their pattern, or git still tracks them")
	}
	if out := o.OutsideRecipe; out != nil && out.Count > 0 {
		fmt.Fprintf(w, "Left %s on the server that no pattern in kapi.yaml matches: %s\n", countFiles(out.Count), nameSome(out.Items, out.Count))
	}
}

// itemsNamed is how many files a line of the push report names. The JSON
// output lists every one.
const itemsNamed = 3

// countFiles renders a number of files.
func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// nameSome names the first of total files, and how many more there are.
func nameSome(names []string, total int) string {
	shown := names[:min(len(names), itemsNamed)]
	s := strings.Join(shown, ", ")
	if more := total - len(shown); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}

// formatIngest says what the server did with the upload, not what the client
// sent it. Silent on the applied case: a push that landed needs no annotation,
// and the two states worth a line are the two that mean "not yet stored".
func (o PushOutput) formatIngest(w io.Writer) {
	if line := IngestLine(o.Ingest, o.PushID); line != "" {
		fmt.Fprintln(w, line)
	}
}

// IngestLine says that a push the server took is not known to have landed, ""
// for one that has. Exported so `kapi up`'s push phase says the same.
func IngestLine(ingest, pushID string) string {
	switch ingest {
	case connector.IngestQueued:
		return fmt.Sprintf("The server is still applying push %s, and kapi has stopped waiting for it. `kapi status` shows what became of it", pushID)
	case connector.IngestUnknown:
		return fmt.Sprintf("The server took push %s, and kapi could not check whether it has been applied. Run `kapi status` to check again", pushID)
	}
	return ""
}

// WaitingLine says that a push waits for the server.
func WaitingLine(pushID string) string {
	return fmt.Sprintf("Waiting until the server has applied push %s.", pushID)
}

// FormatVoice appends the voice profile line: what the push did with the
// recipe-bound voice profile in the workspace. Silent when no profile
// travelled. Exported so `kapi up`'s push phase renders the exact same footer
// line.
func (o PushOutput) FormatVoice(w io.Writer) {
	if o.VoiceProfile == "" {
		return
	}
	switch o.VoiceAction {
	case "would-push":
		fmt.Fprintf(w, "Would send voice profile %q to the workspace\n", o.VoiceProfile)
	case "carried":
		fmt.Fprintf(w, "Voice profile: %q is in the workspace as this project has it\n", o.VoiceProfile)
	case "left":
		fmt.Fprintf(w, "Voice profile: %q lives in Bowrain, and this push left it as it is there. Edit it in Bowrain\n", o.VoiceProfile)
	case "skipped":
		fmt.Fprintf(w, "Voice profile: %q not pushed (%s)\n", o.VoiceProfile, o.VoiceReason)
	}
}

// formatUndeclared names the collections the server still holds under recipe
// ownership that this push stopped declaring. It says that nothing happened
// to them, because the alternative reading of a silent line here is that they
// were removed.
func (o PushOutput) formatUndeclared(w io.Writer) {
	if len(o.UndeclaredCollections) == 0 {
		return
	}
	fmt.Fprintf(w, "Collections on the server that kapi.yaml no longer declares (kept, with their content): %s\n",
		strings.Join(o.UndeclaredCollections, ", "))
}

// FormatGovernance names the verdicts the platform did not accept, one line per
// language and reason. A push that carried approvals it was not entitled to
// make still stored its content, so a silent report would read as "approved"
// to the one person in a position to notice otherwise. Exported so `kapi up`'s
// push phase renders the same lines.
func (o PushOutput) FormatGovernance(w io.Writer) {
	for _, p := range o.SourceApprovalsProposed {
		noun := "source approvals"
		if p.Count == 1 {
			noun = "source approval"
		}
		fmt.Fprintf(w, "%d %s sent for review\n", p.Count, noun)
	}
	for _, r := range o.RejectionsRepeated {
		says := "rejections in %s (%s) also apply to other blocks with the same words"
		if r.Count == 1 {
			says = "rejection in %s (%s) also applies to another block with the same words"
		}
		fmt.Fprintf(w, "%d "+says+"\n", r.Count, r.ItemName, r.Variant)
	}
	for _, r := range o.VerdictsRefused {
		fmt.Fprintf(w, "%d %s not accepted for %s: %s\n",
			r.Count, plural(r.Kind, r.Count), r.Locale, venue.ReasonLabel(r.Reason))
	}
	if o.VerdictsRetired > 0 {
		fmt.Fprintf(w, "%d local record(s) now match the platform; they will not be sent again\n",
			o.VerdictsRetired)
	}
}

// plural is the count-agreeing form of a verdict kind ("approval"/"approvals",
// "demotion"/"demotions").
func plural(kind string, n int) string {
	if n == 1 {
		return kind
	}
	return kind + "s"
}

// ConvergePreview is PushOutput.Converge for a preview push, which lands in an
// overlay stream: the server recycles and checks it and drafts
// nothing.
const ConvergePreview = "preview"

// formatLoopStatus closes a real push with what the server does next under the
// project's convergence policy, and where to follow the work. Silent on dry
// runs and no-op pushes, which gave the server nothing to do.
func (o PushOutput) formatLoopStatus(w io.Writer) {
	if o.DryRun || o.UpToDate {
		return
	}
	if o.Converge == "" && o.ProjectURL == "" {
		return
	}
	fmt.Fprintln(w)
	switch o.Converge {
	case "on-push":
		fmt.Fprintln(w, "The server now translates and checks what you pushed. What needs a person waits in Review")
	case "manual":
		fmt.Fprintln(w, "The server waits. Run 'kapi up', or start a run in the web app, to translate what you pushed")
	case ConvergePreview:
		fmt.Fprintln(w, "Preview: content memory fills the blocks it contains and checks run. Nothing is drafted with AI")
	}
	if o.ProjectURL != "" {
		fmt.Fprintf(w, "Project: %s\n", o.ProjectURL)
	}
	if o.ReviewURL != "" {
		fmt.Fprintf(w, "Review:  %s\n", o.ReviewURL)
	}
}

// formatConcepts appends the concept-sync summary: ordinary edits applied
// directly, and any governed edits proposed in a change-set (with its review
// link).
func (o PushOutput) formatConcepts(w io.Writer) {
	if o.ConceptsApplied > 0 || o.RelationsApplied > 0 {
		verb := "applied"
		if o.DryRun {
			verb = "would apply"
		}
		fmt.Fprintf(w, "Terms: %s %d concept edit(s) and %d relation edit(s) directly\n",
			verb, o.ConceptsApplied, o.RelationsApplied)
	}
	if o.TermsSuggested > 0 {
		fmt.Fprintf(w, "Terms: saved %d edit(s) as suggestions. A reviewer decides them\n", o.TermsSuggested)
	}
	if o.ConceptsProposed > 0 {
		verb := "proposed"
		if o.DryRun {
			verb = "would propose"
		}
		if o.ChangesetUnchanged {
			verb = "already proposed"
		}
		fmt.Fprintf(w, "Terms: %s %d governed edit(s) in a change-set", verb, o.ConceptsProposed)
		if o.ChangesetID != "" {
			fmt.Fprintf(w, " (%s)", o.ChangesetID)
		}
		if o.ChangesetUnchanged {
			fmt.Fprint(w, ", unchanged since the last push, still in review")
		}
		fmt.Fprintln(w)
	}
	if len(o.TermsWaiting) > 0 {
		if len(o.TermsWaiting) == 1 {
			fmt.Fprint(w, "Terms: 1 term waits for review")
		} else {
			fmt.Fprintf(w, "Terms: %d terms wait for review", len(o.TermsWaiting))
		}
		if o.ChangesetID != "" {
			fmt.Fprintf(w, " in change-set %s", o.ChangesetID)
		}
		fmt.Fprintf(w, ": %s\n", strings.Join(o.TermsWaiting, ", "))
	}
	if (o.ConceptsProposed > 0 || len(o.TermsWaiting) > 0) && o.ChangesetURL != "" {
		fmt.Fprintf(w, "Review it at %s\n", o.ChangesetURL)
	}
}

// formatStructure reports the collections the push declared.
func (o PushOutput) formatStructure(w io.Writer) {
	if o.CollectionsDeclared == 0 {
		return
	}
	verb := "declared"
	if o.DryRun {
		verb = "would declare"
	}
	fmt.Fprintf(w, "Structure: %s %d collection(s)\n", verb, o.CollectionsDeclared)
}

// formatContext reports the context the push read. formatContextLedger
// reports what it sent.
func (o PushOutput) formatContext(w io.Writer) {
	if o.Context == nil {
		return
	}
	read := *o.Context
	read.Sent, read.LeftToReview, read.OutsideRegion, read.InEffect = 0, nil, nil, nil
	connector.WriteContext(w, &read)
}

// formatContextLedger reports the context ledger part, what of it took effect
// without a reviewer, and the terms the push sent for a point outside the
// pusher's region.
func (o PushOutput) formatContextLedger(w io.Writer) {
	if o.Context != nil {
		defer connector.WriteOutsideRegion(w, o.Context.OutsideRegion)
	}
	if o.ContextObjects == 0 {
		return
	}
	verb := "stored"
	if o.DryRun {
		verb = "would store"
	}
	fmt.Fprintf(w, "Context: %s %d recorded operation(s) in %d object(s)", verb, o.ContextOperations, o.ContextObjects)
	if o.ContextBound {
		fmt.Fprint(w, ", and bound the server project's context to this project")
	}
	fmt.Fprintln(w)
	if o.Context != nil {
		connector.WriteInEffect(w, o.Context.InEffect)
		connector.WriteLeftToReview(w, o.Context.LeftToReview)
	}
}

// formatPartsPending says that the terms and context counts above are what
// the push carried, not what the server confirmed.
func (o PushOutput) formatPartsPending(w io.Writer) {
	if !o.PartsPending {
		return
	}
	fmt.Fprintln(w, "The server has not confirmed the terms and context above yet; they apply with the content or not at all")
}

// ConfigOutput represents the result of kapi config.
type ConfigOutput struct {
	Path   string `json:"path,omitempty"`
	Key    string `json:"key,omitempty"`
	Value  string `json:"value,omitempty"`
	Action string `json:"action,omitempty"` // "path", "get", "set"
}

func (o ConfigOutput) FormatText(w io.Writer) error {
	switch o.Action {
	case "set":
		fmt.Fprintf(w, "Set %s = %s in %s\n", o.Key, o.Value, o.Path)
	case "get":
		fmt.Fprintln(w, o.Value)
	case "path":
		fmt.Fprintln(w, o.Path)
	}
	return nil
}

// AuthLoginOutput represents the result of kapi auth login.
type AuthLoginOutput struct {
	Server string `json:"server"`
	User   string `json:"user,omitempty"`
}

func (o AuthLoginOutput) FormatText(w io.Writer) error {
	if o.User != "" {
		fmt.Fprintf(w, "Logged in as %s\n", o.User)
	} else {
		fmt.Fprintln(w, "Login successful! Token saved.")
	}
	return nil
}

// AuthLogoutOutput represents the result of kapi auth logout.
type AuthLogoutOutput struct {
	WasLoggedIn bool `json:"was_logged_in"`
}

func (o AuthLogoutOutput) FormatText(w io.Writer) error {
	if o.WasLoggedIn {
		fmt.Fprintln(w, "Logged out. Token removed.")
	} else {
		fmt.Fprintln(w, "No stored token found.")
	}
	return nil
}

// AuthClaimOutput represents the result of kapi auth claim.
type AuthClaimOutput struct {
	ProjectID     string `json:"project_id"`
	WorkspaceSlug string `json:"workspace_slug"`
	// AlreadyClaimed is set when the project was claimed before, in a browser
	// or by somebody else, and the command connected the checkout to it.
	AlreadyClaimed bool `json:"already_claimed,omitempty"`
}

func (o AuthClaimOutput) FormatText(w io.Writer) error {
	if o.AlreadyClaimed {
		fmt.Fprintf(w, "The project was already claimed. This checkout is now connected to it in workspace %s\n", o.WorkspaceSlug)
	} else {
		fmt.Fprintf(w, "Project claimed into workspace %s\n", o.WorkspaceSlug)
	}
	fmt.Fprintf(w, "Project ID: %s\n", o.ProjectID)
	return nil
}

// TokenCreateOutput represents the result of kapi auth token create.
type TokenCreateOutput struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Tool        string     `json:"tool,omitempty"`
	Token       string     `json:"token"`
	TokenPrefix string     `json:"token_prefix"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

func (o TokenCreateOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Token created: %s\n", o.Name)
	if o.Tool != "" {
		fmt.Fprintf(w, "Tool:   %s\n", o.Tool)
	}
	fmt.Fprintf(w, "ID:     %s\n", o.ID)
	fmt.Fprintf(w, "Prefix: %s\n", o.TokenPrefix)
	if o.ExpiresAt != nil {
		fmt.Fprintf(w, "Expires: %s\n", o.ExpiresAt.Format("2006-01-02 15:04:05"))
	}
	fmt.Fprintf(w, "\n  %s\n\n", o.Token)
	fmt.Fprintln(w, "Save this token. It will not be shown again.")
	return nil
}

// TokenListOutput represents the result of kapi auth token list.
type TokenListOutput struct {
	Tokens []TokenEntry `json:"tokens"`
}

// TokenEntry represents a single API token in list output.
type TokenEntry struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Tool        string     `json:"tool,omitempty"`
	IssuedBy    string     `json:"issued_by,omitempty"`
	TokenPrefix string     `json:"token_prefix"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (o TokenListOutput) FormatText(w io.Writer) error {
	if len(o.Tokens) == 0 {
		fmt.Fprintln(w, "No API tokens.")
		return nil
	}

	t := NewTable(w).Accent(0).Headers("NAME", "TOOL", "ISSUED BY", "PREFIX", "LAST USED", "EXPIRES", "ID")
	s := t.Styles()

	for _, tok := range o.Tokens {
		lastUsed := s.Muted.Render("never")
		if tok.LastUsedAt != nil {
			lastUsed = tok.LastUsedAt.Format("2006-01-02 15:04")
		}
		expires := s.Muted.Render("never")
		if tok.ExpiresAt != nil {
			expires = tok.ExpiresAt.Format("2006-01-02 15:04")
		}
		tool, issuer := s.Muted.Render("-"), s.Muted.Render("-")
		if tok.Tool != "" {
			tool, issuer = tok.Tool, tok.IssuedBy
		}
		t.Row(tok.Name, tool, issuer, tok.TokenPrefix, lastUsed, expires, s.Dim(tok.ID))
	}
	t.Render()

	fmt.Fprintln(w)
	Note(w, "%d token(s)", len(o.Tokens))
	return nil
}

// TokenDeleteOutput represents the result of kapi auth token delete.
type TokenDeleteOutput struct {
	ID string `json:"id"`
}

func (o TokenDeleteOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Token %s deleted.\n", o.ID)
	return nil
}

// PresetsValidateOutput represents the result of preset validation.
type PresetsValidateOutput struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
}

func (p PresetsValidateOutput) FormatText(w io.Writer) error {
	if p.Valid {
		fmt.Fprintln(w, "All presets and overrides are valid.")
		return nil
	}
	fmt.Fprintf(w, "Found %d validation error(s):\n", len(p.Errors))
	for _, e := range p.Errors {
		fmt.Fprintf(w, "  - %s\n", e)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Stream types
// ---------------------------------------------------------------------------

// StreamEntry represents a single stream in list output.
type StreamEntry struct {
	Name        string `json:"name"`
	Parent      string `json:"parent,omitempty"`
	Description string `json:"description,omitempty"`
	Archived    bool   `json:"archived,omitempty"`
	Active      bool   `json:"active,omitempty"`
}

// StreamListOutput represents the result of kapi stream list.
type StreamListOutput struct {
	Streams []StreamEntry `json:"streams"`
}

func (o StreamListOutput) FormatText(w io.Writer) error {
	if len(o.Streams) == 0 {
		fmt.Fprintln(w, "No streams.")
		return nil
	}

	// The leading column carries the active-stream marker, as `git branch` does.
	t := NewTable(w).Accent(1).Headers("", "NAME", "PARENT", "STATE", "DESCRIPTION")
	s := t.Styles()

	for _, st := range o.Streams {
		marker := ""
		if st.Active {
			marker = s.Accent.Render("*")
		}
		state := s.Success.Render("active")
		if st.Archived {
			state = s.Warn.Render("archived")
		}
		t.Row(marker, termtext.Plain(st.Name, 0), s.Dim(termtext.Plain(st.Parent, 0)), state, s.Text(termtext.Plain(st.Description, 0)))
	}
	t.Render()

	fmt.Fprintln(w)
	Note(w, "%d stream(s)", len(o.Streams))
	return nil
}

// StreamCreateOutput represents the result of kapi stream create.
type StreamCreateOutput struct {
	Name        string `json:"name"`
	Parent      string `json:"parent"`
	Description string `json:"description,omitempty"`
}

func (o StreamCreateOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Created stream %q (parent: %s)\n", o.Name, termtext.Plain(o.Parent, 0))
	if o.Description != "" {
		fmt.Fprintf(w, "Description: %s\n", termtext.Plain(o.Description, 0))
	}
	fmt.Fprintf(w, "\nSwitch to it with: kapi push --stream %s\n", termtext.ShellArg(o.Name))
	return nil
}

// StreamTagOutput represents the result of kapi stream tag.
type StreamTagOutput struct {
	Name     string `json:"name"`
	Stream   string `json:"stream"`
	Kind     string `json:"kind"`
	Cursor   int64  `json:"cursor"`
	Snapshot bool   `json:"snapshot"`
}

func (o StreamTagOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Tagged the translations of stream %s as release %s\n", termtext.Plain(o.Stream, 0), termtext.Plain(o.Name, 0))
	fmt.Fprintf(w, "\nPull them again with: kapi pull --at %s\n", termtext.ShellArg(o.Name))
	return nil
}

// StreamDiffOutput is how a stream and its parent differ, the answer of kapi
// stream diff. Added, Modified and Removed count every change.
type StreamDiffOutput struct {
	Stream   string            `json:"stream"`
	Parent   string            `json:"parent"`
	Added    int               `json:"added"`
	Modified int               `json:"modified"`
	Removed  int               `json:"removed"`
	Changes  []DiffChangeEntry `json:"changes"`

	// TextLimit is how many changes the text output lists, 0 for all of them.
	TextLimit int `json:"-"`
}

// DiffChangeEntry is one text or translation that reads differently in a stream
// and its parent, or that only one of them has.
type DiffChangeEntry struct {
	ChangeType string `json:"change_type"` // added, modified or removed
	Document   string `json:"document"`
	Block      string `json:"block"`
	// Locale is the language of a translation, empty for the text itself.
	Locale string `json:"locale,omitempty"`
	Source string `json:"source"`
	Text   string `json:"text,omitempty"` // the translation
	Was    string `json:"was,omitempty"`  // what the parent says, where the two differ
}

func (o StreamDiffOutput) FormatText(w io.Writer) error {
	total := o.Added + o.Modified + o.Removed
	stream, parent := termtext.Plain(o.Stream, 0), termtext.Plain(o.Parent, 0)
	if total == 0 {
		fmt.Fprintf(w, "%s has the same content as %s.\n", stream, parent)
		return nil
	}
	fmt.Fprintf(w, "%s compared with %s: %s\n", stream, parent, differences(stream, parent, o.Added, o.Modified, o.Removed))

	shown := o.Changes
	if shared.Summarized(o.TextLimit, len(shown)) {
		shown = shown[:o.TextLimit]
	}
	s := Theme(w)
	for i, c := range shown {
		sameDocument := i > 0 && shown[i-1].Document == c.Document
		if !sameDocument {
			fmt.Fprintf(w, "\n%s\n", termtext.Plain(c.Document, 0))
		}
		sign := renderChange(s, c.ChangeType, map[string]string{"added": "+", "removed": "-", "modified": "~"}[c.ChangeType])
		indent := "  "
		if c.Locale == "" {
			fmt.Fprintf(w, "  %s %s\n", sign, words(c.Source))
		} else {
			// The translations of a text stand under it.
			if !sameDocument || shown[i-1].Block != c.Block {
				fmt.Fprintln(w, "    "+s.Muted.Render(words(c.Source)))
			}
			indent = "      "
			fmt.Fprintf(w, "%s%s %s  %s\n", indent, sign, termtext.Plain(c.Locale, 0), words(c.Text))
		}
		if c.ChangeType == "modified" {
			fmt.Fprintln(w, indent+"    "+s.Muted.Render("was: "+words(c.Was)))
		}
	}
	if left := total - len(shown); left > 0 {
		fmt.Fprintln(w)
		shared.WriteNotShown(w, left, "difference", "differences")
	}
	return nil
}

// words writes a text on one line. A text that holds inline codes alone has none.
func words(text string) string {
	if strings.TrimSpace(text) == "" {
		return "(no words)"
	}
	return termtext.Plain(text, 0)
}

// differences says how many differences there are between a stream and its parent,
// and of what kind.
func differences(stream, parent string, added, modified, removed int) string {
	var parts []string
	for _, k := range []struct {
		n    int
		what string
	}{{added, "only in " + stream}, {modified, "different"}, {removed, "only in " + parent}} {
		if k.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", k.n, k.what))
		}
	}
	total := added + modified + removed
	noun := "differences"
	if total == 1 {
		noun = "difference"
	}
	return fmt.Sprintf("%d %s (%s)", total, noun, joinComma(parts))
}

// renderChange colors text by diff convention for the given change type:
// additions read as success, edits as a warning, deletions as an error.
func renderChange(s *Styles, change, text string) string {
	switch change {
	case "added":
		return s.Success.Render(text)
	case "changed", "modified":
		return s.Warn.Render(text)
	case "removed":
		return s.Error.Render(text)
	default:
		return s.Muted.Render(text)
	}
}

// StreamMergeOutput represents the result of kapi stream merge.
type StreamMergeOutput struct {
	Stream         string `json:"stream"`
	MergedBlocks   int    `json:"merged_blocks"`
	AddedBlocks    int    `json:"added_blocks"`
	ModifiedBlocks int    `json:"modified_blocks"`
	RemovedBlocks  int    `json:"removed_blocks"`
	DryRun         bool   `json:"dry_run,omitempty"`
}

func (o StreamMergeOutput) FormatText(w io.Writer) error {
	if o.DryRun {
		fmt.Fprintf(w, "Dry run: would merge %d blocks from %q:\n", o.MergedBlocks, o.Stream)
	} else {
		fmt.Fprintf(w, "Merged %d blocks from %q:\n", o.MergedBlocks, o.Stream)
	}
	fmt.Fprintf(w, "  Added:    %d\n", o.AddedBlocks)
	fmt.Fprintf(w, "  Modified: %d\n", o.ModifiedBlocks)
	fmt.Fprintf(w, "  Removed:  %d\n", o.RemovedBlocks)
	return nil
}

// StreamArchiveOutput represents the result of kapi stream archive.
type StreamArchiveOutput struct {
	Stream string `json:"stream"`
}

func (o StreamArchiveOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Archived stream %q\n", o.Stream)
	return nil
}

// StreamStatusOutput represents the result of kapi stream status.
type StreamStatusOutput struct {
	Stream      string `json:"stream"`
	Parent      string `json:"parent,omitempty"`
	Description string `json:"description,omitempty"`
	Archived    bool   `json:"archived,omitempty"`
	Active      bool   `json:"active"`
	Exists      bool   `json:"exists"`
	// Ahead counts the texts and translations that differ between this stream and
	// its parent, in either of them. -1 when unknown.
	Ahead int `json:"ahead"`
	// Behind counts remote changes available to pull into the local checkout.
	// -1 when unknown but more are available.
	Behind int `json:"behind"`
	// PendingPush counts blocks changed locally but not yet pushed.
	PendingPush int `json:"pending_push"`
	// AddedVsParent / ModifiedVsParent / RemovedVsParent break down Ahead.
	AddedVsParent    int `json:"added_vs_parent"`
	ModifiedVsParent int `json:"modified_vs_parent"`
	RemovedVsParent  int `json:"removed_vs_parent"`
}

func (o StreamStatusOutput) FormatText(w io.Writer) error {
	stream, parent := termtext.Plain(o.Stream, 0), termtext.Plain(o.Parent, 0)
	fmt.Fprintf(w, "Stream: %s", stream)
	if o.Active {
		fmt.Fprint(w, " (active)")
	}
	fmt.Fprintln(w)

	if !o.Exists {
		if o.Stream == "main" {
			fmt.Fprintln(w, "State:  main (base stream)")
		} else {
			fmt.Fprintln(w, "State:  not created on the server yet")
			fmt.Fprintf(w, "  Create it with: kapi stream create %s\n", termtext.ShellArg(o.Stream))
			return nil
		}
	} else {
		if o.Parent != "" {
			fmt.Fprintf(w, "Parent: %s\n", parent)
		}
		state := "active"
		if o.Archived {
			state = "archived"
		}
		fmt.Fprintf(w, "State:  %s\n", state)
		if o.Description != "" {
			fmt.Fprintf(w, "Description: %s\n", termtext.Plain(o.Description, 0))
		}
	}

	if o.Parent != "" {
		switch {
		case o.Ahead < 0:
			fmt.Fprintf(w, "Compared with %s: they differ\n", parent)
		case o.Ahead > 0:
			fmt.Fprintf(w, "Compared with %s: %s\n", parent, differences(stream, parent, o.AddedVsParent, o.ModifiedVsParent, o.RemovedVsParent))
		default:
			fmt.Fprintf(w, "Compared with %s: no differences\n", parent)
		}
	}

	if o.Behind < 0 {
		fmt.Fprintln(w, "Behind: remote changes available")
	} else if o.Behind > 0 {
		fmt.Fprintf(w, "Behind: %d remote change(s) to pull\n", o.Behind)
	}

	if o.PendingPush > 0 {
		fmt.Fprintf(w, "Pending push: %d block(s) changed locally\n", o.PendingPush)
	}

	return nil
}

// joinComma joins parts with ", ".
func joinComma(parts []string) string {
	return strings.Join(parts, ", ")
}

// ---------------------------------------------------------------------------
// Diff (local vs remote) types
// ---------------------------------------------------------------------------

// DiffBlockEntry is a single changed block in a diff.
type DiffBlockEntry struct {
	BlockID string `json:"block_id"`
	Name    string `json:"name,omitempty"`
	Preview string `json:"preview,omitempty"`
	Change  string `json:"change"` // "added", "changed", "removed"
}

// DiffFileEntry groups changed blocks for a single file.
type DiffFileEntry struct {
	Path    string           `json:"path"`
	Format  string           `json:"format,omitempty"`
	Added   int              `json:"added"`
	Changed int              `json:"changed"`
	Removed int              `json:"removed"`
	Blocks  []DiffBlockEntry `json:"blocks,omitempty"`
}

// DiffOutput represents the result of kapi diff.
type DiffOutput struct {
	Project     ProjectInfo     `json:"project"`
	Stream      string          `json:"stream,omitempty"`
	Files       []DiffFileEntry `json:"files"`
	Added       int             `json:"added"`
	Changed     int             `json:"changed"`
	Removed     int             `json:"removed"`
	PendingPull int             `json:"pending_pull"`
	// Verbose controls whether per-block detail is printed in text output.
	Verbose bool `json:"-"`
	// Connected reports whether a server is configured. Diff still computes
	// local-vs-cache deltas without a server, but reports that explicitly.
	Connected bool `json:"connected"`
}

func (o DiffOutput) FormatText(w io.Writer) error {
	if o.Stream != "" && o.Stream != "main" {
		fmt.Fprintf(w, "Stream: %s\n", o.Stream)
	}

	if len(o.Files) == 0 {
		if !o.Connected {
			fmt.Fprintln(w, "No local changes since the last sync.")
			fmt.Fprintln(w, "  (no server configured, comparing against the local sync cache)")
		} else if o.PendingPull != 0 {
			printPendingPull(w, o.PendingPull)
		} else {
			fmt.Fprintln(w, "No changes. Local and remote are in sync.")
		}
		return nil
	}

	// Per-file summary (git diff --stat style). Verbose nests each file's blocks
	// under it, which is a tree rather than a table, so it prints its own rows.
	if o.Verbose {
		s := Theme(w)
		for _, f := range o.Files {
			fmt.Fprintf(w, "  %s  %s\n", f.Path, diffStat(f.Added, f.Changed, f.Removed))
			for _, b := range f.Blocks {
				sigil := renderChange(s, b.Change, changeSigil(b.Change))
				label := b.Name
				if label == "" {
					label = b.BlockID
				}
				if b.Preview != "" {
					fmt.Fprintf(w, "      %s %s: %s\n", sigil, label, s.Dim(b.Preview))
				} else {
					fmt.Fprintf(w, "      %s %s\n", sigil, label)
				}
			}
		}
	} else {
		t := NewTable(w).Accent(0).Headers("FILE", "CHANGES")
		for _, f := range o.Files {
			t.Row(f.Path, diffStat(f.Added, f.Changed, f.Removed))
		}
		t.Render()
	}

	fmt.Fprintf(w, "\n%d file(s) changed: ", len(o.Files))
	fmt.Fprintln(w, diffStat(o.Added, o.Changed, o.Removed))

	if o.PendingPull != 0 {
		printPendingPull(w, o.PendingPull)
	}

	if !o.Verbose {
		fmt.Fprintln(w)
		Note(w, "Use --verbose to see changed block ids/keys.")
	}
	return nil
}

func printPendingPull(w io.Writer, pending int) {
	if pending < 0 {
		fmt.Fprintln(w, "Remote: changes available to pull")
	} else if pending > 0 {
		fmt.Fprintf(w, "Remote: %d change(s) available to pull\n", pending)
	}
}

// diffStat renders a compact "+a ~c -r" style change summary.
func diffStat(added, changed, removed int) string {
	parts := []string{}
	if added > 0 {
		parts = append(parts, fmt.Sprintf("+%d", added))
	}
	if changed > 0 {
		parts = append(parts, fmt.Sprintf("~%d", changed))
	}
	if removed > 0 {
		parts = append(parts, fmt.Sprintf("-%d", removed))
	}
	if len(parts) == 0 {
		return "no changes"
	}
	return strings.Join(parts, " ")
}

// changeSigil maps a change type to a one-character sigil.
func changeSigil(change string) string {
	switch change {
	case "added":
		return "+"
	case "changed":
		return "~"
	case "removed":
		return "-"
	default:
		return "?"
	}
}

// WorkspaceItem is a single workspace in WorkspaceListOutput.
type WorkspaceItem struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Type string `json:"type,omitempty"`
}

// WorkspaceListOutput lists the workspaces a user can access.
type WorkspaceListOutput struct {
	Server     string          `json:"server,omitempty"`
	Workspaces []WorkspaceItem `json:"workspaces"`
}

func (o WorkspaceListOutput) FormatText(w io.Writer) error {
	if len(o.Workspaces) == 0 {
		fmt.Fprintln(w, "No workspaces found.")
		return nil
	}
	for _, ws := range o.Workspaces {
		line := ws.Slug
		if ws.Name != "" && ws.Name != ws.Slug {
			line = fmt.Sprintf("%s (%s)", ws.Slug, ws.Name)
		}
		if ws.Type == "personal" {
			line += " [personal]"
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

// WorkspaceCreateOutput represents the result of kapi workspace create.
type WorkspaceCreateOutput struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

func (o WorkspaceCreateOutput) FormatText(w io.Writer) error {
	fmt.Fprintf(w, "Workspace created: %s", o.Slug)
	if o.Name != "" && o.Name != o.Slug {
		fmt.Fprintf(w, " (%s)", o.Name)
	}
	fmt.Fprintln(w)
	return nil
}
