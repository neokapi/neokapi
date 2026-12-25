package server

import (
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// notificationPreference is where one person hears of one kind of notification
// in a workspace. A read and a write have the same shape.
type notificationPreference struct {
	Category bstore.NotificationCategory `json:"category"`
	Channels notificationChannels        `json:"channels"`
	// SendsEmail reports whether this server sends emails of the category. When
	// it does not, the email channel changes nothing. A write ignores it.
	SendsEmail bool `json:"sends_email"`
}

// notificationChannels says which channels are on. A write leaves a channel it
// does not name as it is.
type notificationChannels struct {
	Web     *bool `json:"web,omitempty"`
	Email   *bool `json:"email,omitempty"`
	Push    *bool `json:"push,omitempty"`
	Desktop *bool `json:"desktop,omitempty"`
}

// applyTo sets the channels of p that ch names.
func (ch notificationChannels) applyTo(p *bstore.NotificationPreference) {
	for _, set := range []struct{ to, from *bool }{
		{&p.Web, ch.Web}, {&p.Email, ch.Email}, {&p.Push, ch.Push}, {&p.Desktop, ch.Desktop},
	} {
		if set.from != nil {
			*set.to = *set.from
		}
	}
}

type notificationPreferences struct {
	Preferences []notificationPreference `json:"preferences"`
}

// notificationPreferencesOf writes prefs for the client.
func (s *Server) notificationPreferencesOf(c *echo.Context, prefs []bstore.NotificationPreference) notificationPreferences {
	mails := s.sendsEmail(c)
	out := notificationPreferences{Preferences: make([]notificationPreference, 0, len(prefs))}
	for _, p := range prefs {
		out.Preferences = append(out.Preferences, notificationPreference{
			Category:   p.Category,
			Channels:   notificationChannels{Web: &p.Web, Email: &p.Email, Push: &p.Push, Desktop: &p.Desktop},
			SendsEmail: mails && p.Category.SendsEmail(),
		})
	}
	return out
}

// HandleGetNotificationPreferences returns notification preferences for the current user.
func (s *Server) HandleGetNotificationPreferences(c *echo.Context) error {
	if s.PreferenceStore == nil {
		return c.JSON(http.StatusOK, s.notificationPreferencesOf(c, bstore.DefaultPreferences("", "")))
	}

	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "not authenticated"})
	}

	wsID, _ := c.Get("workspace_id").(string)
	prefs, err := s.PreferenceStore.List(c.Request().Context(), userID, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, s.notificationPreferencesOf(c, prefs))
}

// HandleUpdateNotificationPreferences changes the channels the request names
// for the current user, and answers with all the preferences.
func (s *Server) HandleUpdateNotificationPreferences(c *echo.Context) error {
	if s.PreferenceStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "preferences not configured"})
	}

	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "not authenticated"})
	}

	var req notificationPreferences
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}

	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	prefs, err := s.PreferenceStore.List(ctx, userID, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	at := make(map[bstore.NotificationCategory]int, len(prefs))
	for i, p := range prefs {
		at[p.Category] = i
	}
	changed := make([]bstore.NotificationPreference, 0, len(req.Preferences))
	for _, want := range req.Preferences {
		i, ok := at[want.Category]
		if !ok {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("there is no notification category %q", want.Category)})
		}
		want.Channels.applyTo(&prefs[i])
		changed = append(changed, prefs[i])
	}

	if err := s.PreferenceStore.BulkUpsert(ctx, changed); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, s.notificationPreferencesOf(c, prefs))
}
