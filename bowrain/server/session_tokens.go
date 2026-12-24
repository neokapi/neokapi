package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

const (
	// accessTokenLifetime is how long a session JWT authenticates requests
	// before its client refreshes it.
	accessTokenLifetime = 15 * time.Minute
	// refreshTokenLifetime is how long a sign-in can be refreshed after its
	// last refresh.
	refreshTokenLifetime = 30 * 24 * time.Hour
)

// errSessionNotStored reports a sign-in whose refresh token was not saved.
var errSessionNotStored = errors.New("failed to store refresh token")

// startSession signs user in: it saves the sign-in's first refresh token and
// mints its first access token, which names the sign-in. A refresh token that
// was not saved could never be redeemed, so the client gets none.
func (s *Server) startSession(ctx context.Context, user *platauth.User) (access, refresh string, err error) {
	if refresh, err = platauth.GenerateRefreshToken(); err != nil {
		return "", "", fmt.Errorf("generate refresh token: %w", err)
	}
	sum := sha256.Sum256([]byte(refresh))
	sessionID, err := s.AuthStore.StoreRefreshToken(ctx, user.ID, hex.EncodeToString(sum[:]), time.Now().Add(refreshTokenLifetime))
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", errSessionNotStored, err)
	}
	if access, err = s.Services.Auth.GenerateSessionToken(user, sessionID, accessTokenLifetime); err != nil {
		return "", "", fmt.Errorf("generate token: %w", err)
	}
	return access, refresh, nil
}

// sessionErr answers a sign-in that startSession could not finish.
func sessionErr(c *echo.Context, err error) error {
	if errors.Is(err, errSessionNotStored) {
		return apiErr(c, http.StatusInternalServerError, errSessionNotStored.Error())
	}
	return serverErr(c, err)
}
