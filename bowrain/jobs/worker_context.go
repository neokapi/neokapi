package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	coreprofile "github.com/neokapi/neokapi/core/profile"

	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// The context content type's server half: turning the collections a recipe
// declares into rows the resolution path reads.
//
// A declared collection gets a store.Collection row, and the governance
// resolved for its point is written into Collection.ConnectorConfig, which
// bowrain/core/voicescope reads to decide which voice governs the content.
//
// Two properties the tests pin:
//
//   - IDEMPOTENT. An entry whose stored context hash is unchanged is left
//     alone, so UpdatedAt says when the collection last changed.
//   - NON-DESTRUCTIVE. A collection the recipe no longer declares is reported
//     and left standing, because deleting it would take the content grouped
//     under it.

// contextReconcileResult counts what a reconcile did, for the log line and the
// push-completed event.
type contextReconcileResult struct {
	Created   []string
	Updated   []string
	Claimed   []string
	Unchanged []string
	// Undeclared lists recipe-owned collections the server holds that this push
	// did not declare. Reported, never deleted.
	Undeclared []string
	// ProfileIDs maps collection name → the brand-hub profile id bound to it,
	// so the caller can see what governance actually landed.
	ProfileIDs map[string]string
	// Changes lists the collections this push added and the ones whose
	// coordinates it moved, with the coordinates before and after, for the
	// recipe.changed event.
	Changes []platev.CollectionChange

	// VoiceLeft names the voice profiles the push carried, with content that
	// differs from the workspace's, that the workspace already holds: they
	// live there, people edit them there, and the push left them as they
	// were (venue.PushParts.VoiceLeft).
	VoiceLeft []string
}

// total reports how many collections the reconcile touched or confirmed.
func (r *contextReconcileResult) total() int {
	return len(r.Created) + len(r.Updated) + len(r.Claimed) + len(r.Unchanged)
}

// parseContextEntries decodes the manifest's context payload. An unparseable
// payload fails the push rather than storing the items into a structure that
// was only half described, the same reasoning as the item metadata above it.
func parseContextEntries(raw json.RawMessage) ([]*pb.SyncContextEntry, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var entries []*pb.SyncContextEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("parse manifest context entries: %w", err)
	}
	return entries, nil
}

// reconcileContext reconciles collections with pushed context and reports changes.
// An empty workspaceID skips voice binding for an unclaimed project but still
// reconciles collection structure.
//
// collections may be a transaction-scoped store, allowing governance updates to
// roll back with the content push. ledger records each voice profile write on
// the pushed project's context ledger; nil records none.
type collectionWriter interface {
	ListCollections(ctx context.Context, projectID, stream string) ([]*store.Collection, error)
	CreateCollection(ctx context.Context, c *store.Collection) error
	UpdateCollection(ctx context.Context, c *store.Collection) error
}

