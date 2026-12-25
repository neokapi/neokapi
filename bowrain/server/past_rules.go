package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/workspace"
)

// Answers about rules that the server recorded before it wrote the terms with
// each are carried out once per project (admission.CarryOutPast), in the
// background, one transaction for each project. Servers that run side by side
// take the projects one after the other: the first to hold a project's log does
// the work and marks the project with it, and the others find it done. What a
// stopped server did not reach, the next start takes up.

const (
	// pastRulesAfter lets a deployment end first. A server of the previous
	// release that still answers records answers that change no term, and a
	// project is looked at once.
	pastRulesAfter = 10 * time.Minute
	// pastRulesAgain is when a project whose rules could not be carried out is
	// tried once more.
	pastRulesAgain = time.Hour
	// pastRulesTimeout bounds the work in one project.
	pastRulesTimeout = 5 * time.Minute
	// pastRulesBatch is how many projects one read takes.
	pastRulesBatch = 200
)

// startPastRules carries out the answers of earlier releases until every project
// is done or the server closes.
func (s *Server) startPastRules() {
	cs, ok := postgresContentStore(s.ContentStore)
	if !ok || s.AuthStore == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	s.stopPastRules = func() {
		cancel()
		<-ended
	}
	go func() {
		defer close(ended)
		wait := time.NewTimer(pastRulesAfter)
		defer wait.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wait.C:
			}
			left := true
			_ = observe.Contain(ctx, "carry out earlier answers about rules", func() error {
				left = !s.carryOutPastRules(ctx, cs)
				return nil
			})
			if !left {
				return
			}
			wait.Reset(pastRulesAgain)
		}
	}()
}

// carryOutPastRules goes over every project that waits, and reports whether none
// is left. A project that fails is logged and holds up no other.
func (s *Server) carryOutPastRules(ctx context.Context, cs *bstore.PostgresStore) (done bool) {
	done = true
	for after := ""; ; {
		projects, err := cs.UncarriedProjects(ctx, after, pastRulesBatch)
		if err != nil {
			slog.ErrorContext(ctx, "find the projects with earlier answers about rules", "error", err)
			return false
		}
		if len(projects) == 0 {
			return done
		}
		for _, p := range projects {
			after = p.ID
			if err := s.carryOutPastRulesOf(ctx, cs, p); err != nil {
				if ctx.Err() != nil {
					return false
				}
				done = false
				slog.ErrorContext(ctx, "carry out a project's earlier answers about rules",
					"project", p.ID, "workspace", p.WorkspaceID, "error", err)
			}
		}
	}
}

func (s *Server) carryOutPastRulesOf(ctx context.Context, cs *bstore.PostgresStore, p bstore.UncarriedProject) error {
	ctx, cancel := context.WithTimeout(ctx, pastRulesTimeout)
	defer cancel()
	run := contextTx(cs.InContextTx)
	if p.WorkspaceID != "" {
		withTerms, err := s.withTerms(ctx, p.ID)
		if err != nil {
			return err
		}
		if withTerms != nil {
			run = withTerms
		}
	}
	rights, err := s.rightsIn(ctx, cs, p)
	if err != nil {
		return err
	}
	var did admission.PastRules
	carried := false
	err = run(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		q, ok := bstore.RunnerOf(tx)
		if !ok {
			return errNoContextTx
		}
		if err := tx.LockWorkspace(ctx, p.ID); err != nil {
			return err
		}
		if err := tx.LockContext(ctx, p.ID); err != nil {
			return err
		}
		var err error
		if carried, err = bstore.RulesCarriedOut(ctx, q, p.ID); err != nil || carried {
			return err
		}
		changes, err := s.standingChanges(ctx, tx, q, p)
		if err != nil {
			return err
		}
		if did, err = admission.CarryOutPast(ctx, tx, admission.Project{ID: p.ID, Key: p.Key}, rights); err != nil {
			return err
		}
		if err := changes.renew(ctx, tx); err != nil {
			return err
		}
		return bstore.SetRulesCarriedOut(ctx, q, p.ID)
	})
	if err != nil || carried {
		return err
	}
	slog.InfoContext(ctx, "carried out a project's earlier answers about rules", "project", p.ID, "workspace", p.WorkspaceID,
		"in_force", did.InForce, "taken_out", did.TakenOut, "waiting", did.Waiting)
	return nil
}

// standingChanges are the releases of a workspace's open changes that say what
// they change today.
type standingChanges struct {
	ks  *knowledge.PostgresKnowledgeStore
	all []standingChange
}

