package removal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A deleted account leaves rows in the tables of other stores. A row that belongs to
// the person goes. A row about the work of a workspace stays with the id of the
// person, which points to nobody, and readers show "Former member" for it.

// Accounts is the bookkeeping of the deleted accounts. auth.PostgresAuthStore
// implements it.
type Accounts interface {
	NextAccountDeletion(ctx context.Context, hold time.Duration) (*auth.AccountDeletion, error)
	HoldAccountDeletion(ctx context.Context, userID string, hold time.Duration) error
	RetryAccountDeletion(ctx context.Context, userID string, cause error, wait time.Duration) error
	RepeatAccountDeletion(ctx context.Context, userID string, wait time.Duration) error
	FinishAccountDeletion(ctx context.Context, userID string) error
	DropAccountDeletion(ctx context.Context, userID string) error
	CloseAbandonedAccount(ctx context.Context, userID string) (subject string, err error)
}

// A trace is what a person leaves in a table.
type trace struct {
	table string
	// column has the id of the person, or the name if named is set.
	column string
	// named is set for a row that has the name and no id. Somebody else can have the
	// same name, so only the rows of theirProjects count.
	named bool
	// where narrows the rows down.
	where string
	// set is what the rows get. They are deleted when it is empty.
	set string
}

// traces are in the order they are deleted in. The rows that a foreign key ties to
// the account go with it (auth.CloseAccount).
var traces = []trace{
	{table: "agent_conversations", column: "user_id"},
	{table: "activity_state", column: "user_id"},
	{table: "context_assignments", column: "assignee"},
	{table: "deny_rules", column: "subject_id", where: `subject_type = 'user'`},
	{table: "digest_settings", column: "user_id"},
	{table: "digest_state", column: "user_id"},
	{table: "followed_languages", column: "user_id"},
	{table: "notification_preferences", column: "user_id"},
	{table: "notifications", column: "user_id"},
	{table: "stream_members", column: "user_id"},

	// What somebody else has to do now.
	{table: "tasks", column: "assignee_id", where: `completed_at IS NULL`, set: `assignee_id = ''`},
	{table: "unit_decisions", column: "assignee", set: `assignee = ''`},

	// The name beside the id. An agent's row has the name of the person when it had
	// none of its own.
	{table: "activities", column: "actor_id", set: `actor_name = '` + platauth.FormerMember + `', data = data - 'actor_name'`,
		where: `actor_kind IN ('', 'person') AND (actor_name <> '` + platauth.FormerMember + `' OR data ? 'actor_name')`},
	{table: "activities", column: "actor_id", set: `actor_name = '', data = data - 'actor_name'`, where: `actor_name <> '' AND actor_name = {name}`},
	{table: "automation_runs", column: `trigger_data->>'actor_name'`, named: true, set: `trigger_data = trigger_data - 'actor_name'`},
	{table: "tasks", column: `data->>'actor_name'`, named: true, set: `data = data - 'actor_name'`},
	{table: "notifications", column: "actor_id", where: `actor_name <> ''`,
		set: `title = replace(title, actor_name, '` + platauth.FormerMember + `'), body = replace(body, actor_name, '` + platauth.FormerMember + `'), actor_name = ''`},
}

// keptIDs are the columns whose ids stay, each with the reason.
var keptIDs = map[string]string{}

const (
	keptWork     = "who did the work of a workspace"
	keptDecision = "who decided"
	keptUsage    = "what a workspace used"
	keptMachine  = "a process or a job, and no person"
)

