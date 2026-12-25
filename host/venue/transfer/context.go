package transfer

import (
	"context"
	"encoding/json"
	"fmt"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"

	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
)

// contextsync.go builds the context content type a push carries: the
// collections the recipe declares, the point each occupies in the project's
// context space, and the governance resolved for that point.
//
// Carrying the governance inside the push makes one push one consistent state:
// the worker reconciles the collections and upserts their voices in the same
// job that stores the blocks.
//
// The worker matches a profile by name within the workspace and creates one
// the workspace does not hold. One it holds is left as it is
// (VoiceActionLeft).

// PushVoiceResult holds what the governance half of a push amounted to.
type PushVoiceResult struct {
	Name    string // profile name
	Action  string // carried | left (VoiceActionLeft) | skipped | would-push (dry run)
	Version int    // stored profile version after the action (0 when unknown)
	Reason  string // set when Action == "skipped"
}

// VoiceActionLeft is the action of a profile the venue already held and left
// as it was.
const VoiceActionLeft = "left"

// BuildPushContext resolves the recipe's declared context into the entries a
// push carries, and reports what happened to the governance.
//
// Exported because a push arrives by two routes and both must declare the same
// context. `kapi-bowrain push` runs the cobra command below. `kapi push` is
// dispatched over the daemon RPC to the daemon's Push handler, which has a
// project and a connector but none of this command's plumbing. A push with no
// context hash on the wire makes no claim about the declared context.
//
// A dry run resolves everything and returns the entries without a caller ever
// sending them, so `--dry-run` reports the governance it would carry.
//
// Returns (nil, nil, nil) when the project is not connected to a server: there
// is no context to reconcile against, and this is not an error, the same
// silent skip the terminology push makes.
func BuildPushContext(ctx context.Context, app *host.App, proj *bproject.Project, dryRun bool) (*apiclient.PushContext, *PushVoiceResult, error) {
	if app == nil || proj == nil || proj.Recipe == nil {
		return nil, nil, nil
	}

	kapiProject := &proj.Recipe.KapiProject
	store, release, err := app.ProjectVoiceStore(ctx, proj.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("open the project's voice store: %w", err)
	}
	defer release()

	// Profiles are carried once per distinct name: several collections
	// governed by one voice cost one copy of it on the wire, and the entries
	// after the first identify it by name alone.
	carried := map[string]bool{}
	var entries []*pb.SyncContextEntry
	var voiceResult *PushVoiceResult
	bare := false

	for i := range kapiProject.Collections {
		coll := &kapiProject.Collections[i]
		if coll.Name == "" {
			// A bare entry declares no collection, so there is nothing to
			// reconcile: its files sync ungrouped, governed by the project's
			// default point (defaultPointVoice).
			bare = true
			continue
		}

		// The point is resolved at the run's instant, through the same seam a
		// run and a check use, so a push carries the governance actually in
		// force: a profile outside its validity window governs nothing, and the
		// coordinates fall through with it.
		point := app.GovernancePointFor(coll.Name, "")
		profile, governance, _, found, err := app.LoadCollectionVoice(ctx, kapiProject, proj.Root, host.VoiceResolveOptions{
			Point: point,
			Store: store,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("resolve governance for collection %q: %w", coll.Name, err)
		}
		app.NoteGovernance(nil, governance)

		// The point this collection sits at (CoordinatesAt): the project's
		// declared defaults, overlaid with the structural axes the resolved
		// governance names, then with whatever the collection declares for
		// itself. A collection carries one point, so no item refines it here.
		entry := &pb.SyncContextEntry{
			Name:        coll.Name,
			Coordinates: kapiProject.CoordinatesAt(point, governance),
			Owner:       venue.ContextOwnerRecipe,
			SourceOnly:  coll.SourceOnly,
		}
		// Normal travels as empty, so a recipe that sets no priority sends
		// what it sent before the field existed.
		if pr := kapiProject.PriorityOf(coll); pr != project.PriorityNormal {
			entry.Priority = pr
		}
		if governance != nil {
			entry.Channel = governance.Channel
		}
		// Where this collection's strings can be read in place. A repository
		// fact the server cannot derive, so it travels with the collection's
		// other declared facts rather than being configured twice.
		if preview := bproject.CollectionPreview(coll); preview != nil {
			entry.Preview = &pb.SyncPreviewSource{
				Kind: string(preview.Kind),
				Url:  preview.URL,
			}
		}

		if found && voiceResult == nil {
			voiceResult = &PushVoiceResult{Name: profile.Name, Action: voiceAction(dryRun)}
		}
		if found {
			entry.VoiceProfile = profile.Name
			if !carried[profile.Name] {
				authored, merr := json.Marshal(profile)
				if merr != nil {
					return nil, nil, fmt.Errorf("encode voice profile %q: %w", profile.Name, merr)
				}
				entry.VoiceProfileJson = authored
				carried[profile.Name] = true
				// The operation that recorded the write, so the server keeps
				// its author rather than recording the pusher. A ledger that
				// cannot be read leaves it empty: the profile still lands, as
				// the pusher's write.
				if op, rerr := app.RecordedVoiceWrite(ctx, proj.Root, profile); rerr == nil {
					entry.VoiceOp = op
				}
			}
		}
		entries = append(entries, entry)
	}
	if bare && voiceResult == nil {
		res, err := defaultPointVoice(ctx, app, proj, store)
		if err != nil {
			return nil, nil, err
		}
		voiceResult = res
	}

	// A recipe that declares no collections still makes a claim, the empty one,
	// which is what lets a recipe that just dropped its last collection be
	// told the server still holds it. Only a caller with no recipe at all
	// (a nil PushContext) says nothing.
	//
	// The recipe's project settings travel in the same governance write as
	// its governance document, so a person who may manage the project puts
	// its converge policy, translate_after level and term rules in force on
	// the venue, and anyone else's change stands as a suggestion.
	pushCtx := apiclient.NewPushContext(entries)
	settings, err := proj.Recipe.ProjectSettings(proj.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve the project settings in kapi.yaml: %w", err)
	}
	pushCtx.Settings = settings
	// The recipe's governance part is one document, so the venue resolves
	// governance at any point (a content item's constraints, a profile's
	// window, a typed axis) through the resolver a run uses. The push records
	// it, with the settings, as a governance write (stageRecipeGovernance).
	if pushCtx.Governance, _, err = project.EncodeGovernance(kapiProject); err != nil {
		return nil, nil, err
	}
	return pushCtx, voiceResult, nil
}

// defaultPointVoice resolves the voice the project's default point binds, which
// governs the files of the recipe's bare entries. A push carries a voice
// profile only on a named collection's entry, so this one does not travel.
// The push reports it as skipped, with the reason, and fails the way a named
// collection does when this machine's store does not hold it. Without this, a
// recipe of bare entries would name a voice in its governance and send no
// profile, and say nothing about it.
func defaultPointVoice(ctx context.Context, app *host.App, proj *bproject.Project, store coreprofile.Store) (*PushVoiceResult, error) {
	profile, _, _, found, err := app.LoadCollectionVoice(ctx, &proj.Recipe.KapiProject, proj.Root, host.VoiceResolveOptions{
		Point: app.GovernancePointFor("", ""),
		Store: store,
	})
	if err != nil {
		return nil, fmt.Errorf("resolve governance for the project's default point: %w", err)
	}
	if !found {
		return nil, nil
	}
	return &PushVoiceResult{
		Name:   profile.Name,
		Action: "skipped",
		Reason: "no named collection carries it; give a collection in kapi.yaml a name: to push the voice that governs it",
	}, nil
}

// voiceAction names what a push does to the governance it carries. There is no
// created/updated/unchanged distinction to report here, and that is the honest
// consequence of folding the upsert into the push: the worker decides which of
// those it was, after the client has gone.
func voiceAction(dryRun bool) string {
	if dryRun {
		return "would-push"
	}
	return "carried"
}