func reconcileContext(
	ctx context.Context,
	collections collectionWriter,
	voice coreprofile.Store,
	projectID, stream, workspaceID, actorID string,
	ledger voicewrite.Ledger,
	entries []*pb.SyncContextEntry,
) (*contextReconcileResult, error) {
	result := &contextReconcileResult{ProfileIDs: map[string]string{}}
	if collections == nil || len(entries) == 0 {
		return result, nil
	}

	existing, err := collections.ListCollections(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list collections: %w", err)
	}
	byName := make(map[string]*store.Collection, len(existing))
	for _, col := range existing {
		if col != nil {
			byName[col.Name] = col
		}
	}

	declared := make(map[string]struct{}, len(entries))
	profileIDs := newProfileBinder(voice, ledger, workspaceID, actorID)
	profileIDs.pusher = pusherOf(ctx, actorID)

	for _, e := range entries {
		if e == nil || e.Name == "" {
			continue
		}
		declared[e.Name] = struct{}{}

		profileID, perr := profileIDs.bind(ctx, e)
		if perr != nil {
			return nil, perr
		}
		if profileID != "" {
			result.ProfileIDs[e.Name] = profileID
		}

		current, found := byName[e.Name]
		if !found {
			col := &store.Collection{
				ProjectID:       projectID,
				Name:            e.Name,
				Kind:            store.CollectionConnected,
				Stream:          stream,
				Context:         maps.Clone(e.Coordinates),
				Owner:           venue.ContextOwnerRecipe,
				ContextHash:     e.ContentHash,
				ConnectorConfig: governanceConfig(nil, profileID, e),
				PreviewKind:     e.GetPreview().GetKind(),
				PreviewURL:      e.GetPreview().GetUrl(),
			}
			if cerr := collections.CreateCollection(ctx, col); cerr != nil {
				return nil, fmt.Errorf("create collection %s: %w", e.Name, cerr)
			}
			result.Created = append(result.Created, e.Name)
			result.Changes = append(result.Changes, platev.CollectionChange{
				Name: e.Name, Change: platev.CollectionAdded, After: maps.Clone(e.Coordinates),
			})
			byName[e.Name] = col
			continue
		}

		// A row the recipe now declares becomes recipe-owned, whoever created
		// it. Declaring a collection in kapi.yaml is the act that claims it:
		// after this push git decides what that collection is, and the API
		// refusal keyed on Owner has something to refuse on behalf of.
		claiming := !venue.IsRecipeOwned(current.Owner)

		// Idempotence. The stored hash covers exactly the fields this entry
		// carries, so an unchanged hash means the recipe has not moved, and
		// rewriting the row would churn UpdatedAt for nothing. The governance
		// keys are still compared, because the profile id is minted server-side
		// and can change without the recipe changing (a hub rename, a first
		// bind after the project was claimed into a workspace).
		wantConfig := governanceConfig(current.ConnectorConfig, profileID, e)
		if !claiming && current.ContextHash == e.ContentHash &&
			maps.Equal(current.ConnectorConfig, wantConfig) {
			result.Unchanged = append(result.Unchanged, e.Name)
			continue
		}

		if !maps.Equal(current.Context, e.Coordinates) {
			result.Changes = append(result.Changes, platev.CollectionChange{
				Name: e.Name, Change: platev.CollectionCoordinates,
				Before: maps.Clone(current.Context), After: maps.Clone(e.Coordinates),
			})
		}
		current.Context = maps.Clone(e.Coordinates)
		current.Owner = venue.ContextOwnerRecipe
		current.ContextHash = e.ContentHash
		current.ConnectorConfig = wantConfig
		// Written from the entry, including when the entry declares none: a
		// recipe that drops its `preview:` block means the collection no longer
		// has one, and leaving the old URL would keep offering a reading of
		// components that may no longer be published there.
		current.PreviewKind = e.GetPreview().GetKind()
		current.PreviewURL = e.GetPreview().GetUrl()
		if serr := storeOnStream(ctx, collections, current, stream); serr != nil {
			return nil, fmt.Errorf("update collection %s: %w", e.Name, serr)
		}
		if claiming {
			result.Claimed = append(result.Claimed, e.Name)
		} else {
			result.Updated = append(result.Updated, e.Name)
		}
	}

	// Report, never delete. Only recipe-owned rows are reported: a
	// workspace-owned collection was never the recipe's to declare, so its
	// absence from a push says nothing about it.
	for name, col := range byName {
		if _, ok := declared[name]; ok {
			continue
		}
		if venue.IsRecipeOwned(col.Owner) {
			result.Undeclared = append(result.Undeclared, name)
		}
	}
	slices.Sort(result.Created)
	slices.Sort(result.Updated)
	slices.Sort(result.Claimed)
	slices.Sort(result.Unchanged)
	slices.Sort(result.Undeclared)
	result.VoiceLeft = profileIDs.left

	if len(result.Undeclared) > 0 {
		slog.Info("sync push declares fewer collections than the server holds; keeping the rest",
			"project_id", projectID, "stream", stream,
			"undeclared", strings.Join(result.Undeclared, ","))
	}
	return result, nil
}

