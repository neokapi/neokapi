package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims are the JWT claims carried in neokapi access tokens.
type Claims struct {
	jwt.RegisteredClaims
	Email string `json:"email"`
	Name  string `json:"name"`
	// TokenID is set on a session JWT minted by exchanging an API token. The
	// JWT then acts as that token, which the server loads again on each
	// request: its scopes narrow the request, a tool token's work is recorded
	// as the tool's, a push it commits carries no approval, and once the
	// token is deleted or expired the JWT is refused.
	TokenID string `json:"tid,omitempty"`
	// SessionID names the sign-in a person's session JWT belongs to. Each
	// refresh keeps it, and it ends when the person signs out. It is empty on
	// a JWT that belongs to no sign-in.
	SessionID string `json:"sid,omitempty"`
}

const (
	// TokenIssuer identifies Bowrain as the minter of its own session JWTs. It is
	// validated on every parse, so a token signed with the session secret for
	// some other purpose can never be replayed as a session token.
	TokenIssuer = "bowrain"
	// TokenAudience scopes a regular user session JWT to the Bowrain API.
	// Validation requires this audience, rejecting a token minted for a
	// different consumer.
	TokenAudience = "bowrain-api"
	// TokenAudienceAdmin scopes an admin control-plane session JWT. It is a
	// DISTINCT audience from TokenAudience so an admin session token can never be
	// accepted on a user route and a user session token can never be accepted on
	// an admin route — the audience check enforces the admin/user split.
	TokenAudienceAdmin = "bowrain-admin"
	// TokenAudienceSetupState scopes the state carried through a third-party
	// setup redirect (the GitHub App install flow). Its own audience keeps the
	// two directions closed: a session token can never be presented as setup
	// state, and setup state — which travels through another party's URL and is
	// therefore far more exposed than a session — can never be replayed as a
	// session token.
	TokenAudienceSetupState = "bowrain-setup-state"
	// TokenAudienceGitHubLink scopes the state of a member's GitHub account
	// link. It names a person, not a workspace, so it has an audience of its
	// own: link state can never be spent as installation setup state, nor
	// the reverse.
	TokenAudienceGitHubLink = "bowrain-github-link"
)

// ErrEmptySecret is returned when a JWT operation is attempted with an empty
// HMAC secret. Signing or validating with "" is a misconfiguration that would
// otherwise produce trivially forgeable tokens, so we fail closed.
var ErrEmptySecret = errors.New("jwt: empty signing secret")

// generateToken mints a signed HS256 JWT with the Bowrain issuer and the given
// audience.
func generateToken(subject, email, name, secret, audience, tokenID string, expiry time.Duration) (string, error) {
	return signClaims(Claims{Subject: subject, Email: email, Name: name, TokenID: tokenID}, secret, audience, expiry)
}

// signClaims mints a signed HS256 JWT of claims with the Bowrain issuer, the
// given audience and the given lifetime.
func signClaims(claims Claims, secret, audience string, expiry time.Duration) (string, error) {
	if secret == "" {
		return "", ErrEmptySecret
	}
	now := time.Now()
	claims.Issuer = TokenIssuer
	claims.Audience = jwt.ClaimStrings{audience}
	claims.IssuedAt = jwt.NewNumericDate(now)
	claims.ExpiresAt = jwt.NewNumericDate(now.Add(expiry))
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("sign token: %w", err)
	}
	return signed, nil
}

// GenerateToken creates a signed user session JWT (audience bowrain-api).
func GenerateToken(user *User, secret string, expiry time.Duration) (string, error) {
	return generateToken(user.ID, user.Email, user.Name, secret, TokenAudience, "", expiry)
}

// GenerateSessionToken creates a user session JWT of the sign-in sessionID.
func GenerateSessionToken(user *User, sessionID, secret string, expiry time.Duration) (string, error) {
	return signClaims(Claims{Subject: user.ID, Email: user.Email, Name: user.Name, SessionID: sessionID}, secret, TokenAudience, expiry)
}