func init() {
	for reason, columns := range map[string][]string{
		keptDecision: {
			"billing_purchases.start_requested_by", "billing_purchases.withdrawn_by",
			"billing_start_requests.requested_by", "block_conflicts.resolved_by", "block_history.directed_by",
			"channel_alias_proposals.judged_by",
			"context_assignments.assigned_by", "delivery_bars.set_by", "delivery_opt_ins.set_by",
			"kg_changeset_reviews.reviewer", "kg_changesets.merged_by", "memory_entry_decisions.decided_by",
			"memory_entry_decisions.recorded_by", "overlay_pending_carries.reviewed_by",
			"pre_reviews.reviewer", "proposed_source_changes.decided_by", "review_items.decided_by",
			"tasks.completed_by", "unit_decisions.by_reviewer", "unit_decisions.decided_by",
			"unit_decisions.reviewed_by", "voice_rule_decisions.decided_by",
		},
		keptWork: {
			"activities.actor_id", "audit_log.actor", "block_conflicts.pushed_by", "block_history.author",
			"blocks.owner_id", "context_claim_redeemers.user_id", "context_objects.pushed_by",
			"context_sessions.user_id", "context_writers.holder_user", "edition_writers.author",
			"kg_changeset_ops.created_by", "kg_changesets.created_by", "kg_comments.author",
			"kg_concept_revisions.actor", "kg_observations.created_by", "kg_pilots.created_by",
			"notifications.actor_id", "pending_pushes.actor", "pending_recipe_changes.created_by",
			"project_governance.pushed_by", "proposed_source_changes.finder_user", "stream_tags.created_by",
			"streams.created_by", "streams.locked_by", "tasks.created_by", "tb_imports.created_by",
			"tb_imports.updated_by", "term_proposals.asked_by", "tm_entry_origins.added_by",
			"tm_import_sessions.imported_by", "translation_credits.author", "translation_jobs.created_by",
			"voice_corrections.corrected_by", "voice_profile_tags.created_by", "voice_profiles.created_by",
			"voice_profiles.updated_by", "voice_profiles_legacy.created_by", "voice_profiles_legacy.updated_by",
			"workspace_deletions.requested_by",
		},
		keptUsage: {"account_trials.user_id", "agent_usage.user_id"},
		keptMachine: {
			"collections.owner", "context_writers.holder_claim", "convergence_streams.lease_owner",
			"credit_reservations.holder", "kg_changesets.superseded_by", "leader_leases.holder_id",
			"notification_group_members.member_id",
		},
		"somebody who runs the server": {
			"feature_overrides.created_by", "platform_config.updated_by", "workspace_notes.author_email",
		},
		"the record of the deletion": {"account_deletions.user_id", "account_deletions.email"},
	} {
		for _, column := range columns {
			keptIDs[column] = reason
		}
	}
}

var (
	// errOpen is returned for an account that was emptied and not closed. The server
	// could not delete the sign-in, and the person can still try again.
	errOpen = errors.New("the account is not closed yet")
	// errAbandoned is returned when the worker has closed such an account, whose rows
	// go in the next attempt.
	errAbandoned = errors.New("the worker closed the account")
)

func (r *Remover) nextAccount(ctx context.Context) (*work, error) {
	if r.Accounts == nil {
		return nil, nil
	}
	d, err := r.Accounts.NextAccountDeletion(ctx, hold)
	if d == nil || err != nil {
		return nil, err
	}
	return &work{
		what: "account", id: d.UserID, requestedAt: d.RequestedAt, emptiedAt: d.EmptiedAt, attempts: d.Attempts,
		steps: func(ctx context.Context) error { return r.removeAccount(ctx, d) },
		hold:  r.Accounts.HoldAccountDeletion, retry: r.Accounts.RetryAccountDeletion,
		repeat: r.Accounts.RepeatAccountDeletion, finish: r.Accounts.FinishAccountDeletion,
	}, nil
}

