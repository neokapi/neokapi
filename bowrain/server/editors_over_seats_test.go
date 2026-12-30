package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// newEditor adds a person to a workspace as an administrator, and returns the id of
// the person and the status of the response.
func (s twoAccounts) newEditor(t *testing.T, w map[string]any, name string) (string, int) {
	t.Helper()
	u := &platauth.User{Email: name + "@fernwell.test", Name: name}
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), u))
	code, _ := s.change(t, w, http.MethodPost, "/members", `{"user_id":"`+u.ID+`","role":"admin"}`)
	return u.ID, code
}

// change sends a request of the owner in a workspace.
func (s twoAccounts) change(t *testing.T, w map[string]any, method, path, body string) (int, map[string]any) {
	t.Helper()
	return callWithToken(t, s.Server, s.admin, method, "/api/v1/"+w["slug"].(string)+path, body)
}

// formWithFewerSeats is a workspace in a trial without a card. Its owner opens the
// payment form for one seat, then adds editors, and pays the form after that.
func formWithFewerSeats(t *testing.T) (s twoAccounts, w map[string]any, subscription string, editors []string) {
	t.Helper()
	s = newTwoAccounts(t)
	w = s.onboard(t, s.admin, "fernwell")
	s.openPayment(t)
	code, form := s.billing(t, w, http.MethodPost, "/payments", teamForm)
	require.Equal(t, http.StatusOK, code, "%v", form)
	for _, name := range []string{"ada", "tove"} {
		id, code := s.newEditor(t, w, name)
		require.Less(t, code, 300, "a trial without a card has any number of editors")
		editors = append(editors, id)
	}
	s.assertReadOnly(t, w, "")
	id := form["id"].(string)
	require.True(t, s.live.Pay(id, "visa", "4242", stripetest.CardWorks))
	code, got := s.billing(t, w, http.MethodPost, "/payments/finish", `{"id":"`+id+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	return s, w, s.live.Get(id)["subscription"].(string), editors
}

// A payment form keeps its number of seats. A workspace that has more editors when the
// form is paid is read-only until they fit.
func TestEditorsOverSeats_AddedWhileTheFormWasOpen(t *testing.T) {
	s, w, _, _ := formWithFewerSeats(t)
	record := s.subscription(t, w)
	assert.Equal(t, billing.PlanTeam, record.Plan)
	assert.Equal(t, 1, record.SeatCount)
	s.assertReadOnly(t, w, billing.ReadOnlyTooManyEditors)
}

// Fewer seats at Stripe, for example in its Dashboard, have the same effect.
func TestEditorsOverSeats_FewerSeatsAtStripe(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "fernwell")
	s.openPayment(t)
	form := s.live.Get(s.pay(t, w, s.live, `{"kind":"plan","plan":"team","seats":3,"start_now":true,"return_url":"https://app.test/billing"}`))
	for _, name := range []string{"ada", "tove"} {
		_, code := s.newEditor(t, w, name)
		require.Less(t, code, 300)
	}
	s.assertReadOnly(t, w, "")

	s.setSeats(t, form["subscription"].(string), 1)
	assert.Equal(t, 1, s.subscription(t, w).SeatCount)
	s.assertReadOnly(t, w, billing.ReadOnlyTooManyEditors)
}