// GenerateExchangedToken creates a user session JWT that acts as the API token
// t: a request it authenticates is the token's request, not the member's.
func GenerateExchangedToken(user *User, t *APIToken, secret string, expiry time.Duration) (string, error) {
	if t == nil || t.ID == "" {
		return "", errors.New("exchange: no api token")
	}
	return generateToken(user.ID, user.Email, user.Name, secret, TokenAudience, t.ID, expiry)
}

// GenerateAdminToken creates a signed admin control-plane session JWT (audience
// bowrain-admin). The identity comes from the admin-realm id_token (subject,
// email, name), not the user store — admin identity is deliberately separate.
func GenerateAdminToken(subject, email, name, secret string, expiry time.Duration) (string, error) {
	return generateToken(subject, email, name, secret, TokenAudienceAdmin, "", expiry)
}

// validateToken parses and validates an HS256 JWT, requiring the Bowrain issuer,
// the given audience, and an expiry. A token for a different audience (or one
// with no expiry, or signed with a non-HS256 method) is rejected.
func validateToken(tokenString, secret, audience string) (*Claims, error) {
	if secret == "" {
		return nil, ErrEmptySecret
	}
	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(t *jwt.Token) (any, error) {
		return []byte(secret), nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(TokenIssuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return nil, fmt.Errorf("parse token: %w", err)
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token claims")
	}
	return claims, nil
}

// ValidateToken verifies a user session JWT (audience bowrain-api).
func ValidateToken(tokenString, secret string) (*Claims, error) {
	return validateToken(tokenString, secret, TokenAudience)
}

// ValidateAdminToken verifies an admin control-plane session JWT (audience
// bowrain-admin). A user session token fails this check and an admin session
// token fails ValidateToken, keeping the two identities strictly separated.
func ValidateAdminToken(tokenString, secret string) (*Claims, error) {
	return validateToken(tokenString, secret, TokenAudienceAdmin)
}

// GenerateSetupState mints the signed state a workspace carries through a
// third-party setup redirect (audience bowrain-setup-state). The workspace id
// is the subject: the redirect comes back through a URL the other party
// controls, so the workspace that started the flow has to be carried in
// something the server signed rather than read off the request.
//
// It is deliberately short-lived — long enough for a person to work through an
// install screen, nowhere near a session — and it carries no identity, only the
// workspace. Authorization is still resolved from the caller's own session when
// the state is redeemed.
func GenerateSetupState(workspaceID, secret string, expiry time.Duration) (string, error) {
	if workspaceID == "" {
		return "", errors.New("jwt: setup state requires a workspace")
	}
	return generateToken(workspaceID, "", "", secret, TokenAudienceSetupState, "", expiry)
}

// ValidateSetupState verifies setup state and returns the workspace it was
// minted for. A session token (either audience), an expired state, or one
// signed with a different key all fail — so the only way to hold valid state
// for a workspace is to have been in that workspace when the flow started.
func ValidateSetupState(tokenString, secret string) (string, error) {
	claims, err := validateToken(tokenString, secret, TokenAudienceSetupState)
	if err != nil {
		return "", err
	}
	if claims.Subject == "" {
		return "", errors.New("setup state names no workspace")
	}
	return claims.Subject, nil
}

// GenerateGitHubLinkState signs the state a member's GitHub account link
// carries through GitHub's sign-in page. It names the member, so the code
// GitHub returns links only to the member who started the link.
func GenerateGitHubLinkState(userID, secret string, expiry time.Duration) (string, error) {
	if userID == "" {
		return "", errors.New("jwt: link state requires a user")
	}
	return generateToken(userID, "", "", secret, TokenAudienceGitHubLink, "", expiry)
}

// ValidateGitHubLinkState verifies link state and returns the member it was
// minted for.
func ValidateGitHubLinkState(tokenString, secret string) (string, error) {
	claims, err := validateToken(tokenString, secret, TokenAudienceGitHubLink)
	if err != nil {
		return "", err
	}
	if claims.Subject == "" {
		return "", errors.New("link state names no user")
	}
	return claims.Subject, nil
}

// GenerateRefreshToken returns a cryptographically random opaque token string.
func GenerateRefreshToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate refresh token: %w", err)
	}
	return base64.URLEncoding.EncodeToString(b), nil
}
