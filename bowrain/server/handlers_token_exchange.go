package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

const tokenExchangeExpiry = 1 * time.Hour

// TokenExchangeResponse is the OAuth 2.0-style response for the token exchange endpoint.
type TokenExchangeResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"` // seconds
}

// HandleTokenExchange exchanges a validated API token (bwt_*) for a short-lived JWT.
// The caller must already be authenticated via AuthMiddleware (which validates the
// API token and sets user_id, email, name on the context).
//
// A person's own JWT is exchanged for one that lasts no longer than it does, and
// only while the sign-in it belongs to stands.
func (s *Server) HandleTokenExchange(c *echo.Context) error {
	if s.Services == nil || s.Services.Auth == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "auth not configured"})
	}

	userID, _ := c.Get("user_id").(string)
	email, _ := c.Get("email").(string)
	name, _ := c.Get("name").(string)

	if userID == "" {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "not authenticated"})
	}

	user := &platauth.User{
		ID:    userID,
		Email: email,
		Name:  name,
	}

	// The JWT stands for the token that was exchanged, so a request it
	// authenticates keeps the token's scopes, tool and refusals. A JWT
	// exchanged again keeps the token, or the sign-in, it stands for.
	var token string
	var err error
	lifetime := tokenExchangeExpiry
	if apiToken, _ := c.Get(apiTokenKey).(*platauth.APIToken); apiToken != nil {
		token, err = s.Services.Auth.GenerateExchangedToken(user, apiToken, lifetime)
	} else {
		who := callerOf(c)
		if who.sessionID != "" {
			stands, err := s.AuthStore.SessionStands(c.Request().Context(), who.sessionID)
			if err != nil {
				return permissionsUnavailable(c, err)
			}
			if !stands {
				return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid token"})
			}
		}
		lifetime = min(lifetime, time.Until(who.until))
		token, err = s.Services.Auth.GenerateSessionToken(user, who.sessionID, lifetime)
	}
	if err != nil {
		return serverErr(c, fmt.Errorf("generate token: %w", err))
	}

	return c.JSON(http.StatusOK, TokenExchangeResponse{
		AccessToken: token,
		TokenType:   "Bearer",
		ExpiresIn:   int(lifetime.Seconds()),
	})
}