// storeOnStream stores what a push to stream says of a collection. main declares
// the project's. Another stream changes one of its own, so what main declares
// stays as it is until the change reaches main.
func storeOnStream(ctx context.Context, collections collectionWriter, col *store.Collection, stream string) error {
	if stream == "" || stream == "main" || col.Stream == stream {
		return collections.UpdateCollection(ctx, col)
	}
	own := *col
	own.ID, own.Stream, own.IsDefault = "", stream, false
	return collections.CreateCollection(ctx, &own)
}

// governanceConfig returns the collection's connector config with the resolved
// governance written into the two keys core/profile reads, the bound profile id
// and the channel, the recipe's source_only declaration and review priority
// (store.CollectionConfigSourceOnly, store.CollectionConfigPriority). The
// constraints are resolved from the stream's governance document instead
// (store.GovernanceConstraints). Every other key is carried through untouched: a collection may also hold
// connector settings, and governance has no business dropping them.
//
// An empty value REMOVES the key rather than storing an empty one, so "no voice
// bound at this point" reads the same as "never bound one".
func governanceConfig(current map[string]string, profileID string, e *pb.SyncContextEntry) map[string]string {
	out := make(map[string]string, len(current)+4)
	maps.Copy(out, current)
	only := ""
	if e.GetSourceOnly() {
		only = "true"
	}
	for key, value := range map[string]string{
		coreprofile.PropertyProfileID:    profileID,
		coreprofile.PropertyChannel:      e.GetChannel(),
		store.CollectionConfigSourceOnly: only,
		store.CollectionConfigPriority:   e.GetPriority(),
	} {
		if value == "" {
			delete(out, key)
			continue
		}
		out[key] = value
	}
	return out
}

// profileBinder resolves a context entry's voice profile to a brand-hub profile
// id, upserting the authored content the push carried. It caches by profile
// name, so several collections governed by one voice cost one upsert.
type profileBinder struct {
	voice       coreprofile.Store
	ledger      voicewrite.Ledger
	workspaceID string
	actorID     string
	pusher      store.Pusher
	byName      map[string]string
	// left names the profiles the workspace already held whose pushed
	// content differed (contextReconcileResult.VoiceLeft).
	left []string
}

func newProfileBinder(voice coreprofile.Store, ledger voicewrite.Ledger, workspaceID, actorID string) *profileBinder {
	return &profileBinder{voice: voice, ledger: ledger, workspaceID: workspaceID, actorID: actorID, byName: map[string]string{}}
}

// bind returns the profile id governing this entry, creating or updating the
// workspace profile from the authored content the entry carried.
//
// This is what folding the brand push into the context content type buys: the
// voice arrives inside the push transaction rather than through a REST call
// beside it, so a push can no longer half-succeed with content stored against
// governance that never landed. Matching stays by NAME, exactly as the upsert
// endpoint does it, so the two paths cannot diverge on what "the same profile"
// means.
//
// An entry naming a profile the hub does not hold and carrying no content binds
// nothing. That is not an error: the recipe names a voice this workspace has
// never seen, and the collection is better ungoverned than governed by a
// same-named profile nobody meant.
func (b *profileBinder) bind(ctx context.Context, e *pb.SyncContextEntry) (string, error) {
	if e.VoiceProfile == "" || b.workspaceID == "" || b.voice == nil {
		return "", nil
	}
	if cached, ok := b.byName[e.VoiceProfile]; ok {
		return cached, nil
	}

	profiles, err := b.voice.ListProfiles(ctx, b.workspaceID)
	if err != nil {
		return "", fmt.Errorf("list brand profiles: %w", err)
	}
	var existing *coreprofile.VoiceProfile
	for _, p := range profiles {
		if p != nil && strings.EqualFold(p.Name, e.VoiceProfile) {
			existing = p
			break
		}
	}

	pushed, err := decodeVoiceProfile(e.VoiceProfileJson)
	if err != nil {
		return "", fmt.Errorf("decode voice profile %q: %w", e.VoiceProfile, err)
	}

	profileID, err := b.upsert(ctx, e.VoiceProfile, existing, pushed, e.GetVoiceOp())
	if err != nil {
		return "", err
	}
	b.byName[e.VoiceProfile] = profileID
	return profileID, nil
}

