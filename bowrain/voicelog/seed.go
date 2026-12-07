package voicelog

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/termslog"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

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