// Whoever has a way out gets a workspace that opens at once: the owner removes an
// editor, or buys the missing seats. A new editor has to wait.
func TestEditorsOverSeats_WaysOut(t *testing.T) {
	stored := func(s twoAccounts, w map[string]any) bool { return s.subscription(t, w).EditorsOverSeats }
	t.Run("remove the editors", func(t *testing.T) {
		s, w, _, editors := formWithFewerSeats(t)
		require.True(t, stored(s, w))
		code, got := s.change(t, w, http.MethodPost, "/members", `{"user_id":"`+editors[0]+`","role":"admin"}`)
		assert.Equal(t, http.StatusForbidden, code)
		assert.Equal(t, "workspace_read_only", got["code"])

		code, got = s.change(t, w, http.MethodPut, "/members/"+editors[0]+"/role", `{"role":"viewer"}`)
		require.Equal(t, http.StatusOK, code, "%v", got)
		s.assertReadOnly(t, w, billing.ReadOnlyTooManyEditors)
		code, got = s.change(t, w, http.MethodDelete, "/members/"+editors[1], "")
		require.Less(t, code, 300, "%v", got)
		s.assertReadOnly(t, w, "")
		assert.False(t, stored(s, w), "the workers read the stored answer")

		code, got = s.change(t, w, http.MethodPut, "/members/"+editors[0]+"/role", `{"role":"admin"}`)
		assert.Equal(t, http.StatusForbidden, code)
		assert.Equal(t, codeEditorSeatsReached, got["error"])
	})
	t.Run("buy seats", func(t *testing.T) {
		s, w, _, _ := formWithFewerSeats(t)
		code, preview := s.billing(t, w, http.MethodPost, "/preview", `{"plan":"team","seats":3}`)
		require.Equal(t, http.StatusOK, code, "%v", preview)
		code, got := s.billing(t, w, http.MethodPost, "/change", fmt.Sprintf(`{"plan":"team","seats":3,"start_now":true,"proration_date":%.0f,"due_now":%.0f}`, preview["proration_date"], preview["due_now"]))
		require.Equal(t, http.StatusOK, code, "%v", got)
		assert.Equal(t, 3, s.subscription(t, w).SeatCount)
		assert.False(t, stored(s, w))
		s.assertReadOnly(t, w, "")
	})
	t.Run("more seats at Stripe", func(t *testing.T) {
		s, w, subscription, _ := formWithFewerSeats(t)
		s.setSeats(t, subscription, 2)
		s.assertReadOnly(t, w, billing.ReadOnlyTooManyEditors)
		s.setSeats(t, subscription, 3)
		s.assertReadOnly(t, w, "")
	})
	t.Run("a plan that an administrator gives", func(t *testing.T) {
		s, w, _, _ := formWithFewerSeats(t)
		setAdminPlan(t, s.signUps, s.admin, w, "enterprise")
		assert.False(t, stored(s, w))
		s.assertReadOnly(t, w, "")
		setAdminPlan(t, s.signUps, s.admin, w, "team")
		s.assertReadOnly(t, w, billing.ReadOnlyTooManyEditors)
	})
}

// The response has the numbers, for the person who can do something about them.
func TestEditorsOverSeats_WhatThePersonReads(t *testing.T) {
	s, w, _, _ := formWithFewerSeats(t)
	const sentence = "This workspace has 3 editors and pays for 1 seat. The owner can add seats under Settings, Billing, or remove editors under Settings, People. You can still read and export everything."
	_, answer := s.change(t, w, http.MethodPost, "/tokens", `{"name":"ci"}`)
	assert.Equal(t, sentence, answer["message"])
	assert.InDelta(t, 3, answer["editors"], 0)
	assert.InDelta(t, 1, answer["seats"], 0)
	for _, path := range []string{"/permissions", "/billing"} {
		_, got := s.change(t, w, http.MethodGet, path, "")
		assert.Equal(t, map[string]any{"reason": "too_many_editors", "message": sentence, "editors": 3.0, "seats": 1.0}, got["read_only"], path)
	}
	_, editors := s.billing(t, w, http.MethodGet, "/editors", "")
	assert.Len(t, editors["editors"], 3)
	// The agent tools and gRPC give the HTTP route that does the same.
	id := w["id"].(string)
	require.EqualError(t, s.gateCall(t.Context(), id, "POST /:ws/projects"), sentence)
	require.NoError(t, s.gateCall(t.Context(), id, "PUT /:ws/roles/:rid"))
	code, _ := s.billing(t, w, http.MethodPost, "/payments", packForm)
	assert.Equal(t, http.StatusForbidden, code, "credits are for a workspace that can use them")
}

// Fewer seats that start with the next period change nothing before it.
func TestEditorsOverSeats_PlannedSeats(t *testing.T) {
	s, w, subscription, _ := formWithFewerSeats(t)
	s.setSeats(t, subscription, 3)
	require.NoError(t, s.BillingStore.SetPlannedSeats(t.Context(), w["id"].(string), 1))
	s.CheckEditorSeats(t.Context(), w["id"].(string))
	s.assertReadOnly(t, w, "")
}

// A count that fails makes no workspace read-only, and opens none.
func TestEditorsOverSeats_FailedCount(t *testing.T) {
	s, w, subscription, _ := formWithFewerSeats(t)
	id := w["id"].(string)
	db := s.advisoryDB()
	withoutRoles := func(work func()) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), `ALTER TABLE group_role_bindings RENAME TO hidden_bindings`)
		require.NoError(t, err)
		_, err = s.editorsOf(t.Context(), id)
		require.Error(t, err)
		work()
		_, err = db.ExecContext(t.Context(), `ALTER TABLE hidden_bindings RENAME TO group_role_bindings`)
		require.NoError(t, err)
	}

	withoutRoles(func() {
		why := s.readOnly(t.Context(), id)
		require.NotNil(t, why)
		assert.Equal(t, billing.ReadOnlyTooManyEditors, why.Reason)
		assert.Zero(t, why.Editors)
		assert.Contains(t, why.Error(), "This workspace has more editors than paid seats.")
	})
	s.setSeats(t, subscription, 3)
	require.Nil(t, s.readOnly(t.Context(), id))
	withoutRoles(func() {
		s.setSeats(t, subscription, 1)
		assert.Equal(t, 1, s.subscription(t, w).SeatCount)
		assert.Nil(t, s.readOnly(t.Context(), id))
	})
	s.liveEvent(t, "customer.subscription.updated", subscription)
	assert.NotNil(t, s.readOnly(t.Context(), id), "the next event counts again")
}

