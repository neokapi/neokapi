package removal

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// person finds a column that can have the id, the name or the address of a person.
var person = regexp.MustCompile(`(^|_)(user|user_id|author|actor|actor_id|assignee|assignee_id|reviewer|email|owner|owner_id|member_id|holder|holder_id|holder_user|holder_claim|finder_user|subject_id|by_reviewer)$|_by$|^actor_name$|_email$`)

// A new column with a person is a decision: a deleted account empties it (traces),
// or the id stays, with the reason (keptIDs).
func TestEveryColumnWithAPersonIsAccountedFor(t *testing.T) {
	s := readSchema(t)
	listed := map[string]bool{"activities.actor_name": true, "notifications.actor_name": true}
	// The rows of a preference go as a whole.
	settings := map[string]bool{"notification_preferences.channel_email": true}
	for _, trace := range traces {
		if column := trace.table + "." + trace.column; trace.set == "" || strings.HasPrefix(trace.set, trace.column+" ") {
			listed[column] = true
		}
		name, _, _ := strings.Cut(trace.column, "->>")
		assert.Contains(t, s.columns[trace.table], name, trace.table)
	}
	goes := s.deletedBy("users")
	seen := map[string]bool{}
	for table, columns := range s.columns {
		for _, name := range columns {
			column := table + "." + name
			if !person.MatchString(name) || settings[column] {
				continue
			}
			seen[column] = true
			_, stays := keptIDs[column]
			switch {
			case goes[table] || column == "workspace_invites.email" || column == "workspace_invites.created_by":
				assert.False(t, stays || listed[column], "%s goes with the account and is listed too", column)
			case listed[column] == stays:
				t.Errorf("%s can have a person. Add it to traces, or to keptIDs with the reason", column)
			}
		}
	}
	for column := range keptIDs {
		assert.True(t, seen[column], "%s is in keptIDs and not in the schema", column)
	}
}

// people gives a workspace two more people, and each of them rows in every table of
// the list and in some that keep the id.
func (w *world) people(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	for id, role := range map[string]platauth.Role{"mia": platauth.RoleOwner, "nils": platauth.RoleMember} {
		require.NoError(t, w.auth.CreateUser(ctx, &platauth.User{ID: id, Name: "Name of " + id, Email: id + "@fernwell.test"}))
		require.NoError(t, w.auth.AddMember(ctx, staysID, id, role))
	}
	w.exec(t, `INSERT INTO streams (project_id, name) VALUES ($1, 'main') ON CONFLICT DO NOTHING`, staysProject)
	for _, id := range []string{"mia", "nils"} {
		base := func(more map[string]any) map[string]any {
			values := map[string]any{
				"workspace_id": staysID, "project_id": staysProject, "stream": "main", "user_id": id,
				"assignee": id, "assignee_id": id, "subject_id": id, "subject_type": "user",
			}
			maps.Copy(values, more)
			return values
		}
		event := `{"actor_name": "Name of ` + id + `", "pushed_by": "` + id + `"}`
		for _, table := range Traces() {
			switch table {
			case "automation_runs":
				w.row(t, table, base(map[string]any{"trigger_data": event}))
			case "activities":
				for kind, name := range map[string]string{"person": "Former name of " + id, "agent": "Name of " + id, "tool": "claude-code"} {
					w.row(t, table, map[string]any{"workspace_id": staysKey, "actor_id": id, "actor_kind": kind, "actor_name": name,
						"data": fmt.Sprintf(`{"actor_kind": %q, "actor_name": %q}`, kind, name)})
				}
			case "notifications":
				w.row(t, table, base(map[string]any{"title": "for " + id}))
				w.row(t, table, map[string]any{"user_id": "ada-" + staysID, "project_id": staysProject,
					"actor_id": id, "actor_name": "Name of " + id, "title": "Name of " + id + " mentioned you", "body": "See the berth"})
			case "tasks":
				w.row(t, table, base(map[string]any{"title": "open", "created_by": id, "data": event}))
				w.row(t, table, base(map[string]any{"title": "done", "completed_at": time.Now(), "completed_by": id}))
			default:
				w.row(t, table, base(nil))
			}
		}
		w.row(t, "block_history", base(map[string]any{"author": id}))
		w.row(t, "audit_log", base(map[string]any{"actor": id, "ip": "192.0.2.1"}))
	}
}

