package server

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v5"
)

// usageDataView is a person's answer to the question whether Bowrain may send
// data about how they use it, as GET /auth/me and the two routes below return
// it.
type usageDataView struct {
	// Allowed is the answer, and null while there is none.
	Allowed *bool `json:"allowed"`
	// Ask is true when this sign-in may show the question.
	Ask bool `json:"ask"`
	// ServerSends is true when the server itself sends usage data. An app adds
	// whether it can send any, and shows no question when neither can.
	ServerSends bool `json:"server_sends"`
}

func (s *Server) usageDataViewOf(ctx context.Context, userID, sessionID string) (*usageDataView, error) {
	store := s.usageData()
	if store == nil {
		return nil, nil
	}
	u, err := store.UsageDataOf(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &usageDataView{Allowed: u.Allowed, Ask: u.MayAsk(sessionID), ServerSends: s.PostHogClient != nil}, nil
}

// sessionOf returns the sign-in the request belongs to, and "" for a request
// that belongs to none.
func sessionOf(c *echo.Context) string {
	id, _ := c.Get(sessionIDKey).(string)
	return id
}

// answersForThemselves returns the id of the signed-in person. A request with an
// API token is refused, because the answer is the person's own. The error is
// what the handler returns: errAnswered once the response is written.
func (s *Server) answersForThemselves(c *echo.Context) (string, error) {
	a := requestActorOf(c)
	if a.UserID == "" {
		_ = apiErr(c, http.StatusUnauthorized, "not authenticated")
		return "", errAnswered
	}
	if a.isTool() || a.TokenID != "" {
		_ = apiErr(c, http.StatusForbidden, "a person answers this question themselves, not through an API token")
		return "", errAnswered
	}
	if s.usageData() == nil {
		_ = apiErr(c, http.StatusServiceUnavailable, "this server keeps no answer about usage data")
		return "", errAnswered
	}
	return a.UserID, nil
}

type answerUsageDataRequest struct {
	Allowed *bool `json:"allowed"`
}

// HandleAnswerUsageData stores the caller's answer: PUT /auth/me/usage-data
// {allowed}. It counts at once for the events the server sends.
func (s *Server) HandleAnswerUsageData(c *echo.Context) error {
	userID, err := s.answersForThemselves(c)
	if err != nil {
		return err
	}
	var req answerUsageDataRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Allowed == nil {
		return apiErr(c, http.StatusBadRequest, "allowed is required: true or false")
	}
	ctx := c.Request().Context()
	if err := s.usageData().AnswerUsageData(ctx, userID, *req.Allowed); err != nil {
		return serverErr(c, err)
	}
	if *req.Allowed {
		s.reportInternalAccount(ctx, userID)
	}
	return s.answerWithUsageData(c, userID)
}

// HandleAskUsageData records that the caller's sign-in shows the question:
// POST /auth/me/usage-data/ask. An app shows it only when ask is true in the
// response, which happens in at most two sign-ins of a person.
func (s *Server) HandleAskUsageData(c *echo.Context) error {
	userID, err := s.answersForThemselves(c)
	if err != nil {
		return err
	}
	ask, err := s.usageData().AskUsageData(c.Request().Context(), userID, sessionOf(c))
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]bool{"ask": ask})
}

func (s *Server) answerWithUsageData(c *echo.Context, userID string) error {
	v, err := s.usageDataViewOf(c.Request().Context(), userID, sessionOf(c))
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, v)
}
