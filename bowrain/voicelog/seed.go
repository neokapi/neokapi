package voicelog

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Seed moves the workspace's profiles out of voice_profiles_legacy, the rows a
// server kept under server ids before profile ids were name slugs. Each is
// keyed by its name slug. Every bound project whose log does not hold it gets
// it as a voice.write in a segment of the server's own, which the review gate
// admits as the server's write. A workspace whose rows are not yet folded from
// the logs also gets the row directly. The legacy rows are then deleted. A
// workspace with none does nothing.
//
// Two names that spell one slug keep the older profile's name; the newer one
// takes a suffix, so no profile is lost.
func (l *Log) Seed(ctx context.Context, store *platvoice.PostgresVoiceStore) error {
	store = store.InWorkspace(l.WorkspaceID)
	legacy, err := store.LegacyProfiles(ctx)
	if err != nil || len(legacy) == 0 {
		return err
	}
	q := store.Runner()
	seeded := slugged(legacy)

	projects, err := l.Content.LedgerReadsOn(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return err
	}
	// A profile any bound project's log holds is the log's: only the rest are
	// seeded, into every bound project's log.
	held := map[string]bool{}
	var bound []workspace.ProjectKey
	var boundIDs []string
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		key := workspace.ProjectKey(p.Key)
		rd, err := termslog.ReadGated(ctx, l.Content.LedgerReadsOn(q), l.gate(q), p.ID, key)
		if err != nil {
			return err
		}
		fold, err := projector.FoldVoice(ctx, rd.Reader, key, time.Time{})
		if err != nil {
			return err
		}
		for id := range fold.Profiles {
			held[id] = true
		}
		bound = append(bound, key)
		boundIDs = append(boundIDs, p.ID)
	}
	var put []*coreprofile.VoiceProfile
	for _, prof := range seeded {
		if !held[prof.ID] {
			put = append(put, coreprofile.Authored(prof))
		}
	}
	at := time.Now().UTC()
	if len(put) > 0 {
		for i, key := range bound {
			op, err := projector.VoiceWrite(key, at, projector.Origin{By: termslog.OriginSeed}, put, nil)
			if err != nil {
				return err
			}
			op.ID = workspace.NewOpID(at, "")
			if err := termslog.AppendServerSegment(ctx, q, boundIDs[i], []workspace.Op{op}); err != nil {
				return fmt.Errorf("seed the voice profiles of project %s: %w", boundIDs[i], err)
			}
		}
	}

	projected, err := l.Projected(ctx, q)
	if err != nil {
		return err
	}
	if !projected {
		held, err := store.ListProfiles(ctx, l.WorkspaceID)
		if err != nil {
			return err
		}
		has := map[string]bool{}
		for _, h := range held {
			has[h.ID] = true
		}
		for _, prof := range seeded {
			if has[prof.ID] {
				continue
			}
			if err := store.PutDirect(ctx, prof); err != nil {
				return err
			}
		}
	}
	slog.Info("seeded voice profiles kept under server ids", "workspace", l.WorkspaceID, "profiles", len(seeded))
	return store.DropLegacy(ctx)
}

// SeedRows writes every profile the workspace's rows hold that no bound
// project's log records (no admitted write put or removed it) into the log of
// each bound project, as a voice.write in a segment of the server's own,
// which the review gate admits as the server's write. It writes each profile
// as its row holds it and nothing else. A profile written directly while a
// project of the workspace was unbound is such a row; without this, the first
// fold after every project is bound would have no account of it.
//
// Every profile the logs record is left to them, so seeding again records
// nothing.
func (l *Log) SeedRows(ctx context.Context, store *platvoice.PostgresVoiceStore) error {
	store = store.InWorkspace(l.WorkspaceID)
	q := store.Runner()
	rows, err := store.ListProfiles(ctx, l.WorkspaceID)
	if err != nil || len(rows) == 0 {
		return err
	}
	f, err := l.Fold(ctx, q)
	if err != nil {
		return err
	}
	var put []*coreprofile.VoiceProfile
	for _, row := range rows {
		if f.Recorded[row.ID] {
			continue
		}
		prof := coreprofile.Authored(row)
		prof.Version = 0
		put = append(put, prof)
	}
	if len(put) == 0 {
		return nil
	}
	projects, err := l.Content.LedgerReadsOn(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return err
	}
	at := time.Now().UTC()
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		op, err := projector.VoiceWrite(workspace.ProjectKey(p.Key), at, projector.Origin{By: termslog.OriginSeed}, put, nil)
		if err != nil {
			return err
		}
		op.ID = workspace.NewOpID(at, "")
		if err := termslog.AppendServerSegment(ctx, q, p.ID, []workspace.Op{op}); err != nil {
			return fmt.Errorf("seed the voice profiles of project %s: %w", p.ID, err)
		}
	}
	slog.InfoContext(ctx, "seeded voice profiles the logs held no account of", "workspace", l.WorkspaceID, "profiles", len(put))
	return nil
}

// slugged is the legacy profiles keyed by their name slugs, oldest first. A
// name that spells no slug, or a slug an older profile took, gets a suffix.
func slugged(legacy []*coreprofile.VoiceProfile) []*coreprofile.VoiceProfile {
	taken := map[string]bool{}
	out := make([]*coreprofile.VoiceProfile, 0, len(legacy))
	for _, l := range legacy {
		p := *l
		name := strings.TrimSpace(p.Name)
		if coreprofile.Slug(name) == "" {
			name = strings.TrimSpace(name + " " + l.ID)
		}
		base := name
		for n := 2; taken[coreprofile.Slug(name)]; n++ {
			name = base + " " + strconv.Itoa(n)
		}
		p.Name = name
		p.ID = coreprofile.Slug(name)
		p.Version = 1
		taken[p.ID] = true
		out = append(out, &p)
	}
	return out
}

// SeedAll seeds every workspace voice_profiles_legacy holds profiles of
// (Seed), each on a transaction of its own under the workspace's voice lock,
// and brings a projected workspace's rows to its logs. gate returns the review
// gate of a workspace.
func SeedAll(ctx context.Context, store *platvoice.PostgresVoiceStore, content *bstore.PostgresStore, gate func(workspaceID string) *termslog.Gate) error {
	workspaces, err := store.LegacyWorkspaces(ctx)
	if err != nil {
		return err
	}
	for _, ws := range workspaces {
		l := &Log{WorkspaceID: ws, Content: content, Gate: gate(ws)}
		if err := l.MaterializeStore(ctx, store); err != nil {
			return fmt.Errorf("seed the voice profiles of workspace %s: %w", ws, err)
		}
	}
	return nil
}