// upsert returns the id of the profile to bind. A profile the workspace does
// not hold is created from the pushed content. One it holds lives there:
// people edit it there, so the push never writes it, and a pushed version
// that differs is named in left so the push can say where it is edited. With
// no pushed content it binds whatever the workspace holds under that name.
//
// The write goes through voicewrite.Apply, which records it on the project's
// ledger. recorded is the operation the pushing client recorded for the
// write. When the push's ledger objects or the project's ledger hold it, it
// is the record, with its actor, note and agent host, and no second
// operation is appended. Otherwise the write is recorded as the pusher's.
func (b *profileBinder) upsert(ctx context.Context, name string, existing, pushed *coreprofile.VoiceProfile, recorded string) (string, error) {
	if pushed == nil {
		if existing == nil {
			return "", nil
		}
		return existing.ID, nil
	}

	if existing == nil {
		now := time.Now().UTC()
		created := *pushed
		created.ID = voicewrite.ProfileSlug(name)
		created.Name = name
		created.Scope = b.workspaceID
		created.Version = 1
		created.CreatedAt = now
		created.UpdatedAt = now
		created.CreatedBy = b.actorID
		if _, err := voicewrite.Apply(ctx, platvoice.In(b.voice, b.workspaceID), b.ledger, b.write(nil, &created, recorded)); err != nil {
			return "", err
		}
		// A write the review gate refused binds the id the profile takes once
		// a person keeps it.
		return created.ID, nil
	}

	if !sameAuthoredVoice(existing, pushedOver(existing, pushed)) {
		b.left = append(b.left, existing.Name)
	}
	return existing.ID, nil
}

// write is the voicewrite.Write of one pushed profile, by the pusher: the
// member, or the tool whose token made the push.
func (b *profileBinder) write(before, after *coreprofile.VoiceProfile, recorded string) voicewrite.Write {
	actor := optypes.Actor{Kind: optypes.ActorPerson}
	if b.pusher.Tool != "" {
		actor = optypes.Actor{Kind: optypes.ActorTool, Name: b.pusher.Tool}
	}
	return voicewrite.Write{
		Before:   before,
		After:    after,
		Actor:    actor,
		PushedBy: b.pusher,
		Note:     "pushed with `kapi push`",
		Recorded: recorded,
	}
}

// decodeVoiceProfile reads the authored voice content a context entry carried.
func decodeVoiceProfile(raw []byte) (*coreprofile.VoiceProfile, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var p coreprofile.VoiceProfile
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// sameAuthoredVoice compares the authored surface of two profiles, everything
// a recipe can write, ignoring the server-managed metadata (id, workspace,
// version, timestamps, autonomy) that would otherwise make every comparison
// unequal. It compares exactly what upsert copies, so a push that differs only
// in what upsert would not write never makes a version.
func sameAuthoredVoice(a, b *coreprofile.VoiceProfile) bool {
	authored := func(p *coreprofile.VoiceProfile) string {
		snapshot := *p
		snapshot.ID = ""
		snapshot.Scope = ""
		snapshot.Version = 0
		snapshot.VersionNote = ""
		snapshot.CreatedAt = time.Time{}
		snapshot.UpdatedAt = time.Time{}
		snapshot.CreatedBy = ""
		snapshot.UpdatedBy = ""
		snapshot.Autonomy = coreprofile.AutonomyConfig{}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
	left, right := authored(a), authored(b)
	return left != "" && left == right
}

// pushedOver is the pushed profile as it would stand over existing: the push
// keeps the stored name (the two match by name, case aside), and a push that
// carries no constraints keeps the stored ones.
func pushedOver(existing, pushed *coreprofile.VoiceProfile) *coreprofile.VoiceProfile {
	effective := *pushed
	effective.Name = existing.Name
	if effective.Constraints == nil {
		effective.Constraints = existing.Constraints
	}
	return &effective
}
