package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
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
		if did, err = admission.CarryOutPast(ctx, tx, admission.Project{ID: p.ID, Key: p.Key}, rights); err != nil {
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