// The rows of a person go, and what they did stays without their name. Nobody else
// loses anything.
func TestADeletedAccountLeavesOnlyItsID(t *testing.T) {
	w := newServer(t)
	w.open(t, staysID, staysKey, staysProject)
	w.people(t)
	w.exec(t, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = $1`, staysID)
	w.payments.emails = map[string]string{"cus_1": "mia@fernwell.test"}
	before := w.contents(t)

	require.NoError(t, w.auth.EmptyAccount(t.Context(), "mia", nil))
	require.NoError(t, w.auth.CloseAccount(t.Context(), "mia"))
	for range 2 {
		w.exec(t, `UPDATE account_deletions SET next_attempt_at = $1`, time.Now())
		w.remover.Sweep(t.Context())
		assert.Equal(t, "empty", w.text(t, `SELECT CASE WHEN emptied_at IS NULL OR attempts > 0 THEN last_error ELSE 'empty' END FROM account_deletions`))
	}

	after := w.contents(t)
	for table, rows := range after {
		for _, row := range rows {
			assert.NotContains(t, row, "ame of mia", table)
			assert.NotContains(t, row, "mia@fernwell.test", table)
		}
	}
	mentions := regexp.MustCompile(`"mia"`)
	for table, rows := range before {
		for _, row := range rows {
			if !mentions.MatchString(row) {
				assert.Contains(t, after[table], row, "a row of somebody else in %s", table)
			}
		}
	}
	for table, want := range map[string]int{"block_history": 1, "audit_log": 1, "activities": 3, "tasks": 2, "notifications": 1, "automation_runs": 1} {
		left := slices.DeleteFunc(slices.Clone(after[table]), func(row string) bool { return !mentions.MatchString(row) })
		assert.Len(t, left, want, "the work stays in %s", table)
	}
	assert.Equal(t, "agent: , person:Former member , tool:claude-code claude-code", w.text(t,
		`SELECT string_agg(concat(actor_kind, ':', actor_name, ' ', data->>'actor_name'), ', ' ORDER BY actor_kind) FROM activities WHERE actor_id = 'mia'`))
	assert.Equal(t, "Former member mentioned you", w.text(t, `SELECT title FROM notifications WHERE actor_id = 'mia'`))
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM tasks WHERE assignee_id = 'mia'`), "the task that is done")
	assert.Equal(t, map[string]string{"cus_1": staysID + "@fernwell.test"}, w.payments.emails, "of an owner who is still there")

	w.remover.now = func() time.Time { return time.Now().Add(settleFor) }
	w.exec(t, `UPDATE account_deletions SET next_attempt_at = $1`, time.Now())
	w.remover.Sweep(t.Context())
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM account_deletions WHERE finished_at IS NOT NULL AND name = '' AND email = ''`))
}

// The rows with a name and no id can be of somebody else with the same name.
func TestTwoPeopleWithOneName(t *testing.T) {
	const otherID, otherProject = "ws-other", "p-other"
	named := func(w *world, project string) string {
		return w.text(t, `SELECT concat((SELECT count(*) FROM automation_runs WHERE project_id = $1 AND trigger_data ? 'actor_name'), ' ',
			(SELECT count(*) FROM tasks WHERE project_id = $1 AND data ? 'actor_name'))`, project)
	}
	remove := func(w *world) {
		require.NoError(t, w.auth.EmptyAccount(t.Context(), "nils", nil))
		require.NoError(t, w.auth.CloseAccount(t.Context(), "nils"))
		w.remover.Sweep(t.Context())
		require.Equal(t, 1, w.count(t, `SELECT count(*) FROM account_deletions WHERE emptied_at IS NOT NULL`))
	}
	world := func(t *testing.T) *world {
		w := newServer(t)
		w.open(t, staysID, staysKey, staysProject)
		w.people(t)
		w.open(t, otherID, "harbour", otherProject)
		require.NoError(t, w.auth.CreateUser(t.Context(), &platauth.User{ID: "namesake", Name: "Name of nils", Email: "another@fernwell.test"}))
		event := `{"actor_name": "Name of nils"}`
		w.row(t, "automation_runs", map[string]any{"project_id": otherProject, "trigger_data": event})
		w.row(t, "tasks", map[string]any{"workspace_id": otherID, "project_id": otherProject, "data": event})
		return w
	}

	t.Run("in two workspaces", func(t *testing.T) {
		w := world(t)
		require.NoError(t, w.auth.AddMember(t.Context(), otherID, "namesake", platauth.RoleMember))
		w.row(t, "activities", map[string]any{"workspace_id": "harbour", "actor_id": "namesake", "actor_kind": "person", "actor_name": "Name of nils"})
		before := w.contents(t)
		remove(w)
		assert.Equal(t, "1 1", named(w, staysProject), "the rows of mia")
		assert.Equal(t, "1 1", named(w, otherProject), "the rows of the namesake")
		for table, rows := range w.contents(t) {
			for _, row := range before[table] {
				if strings.Contains(row, otherProject) || strings.Contains(row, "namesake") {
					assert.Contains(t, rows, row, table)
				}
			}
		}
	})
	t.Run("in one workspace", func(t *testing.T) {
		w := world(t)
		require.NoError(t, w.auth.AddMember(t.Context(), staysID, "namesake", platauth.RoleMember))
		remove(w)
		assert.Equal(t, "2 2", named(w, staysProject), "nobody can see whose rows these are")
		assert.Zero(t, w.count(t, `SELECT count(*) FROM activities WHERE actor_id = 'nils' AND actor_name = 'Name of nils'`), "a row with the id is theirs")
	})
	t.Run("in a workspace that the person left before", func(t *testing.T) {
		w := world(t)
		w.row(t, "audit_log", map[string]any{"project_id": otherProject, "actor": "nils"})
		remove(w)
		assert.Equal(t, "0 0", named(w, otherProject))
	})
}

// An account whose sign-in could not be deleted stays for a day, in which the person
// can try again or use the account.
func TestAnAccountThatIsNotClosed(t *testing.T) {
	w := newServer(t)
	w.open(t, staysID, staysKey, staysProject)
	w.people(t)
	require.NoError(t, w.auth.EmptyAccount(t.Context(), "nils", nil))
	w.exec(t, `UPDATE account_deletions SET next_attempt_at = $1`, time.Now())
	w.remover.Sweep(t.Context())
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM account_deletions WHERE attempts = 0 AND emptied_at IS NULL AND next_attempt_at > $1`,
		time.Now().Add(repeatEvery/2)), "it is no failure of the worker")
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM users WHERE id = 'nils'`))
	assert.Zero(t, w.count(t, `SELECT count(*) FROM notifications WHERE user_id = 'nils'`))

	require.NoError(t, w.auth.AddMember(t.Context(), staysID, "nils", platauth.RoleMember))
	w.row(t, "notifications", map[string]any{"user_id": "nils"})
	w.exec(t, `UPDATE account_deletions SET next_attempt_at = $1`, time.Now())
	w.remover.Sweep(t.Context())
	assert.Zero(t, w.count(t, `SELECT count(*) FROM account_deletions`))
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM notifications WHERE user_id = 'nils'`), "a person who is back keeps everything")
}