// removeAccount deletes the rows of a person. It never touches an account that is in
// use.
func (r *Remover) removeAccount(ctx context.Context, d *auth.AccountDeletion) error {
	if d.UserID == "" {
		return errors.New("the deletion has no id of a person")
	}
	var there, member bool
	if err := r.DB.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1), EXISTS (SELECT 1 FROM workspace_members WHERE user_id = $1)`,
		d.UserID).Scan(&there, &member); err != nil {
		return fmt.Errorf("look for the account: %w", err)
	}
	switch {
	case member:
		return r.keepAccount(ctx, d)
	case there && r.clock().Sub(d.RequestedAt) >= settleFor:
		return r.closeAbandoned(ctx, d)
	}
	workspaces, projects, err := r.theirPlaces(ctx, d)
	if err != nil {
		return err
	}
	for _, t := range traces {
		if err := r.removeTrace(ctx, t, d, projects); err != nil {
			return fmt.Errorf("remove a person from %s: %w", t.table, err)
		}
	}
	if err := r.replaceEmails(ctx, d, workspaces); err != nil {
		return err
	}
	if there {
		return errOpen
	}
	return nil
}

func (r *Remover) keepAccount(ctx context.Context, d *auth.AccountDeletion) error {
	if err := r.Accounts.DropAccountDeletion(ctx, d.UserID); err != nil {
		return err
	}
	return auth.ErrAccountInUse
}

// closeAbandoned closes an account whose person confirmed the deletion a day ago and
// did not come back after the sign-in could not be deleted.
func (r *Remover) closeAbandoned(ctx context.Context, d *auth.AccountDeletion) error {
	subject, err := r.Accounts.CloseAbandonedAccount(ctx, d.UserID)
	if errors.Is(err, auth.ErrAccountInUse) {
		return r.keepAccount(ctx, d)
	}
	if err != nil {
		return err
	}
	slog.ErrorContext(ctx, "an account was closed, and its sign-in can still be at the identity provider",
		"user_id", d.UserID, "subject", subject)
	return errAbandoned
}

// theirPlaces returns the workspaces that the person was in, and the projects there
// whose rows with the name are theirs. A workspace is one that they left with the
// account, or one with a project that they did something in. The projects leave out a
// workspace with a member of the same name.
func (r *Remover) theirPlaces(ctx context.Context, d *auth.AccountDeletion) (workspaces, projects []string, err error) {
	workspaces, err = r.strings(ctx,
		`SELECT id FROM workspaces WHERE id = ANY($1) OR id IN (
		   SELECT workspace_id FROM projects WHERE id IN (SELECT project_id FROM audit_log WHERE actor = $2))`,
		d.WorkspaceIDs, d.UserID)
	if err != nil {
		return nil, nil, fmt.Errorf("list the workspaces of a deleted account: %w", err)
	}
	projects, err = r.strings(ctx,
		`SELECT id FROM projects p WHERE workspace_id = ANY($1) AND NOT EXISTS (
		   SELECT 1 FROM workspace_members m JOIN users u ON u.id = m.user_id
		   WHERE m.workspace_id = p.workspace_id AND u.name = $2 AND u.id <> $3)`,
		workspaces, d.Name, d.UserID)
	if err != nil {
		return nil, nil, fmt.Errorf("list the projects of a deleted account: %w", err)
	}
	return workspaces, projects, nil
}

func (r *Remover) removeTrace(ctx context.Context, t trace, d *auth.AccountDeletion, projects []string) error {
	where := t.column + ` = $1`
	args := []any{d.UserID}
	if t.named {
		if d.Name == "" || len(projects) == 0 {
			return nil
		}
		where += ` AND project_id = ANY($2)`
		args = []any{d.Name, projects}
	}
	if t.where != "" {
		where += ` AND ` + t.where
	}
	if strings.Contains(where, "{name}") {
		where = strings.ReplaceAll(where, "{name}", "$2")
		args = append(args, d.Name)
	}
	change := `DELETE FROM ` + t.table
	if t.set != "" {
		change = `UPDATE ` + t.table + ` SET ` + t.set
		// A row that has the new value already is done.
		if t.set == t.column+` = ''` {
			where += ` AND ` + t.column + ` <> ''`
		}
	}
	query := change + ` WHERE ctid = ANY(ARRAY(SELECT ctid FROM ` + t.table + ` WHERE ` + where + ` LIMIT ` + strconv.Itoa(batch) + `))`
	for {
		if err := r.Accounts.HoldAccountDeletion(ctx, d.UserID, hold); err != nil {
			return err
		}
		res, err := r.DB.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n < batch {
			return err
		}
	}
}

// replaceEmails gives the customers of the workspaces the email address of an owner who
// is still there, if they have the one of the person.
func (r *Remover) replaceEmails(ctx context.Context, d *auth.AccountDeletion, workspaces []string) error {
	if len(workspaces) == 0 || d.Email == "" {
		return nil
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT DISTINCT ON (c.customer) c.customer, u.email FROM (
		   SELECT workspace_id, stripe_customer_id AS customer FROM subscriptions
		   UNION SELECT id, stripe_customer_id FROM workspaces) AS c
		 JOIN workspace_members m ON m.workspace_id = c.workspace_id AND m.role = 'owner'
		 JOIN users u ON u.id = m.user_id
		 WHERE c.workspace_id = ANY($1) AND c.customer <> '' ORDER BY c.customer, m.user_id`, workspaces)
	if err != nil {
		return fmt.Errorf("list the customers of an account: %w", err)
	}
	defer rows.Close()
	var customers, emails []string
	for rows.Next() {
		var customer, email string
		if err := rows.Scan(&customer, &email); err != nil {
			return fmt.Errorf("list the customers of an account: %w", err)
		}
		customers, emails = append(customers, customer), append(emails, email)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list the customers of an account: %w", err)
	}
	if len(customers) > 0 && r.Payments == nil {
		return errors.New("a workspace of the account has a customer in Stripe, and this worker has no key for Stripe")
	}
	var failed []error
	for i, customer := range customers {
		if err := r.Payments.ReplaceEmail(ctx, customer, d.Email, emails[i]); err != nil {
			failed = append(failed, fmt.Errorf("replace the email address of %s: %w", customer, err))
		}
	}
	return errors.Join(failed...)
}

// Traces are the tables that a deleted account leaves something in.
func Traces() []string {
	var names []string
	for _, t := range traces {
		names = append(names, t.table)
	}
	slices.Sort(names)
	return slices.Compact(names)
}