type standingChange struct {
	set     *knowledge.ChangeSet
	seq     int64
	project admission.Project
	// release is what the change says, and changes the digest of what it does.
	release knowledge.LogReleasePayload
	changes string
}

// standingChanges reads them on q before a project's earlier answers are carried
// out. What those write changes what an open change says about the same terms,
// and nobody edited a term by it.
func (s *Server) standingChanges(ctx context.Context, tx platstore.ContextTx, q bstore.Runner, p bstore.UncarriedProject) (standingChanges, error) {
	var out standingChanges
	pg, ok := s.KnowledgeStore.(*knowledge.PostgresKnowledgeStore)
	if !ok || p.WorkspaceID == "" {
		return out, nil
	}
	out.ks = pg.Bind(q)
	open, err := out.ks.ListOpenChanges(ctx, p.WorkspaceID)
	if err != nil {
		return out, err
	}
	open = slices.DeleteFunc(open, func(c knowledge.OpenChange) bool { return !c.Releases })
	if len(open) == 0 {
		return out, nil
	}
	projects, err := tx.WorkspaceProjects(ctx, p.ID)
	if err != nil {
		return out, err
	}
	keys := map[string]workspace.ProjectKey{}
	for _, project := range projects {
		keys[project.ID] = workspace.ProjectKey(project.Key)
	}
	for _, c := range open {
		ops, err := out.ks.ListOps(ctx, p.WorkspaceID, c.ID)
		if err != nil {
			return out, err
		}
		for _, op := range ops {
			releases, err := knowledge.LogReleases([]knowledge.ChangeSetOp{*op})
			if err != nil {
				return out, err
			}
			for _, r := range releases {
				project := admission.Project{ID: r.ProjectID, Key: keys[r.ProjectID]}
				if project.Key == "" {
					continue // The project is gone, or nothing was pushed to it.
				}
				now, stands, err := termspush.StandingRelease(ctx, tx, project, r)
				if err != nil && !admission.IsNotWaiting(err) {
					return out, err
				}
				if stands {
					out.all = append(out.all, standingChange{c.ChangeSet, op.Seq, project, r, now.Digest})
				}
			}
		}
	}
	return out, nil
}

// renew has each of them say what it changes now. One that was approved, and that
// does something else since the answers were carried out, waits for an approval
// again.
func (c standingChanges) renew(ctx context.Context, tx platstore.ContextTx) error {
	for _, open := range c.all {
		now, err := termspush.RenewedRelease(ctx, tx, open.project, open.release)
		if admission.IsNotWaiting(err) {
			continue
		}
		if err != nil {
			return err
		}
		if now.Digest == open.release.Digest && open.release.Terms {
			continue
		}
		if err := c.ks.RenewRelease(ctx, open.set.WorkspaceID, open.set.ID, open.seq, now); err != nil {
			return err
		}
		if open.set.Status == knowledge.ChangeSetApproved && now.Digest != open.changes {
			if err := c.ks.SetChangeSetStatus(ctx, open.set.WorkspaceID, open.set.ID, knowledge.ChangeSetInReview); err != nil {
				return err
			}
		}
	}
	return nil
}

// rightsIn answers what a member may do today in a project and in the others of
// its workspace. A member who has left may do nothing, and neither may an API
// token that is gone.
func (s *Server) rightsIn(ctx context.Context, cs *bstore.PostgresStore, p bstore.UncarriedProject) (admission.Rights, error) {
	var ids []string
	if p.WorkspaceID != "" {
		projects, err := bstore.LedgerReadsAt(cs.DB()).WorkspaceProjects(ctx, p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		for _, other := range projects {
			ids = append(ids, other.ID)
		}
	}
	return func(ctx context.Context, by platstore.Pusher) (principal.Principal, error) {
		if p.WorkspaceID != "" {
			// A role in a project outlives the membership of its workspace, and
			// gives nothing without one, as for a request.
			if _, err := s.AuthStore.GetMembership(ctx, p.WorkspaceID, by.UserID); errors.Is(err, sql.ErrNoRows) {
				return principal.Principal{}, nil
			} else if err != nil {
				return principal.Principal{}, fmt.Errorf("read a workspace membership: %w", err)
			}
		}
		at, err := s.principals().PusherPrincipals(p.WorkspaceID)(ctx, by)
		if err == nil {
			var who principal.Principal
			if who, err = at(p.ID); err == nil {
				return who.InProjects(ids, at)
			}
		}
		if principal.Unresolved(err) {
			return principal.Principal{}, err
		}
		return principal.Principal{}, nil
	}, nil
}