// A plan without a subscription at Stripe pays for no seats, whatever is stored.
func TestEditorsOverSeats_OnlyForPaidSeats(t *testing.T) {
	s := newTwoAccounts(t)
	w := s.onboard(t, s.admin, "fernwell")
	s.openPayment(t)
	id := w["id"].(string)
	for _, name := range []string{"ada", "tove"} {
		_, code := s.newEditor(t, w, name)
		require.Less(t, code, 300)
	}
	for _, plan := range []string{"", "team", "enterprise"} {
		if plan != "" {
			setAdminPlan(t, s.signUps, s.admin, w, plan)
		}
		s.CheckEditorSeats(t.Context(), id)
		assert.False(t, s.subscription(t, w).EditorsOverSeats, plan)
		_, err := s.billingStore().SetEditorsOverSeats(t.Context(), id, true)
		require.NoError(t, err)
		s.assertReadOnly(t, w, "")
	}
}

// While payment is closed nobody can buy a seat, so no workspace is read-only.
func TestEditorsOverSeats_WhilePaymentIsClosed(t *testing.T) {
	s, w, _, _ := formWithFewerSeats(t)
	_, _, err := s.billingStore().ClosePayment(t.Context(), "admin@bowrain.test", s.trial(), time.Now())
	require.NoError(t, err)
	require.NoError(t, s.PlatformConfig.Refresh(t.Context()))
	s.assertReadOnly(t, w, "")
	s.openPayment(t)
	s.assertReadOnly(t, w, billing.ReadOnlyTooManyEditors)
}

// seatStore is the billing of a workspace on Team whose editors are counted.
type seatStore struct{ mockBillingStore }

func (m *seatStore) WorkspacePlan(context.Context, string) (billing.Plan, error) {
	return m.sub.Plan, nil
}

func (m *seatStore) SetEditorsOverSeats(_ context.Context, _ string, over bool) (bool, error) {
	changed := m.sub.EditorsOverSeats != over
	m.sub.EditorsOverSeats = over
	return changed, nil
}

// onTeamThatSells is onTeam on a server where payment is open.
func onTeamThatSells(t *testing.T, seats int) *seatsFixture {
	t.Helper()
	f := onTeam(t, seats)
	f.srv.BillingStore = &seatStore{mockBillingStore{sub: f.sub}}
	f.srv.StripeClient = billing.NewStripeClient("sk_test_fake")
	f.srv.PlatformConfig = openedPayment()
	return f
}

// setSeats is a change of the seats that did not pass through the server.
func (f *seatsFixture) setSeats(seats int) {
	f.t.Helper()
	f.sub.SeatCount = seats
	f.srv.CheckEditorSeats(f.t.Context(), f.ws)
}

