package server

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// signingProvider is an identity provider whose token endpoint answers what
// the test sets.
type signingProvider struct {
	URL    string
	key    *rsa.PrivateKey
	answer func(w http.ResponseWriter, r *http.Request)
}

func newSigningProvider(t *testing.T) *signingProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &signingProvider{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/auth",
			"token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/certs",
		})
	})
	mux.HandleFunc("/certs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"},
		}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) { p.answer(w, r) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	return p
}

// idToken signs an id_token for the test client.
func (p *signingProvider) idToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	require.NoError(t, err)
	now := time.Now()
	all := map[string]any{
		"iss": p.URL, "aud": "test-client", "sub": "sub-1", "nonce": "nonce-1",
		"email": "ola@example.com", "email_verified": true, "name": "Ola",
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	maps.Copy(all, claims)
	raw, err := jwt.Signed(signer).Claims(all).Serialize()
	require.NoError(t, err)
	return raw
}

// TestSignInAnswers goes over the ways a sign-in ends, on each of the callbacks
// a browser reaches. A person gets a sentence of ours, and neither the browser
// nor the log gets the code, a token or the provider's own words.
func TestSignInAnswers(t *testing.T) {
	const (
		code      = "c0de-that-is-secret"
		providers = "words of the provider"
	)
	provider := newSigningProvider(t)
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.OIDCIssuerURL = provider.URL
	cfg.OIDCClientID = "test-client"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	e := srv.GetEcho()

	answerJSON := func(status int, body map[string]string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	// issued answers with an id_token that carries claims.
	issued := func(claims map[string]any) func(http.ResponseWriter, *http.Request) {
		raw := provider.idToken(t, claims)
		return answerJSON(http.StatusOK, map[string]string{
			"access_token": "access-" + code, "token_type": "Bearer", "id_token": raw,
		})
	}

	tests := []struct {
		name   string
		query  url.Values
		answer func(http.ResponseWriter, *http.Request)
		// says is the sentence the person reads. Empty expects the server's
		// generic answer.
		says   *signInStop
		logged string
	}{
		{
			name:   "the person cancelled",
			query:  url.Values{"error": {"access_denied"}, "error_description": {providers}, "state": {"state-1"}},
			says:   signInCancelled,
			logged: "access_denied",
		},
		{
			name:   "the provider refused",
			query:  url.Values{"error": {"temporarily_unavailable"}, "error_description": {providers}, "state": {"state-1"}},
			says:   signInRefused,
			logged: "temporarily_unavailable",
		},
		{
			name:  "no such sign-in was started",
			query: url.Values{"code": {code}, "state": {"another-state"}},
			says:  signInExpired,
		},
		{
			name: "the code has expired",
			answer: answerJSON(http.StatusBadRequest, map[string]string{
				"error": "invalid_grant", "error_description": providers + " " + code,
			}),
			says:   signInExpired,
			logged: "invalid_grant",
		},
		{
			name: "the provider does not know this server",
			answer: answerJSON(http.StatusUnauthorized, map[string]string{
				"error": "invalid_client", "error_description": providers + " " + code,
			}),
			logged: "invalid_client",
		},
		{
			name: "the provider is broken",
			answer: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(providers + " " + code))
			},
			logged: "502 Bad Gateway",
		},
		{
			name:   "the answer holds no id_token",
			answer: answerJSON(http.StatusOK, map[string]string{"access_token": "access-" + code, "token_type": "Bearer"}),
			logged: "no id_token",
		},
		{
			name:   "the clocks do not agree",
			answer: issued(map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}),
			says:   signInClock,
			logged: "token is expired",
		},
		{
			name:   "the token is another client's",
			answer: issued(map[string]any{"aud": "another-client"}),
			logged: "another-client",
		},
		{
			name:   "the token is another sign-in's",
			answer: issued(map[string]any{"nonce": "nonce-2"}),
			says:   signInExpired,
			logged: "nonce",
		},
		{
			name:   "the address is not verified",
			answer: issued(map[string]any{"email_verified": false}),
			says:   signInUnverified,
			logged: "email address is not verified",
		},
	}
	callbacks := []struct {
		path string
		// start stores the pending sign-in a callback finishes.
		start func(t *testing.T)
		// redirects is the callback that answers with the page a device code
		// is entered on.
		redirects bool
	}{
		{path: "/api/v1/auth/callback", start: func(t *testing.T) {
			require.NoError(t, sessionSet(t.Context(), srv.SessionStore, prefixWebAuth, "state-1",
				&webAuthEntry{CodeVerifier: "verifier-1", Nonce: "nonce-1"}, authStateTTL))
		}},
		{path: "/api/v1/auth/desktop/callback", start: func(t *testing.T) {
			require.NoError(t, sessionSet(t.Context(), srv.SessionStore, prefixDesktopAuth, "state-1",
				&desktopAuthEntry{CodeVerifier: "verifier-1", Nonce: "nonce-1", RedirectURI: "http://127.0.0.1:1/cb"}, authStateTTL))
		}},
		{path: "/api/v1/auth/device/callback", redirects: true, start: func(t *testing.T) {
			seedPendingDevice(t, srv, "device-1", "1111-2222")
			require.NoError(t, sessionSet(t.Context(), srv.SessionStore, prefixDeviceVerify, "state-1",
				&deviceVerifyEntry{CodeVerifier: "verifier-1", Nonce: "nonce-1", DeviceCode: "device-1"}, authStateTTL))
		}},
	}
	for _, cb := range callbacks {
		for _, tt := range tests {
			t.Run(strings.TrimPrefix(cb.path, "/api/v1/auth/")+"/"+tt.name, func(t *testing.T) {
				log := &logBuffer{}
				prev := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
				t.Cleanup(func() { slog.SetDefault(prev) })

				cb.start(t)
				provider.answer = tt.answer
				query := tt.query
				if query == nil {
					query = url.Values{"code": {code}, "state": {"state-1"}}
				}
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, cb.path+"?"+query.Encode(), nil))

				shown := rec.Body.String()
				switch {
				case tt.says == nil:
					assert.Equal(t, http.StatusInternalServerError, rec.Code)
					var body ErrorResponse
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
					assert.NotEmpty(t, body.Reference, "the person can quote it")
					assert.Contains(t, log.String(), body.Reference, "and it finds the cause")
				case cb.redirects:
					assert.Equal(t, http.StatusFound, rec.Code)
					at, err := url.Parse(rec.Header().Get("Location"))
					require.NoError(t, err)
					assert.Equal(t, "/device/verify", at.Path)
					shown = at.Query().Get("error")
					assert.Equal(t, tt.says.text, shown)
				default:
					assert.Equal(t, tt.says.status, rec.Code)
					assert.Contains(t, shown, tt.says.text)
				}
				assert.NotContains(t, shown, providers)
				assert.Contains(t, log.String(), tt.logged)
				for _, secret := range []string{code, "eyJ", "code=", "verifier-1"} {
					assert.NotContains(t, shown, secret)
					assert.NotContains(t, log.String(), secret)
				}
			})
		}
	}
}