// Somebody who handed a workspace over can still be the customer in Stripe.
func TestTheCustomerOfAWorkspaceThatWasHandedOver(t *testing.T) {
	w := newServer(t)
	w.open(t, staysID, staysKey, staysProject)
	require.NoError(t, w.auth.CreateUser(t.Context(), &platauth.User{ID: "nils", Email: "nils@fernwell.test"}))
	require.NoError(t, w.auth.AddMember(t.Context(), staysID, "nils", platauth.RoleMember))
	w.exec(t, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = $1`, staysID)
	w.payments.emails = map[string]string{"cus_1": "nils@fernwell.test"}
	require.NoError(t, w.auth.EmptyAccount(t.Context(), "nils", nil))
	require.NoError(t, w.auth.CloseAccount(t.Context(), "nils"))
	w.remover.Sweep(t.Context())
	assert.Equal(t, map[string]string{"cus_1": staysID + "@fernwell.test"}, w.payments.emails)
}

func TestTheWorkerClosesAnAbandonedAccount(t *testing.T) {
	w := newServer(t)
	w.open(t, staysID, staysKey, staysProject)
	w.people(t)
	sweep := func(after time.Duration) {
		w.remover.now = func() time.Time { return time.Now().Add(after) }
		w.exec(t, `UPDATE account_deletions SET next_attempt_at = $1`, time.Now())
		w.remover.Sweep(t.Context())
	}
	accounts := func() int { return w.count(t, `SELECT count(*) FROM users WHERE id = 'nils'`) }
	require.NoError(t, w.auth.EmptyAccount(t.Context(), "nils", nil))
	sweep(settleFor - time.Minute)
	require.Equal(t, 1, accounts())

	w.exec(t, `UPDATE account_deletions SET requested_at = $1`, time.Now().Add(-settleFor))
	require.NoError(t, w.auth.EmptyAccount(t.Context(), "nils", nil))
	sweep(0)
	require.Equal(t, 1, accounts(), "a new attempt of the person starts the day again")

	sweep(settleFor)
	assert.Zero(t, accounts())
	gone, err := w.auth.AccountDeleted(t.Context(), "nils")
	require.NoError(t, err)
	assert.True(t, gone, "a session of the person has ended")
	sweep(2 * settleFor)
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM account_deletions WHERE finished_at IS NOT NULL AND name = '' AND email = ''`))
}

func TestAFailedEmailChangeIsTriedAgain(t *testing.T) {
	w := newServer(t)
	w.open(t, staysID, staysKey, staysProject)
	w.people(t)
	w.exec(t, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = $1`, staysID)
	require.NoError(t, w.auth.EmptyAccount(t.Context(), "mia", nil))
	require.NoError(t, w.auth.CloseAccount(t.Context(), "mia"))
	w.payments.err = errors.New("no answer")
	w.remover.Sweep(t.Context())
	assert.Contains(t, w.text(t, `SELECT last_error FROM account_deletions`), "no answer")
	assert.Zero(t, w.count(t, `SELECT count(*) FROM account_deletions WHERE emptied_at IS NOT NULL`))
}