// readOnlyFor returns why the workspace rejects a change of its content.
func (f *seatsFixture) readOnlyFor() string {
	f.t.Helper()
	rec := f.ask(http.MethodPost, "/projects", map[string]any{"name": "New", "default_source_language": "en", "target_languages": []string{"nb"}})
	if rec.Code < 300 {
		return ""
	}
	assert.Equal(f.t, http.StatusForbidden, rec.Code, rec.Body.String())
	got := map[string]any{}
	require.NoError(f.t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(f.t, "workspace_read_only", got["code"])
	return got["reason"].(string)
}

// waysToStop has the changes that a workspace with too many editors accepts, each with
// what makes the person an editor first.
var waysToStop = map[string]func(f *seatsFixture, id string) (route string, change func() *httptest.ResponseRecorder){
	"the role of a member": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		f.make(id, platauth.RoleAdmin)
		return "PUT /:ws/members/:uid/role", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/members/"+id+"/role", map[string]string{"role": "member"})
		}
	},
	"remove a member": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		f.make(id, platauth.RoleAdmin)
		return "DELETE /:ws/members/:uid", func() *httptest.ResponseRecorder { return f.ask(http.MethodDelete, "/members/"+id, nil) }
	},
	"the role in a project": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		require.Equal(f.t, http.StatusCreated, f.join(id, "project-admin").Code)
		return "PUT /:ws/:id/members/:uid", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/"+f.pid+"/members/"+id, map[string]any{"role_id": f.role("translator")})
		}
	},
	"remove from a project": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		require.Equal(f.t, http.StatusCreated, f.join(id, "project-admin").Code)
		return "DELETE /:ws/:id/members/:uid", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodDelete, "/"+f.pid+"/members/"+id, nil)
		}
	},
	"the permissions of a role": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		require.Equal(f.t, http.StatusCreated, f.join(id, "project-admin").Code)
		return "PUT /:ws/roles/:rid", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/roles/"+f.role("project-admin"), map[string]any{"permissions": []string{"view_content", "review"}})
		}
	},
	"the permissions of a workspace role": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		f.make(id, platauth.RoleAdmin)
		return "PUT /:ws/role-overrides/:role", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/role-overrides/admin", map[string]any{"permissions": []string{"view_content", "manage_members"}})
		}
	},
	"a deny rule": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		f.make(id, platauth.RoleAdmin)
		return "POST /:ws/deny-rules", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/deny-rules", map[string]any{
				"subject_type": "user", "subject_id": id, "permissions": []string{"manage_voice", "manage_terms"},
			})
		}
	},
	"a team with a deny rule": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		f.make(id, platauth.RoleAdmin)
		team := f.team()
		f.deny(platauth.DenySubjectGroup, team)
		return "POST /:ws/groups/:gid/members", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/groups/"+team+"/members", map[string]any{"user_id": id})
		}
	},
	"remove from a team": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		team, _ := f.teamOfEditors(id)
		return "DELETE /:ws/groups/:gid/members/:uid", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodDelete, "/groups/"+team+"/members/"+id, nil)
		}
	},
	"the role of a team": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		team, binding := f.teamOfEditors(id)
		return "DELETE /:ws/groups/:gid/bindings/:bid", func() *httptest.ResponseRecorder {
			return f.ask(http.MethodDelete, "/groups/"+team+"/bindings/"+binding, nil)
		}
	},
	"delete a team": func(f *seatsFixture, id string) (string, func() *httptest.ResponseRecorder) {
		team, _ := f.teamOfEditors(id)
		return "DELETE /:ws/groups/:gid", func() *httptest.ResponseRecorder { return f.ask(http.MethodDelete, "/groups/"+team, nil) }
	},
}

func (f *seatsFixture) make(id string, role platauth.Role) {
	f.t.Helper()
	require.NoError(f.t, f.srv.AuthStore.UpdateRole(f.t.Context(), f.ws, id, role, platauth.WorkspaceRoles))
}

// teamOfEditors returns a team that makes a person an editor, and its role in the project.
func (f *seatsFixture) teamOfEditors(id string) (team, binding string) {
	f.t.Helper()
	team = f.team(id)
	rec := f.ask(http.MethodPost, "/groups/"+team+"/bindings", map[string]any{"project_id": f.pid, "role_id": f.role("project-admin")})
	require.Equal(f.t, http.StatusCreated, rec.Code, rec.Body.String())
	bindings, err := f.srv.AuthStore.ListGroupRoleBindings(f.t.Context(), team)
	require.NoError(f.t, err)
	require.Len(f.t, bindings, 1)
	return team, bindings[0].ID
}

// Each change of who may do what is possible while there are too many editors, and the
// workspace is open after it. The same changes are rejected in a workspace that is
// read-only for another reason.
func TestEditorsOverSeats_ChangesOfAccess(t *testing.T) {
	for name, prepare := range waysToStop {
		t.Run(name, func(t *testing.T) {
			f := onTeamThatSells(t, 5)
			id := f.person("ada", platauth.RoleMember)
			route, stop := prepare(f, id)
			f.setSeats(1)
			require.Equal(t, "too_many_editors", f.readOnlyFor())
			_, listed := writesWithTooManyEditors[route]
			_, always := writesInReadOnly[route]
			assert.True(t, listed || always, route)

			rec := stop()
			require.Less(t, rec.Code, 300, rec.Body.String())
			assert.Empty(t, f.readOnlyFor())
		})
	}
}

// Nobody becomes an editor while there are too many.
func TestEditorsOverSeats_NoNewEditor(t *testing.T) {
	for name, way := range waysToEdit {
		t.Run(name, func(t *testing.T) {
			f := onTeamThatSells(t, 5)
			f.person("ada", platauth.RoleAdmin)
			change := way.prepare(f, f.person("tove", platauth.RoleMember))
			f.setSeats(1)
			rec := change()
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Regexp(t, codeEditorSeatsReached+"|workspace_read_only", rec.Body.String())
		})
	}
}

// setSeats changes the seats of a subscription at Stripe, and delivers the event.
func (s twoAccounts) setSeats(t *testing.T, subscription string, seats int) {
	t.Helper()
	sub := s.live.Get(subscription)
	sub["items"].(stripetest.Object)["data"].([]any)[0].(stripetest.Object)["quantity"] = seats
	s.live.Update(subscription, stripetest.Object{"items": sub["items"]})
	s.liveEvent(t, "customer.subscription.updated", subscription)
}
