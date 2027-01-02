// Package cognitotest is an HTTP test double of an Amazon Cognito user pool: the API that
// signs people up and in, at the address the AWS SDK calls, and the OpenID Connect
// endpoints beside it. It follows the documented behaviour of a pool whose username is the
// email address, with PreventUserExistenceErrors on.
//
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/
package cognitotest

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Client is the app client that the pool accepts.
const (
	ClientID     = "test-client"
	ClientSecret = "test-client-secret"
	// RPID is the domain that the pool's passkeys belong to.
	RPID = "bowrain.test"
)

// Pool is the test double. Its fields can change between requests, under Lock.
type Pool struct {
	sync.Mutex
	// URL is the issuer, and the address of the API.
	URL string
	// RPID is the domain that passkeys belong to.
	RPID string
	// SelfServiceOff makes SignUp fail.
	SelfServiceOff bool
	// UnconfirmedCannotSignIn makes InitiateAuth fail for an account that was never
	// confirmed. Otherwise such an account gets a code, which confirms it.
	UnconfirmedCannotSignIn bool
	// NoSessionAfterConfirmation leaves the session out of ConfirmSignUp's answer.
	NoSessionAfterConfirmation bool
	// Before runs at the start of each API request. A returned code, such as
	// "LimitExceededException", is the answer. It is called without the lock.
	Before func(operation, username string) (errorCode string)

	key      *rsa.PrivateKey
	users    map[string]*User
	sessions map[string]*session
	access   map[string]string // access token → username
	codes    map[string]page   // authorization code → what it stands for
	mails    []Mail
	calls    []string
}

// User is an account of the pool.
type User struct {
	Email     string
	Sub       string
	Password  string
	Confirmed bool
	Disabled  bool
	Passkeys  []Passkey
	// confirmCode confirms the account.
	confirmCode string
}

// Mail is a code that the pool mailed.
type Mail struct {
	To   string
	Code string
}

type session struct {
	username  string
	challenge string
	// code is the one that answers EMAIL_OTP, and webauthn the challenge for WEB_AUTHN.
	code     string
	webauthn string
	// confirmed is set for the session that ConfirmSignUp returns.
	confirmed bool
	ends      time.Time
}

type page struct{ username, nonce string }

// New starts a pool.
func New(t testing.TB) *Pool {
	t.Helper()
	p, stop := Start()
	t.Cleanup(stop)
	return p
}

// Start starts a pool outside a test. stop ends it.
func Start() (p *Pool, stop func()) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	p = &Pool{
		RPID: RPID, key: key, users: map[string]*User{}, sessions: map[string]*session{},
		access: map[string]string{}, codes: map[string]page{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{$}", p.api)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/oauth2/authorize",
			"token_endpoint": p.URL + "/oauth2/token", "jwks_uri": p.URL + "/certs",
		})
	})
	mux.HandleFunc("GET /certs", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"},
		}})
	})
	mux.HandleFunc("POST /oauth2/token", p.token)
	srv := httptest.NewServer(mux)
	p.URL = srv.URL
	return p, srv.Close
}

// ClosedEnvironment points the AWS SDK at the pool, and keeps it from the developer's
// own configuration and accounts.
func (p *Pool) ClosedEnvironment(setenv func(name, value string)) {
	setenv("AWS_ENDPOINT_URL_COGNITO_IDENTITY_PROVIDER", p.URL)
	setenv("AWS_CONFIG_FILE", "/dev/null")
	setenv("AWS_SHARED_CREDENTIALS_FILE", "/dev/null")
	setenv("AWS_EC2_METADATA_DISABLED", "true")
}

// Add puts an account into the pool.
func (p *Pool) Add(u User) *User {
	p.Lock()
	defer p.Unlock()
	if u.Sub == "" {
		u.Sub = "sub-" + random(8)
	}
	p.users[u.Email] = &u
	return &u
}

// User returns a copy of an account, or nil.
func (p *Pool) User(email string) *User {
	p.Lock()
	defer p.Unlock()
	u, ok := p.users[email]
	if !ok {
		return nil
	}
	found := *u
	return &found
}

// Mails returns the codes that went to an address, the oldest first.
func (p *Pool) Mails(to string) []Mail {
	p.Lock()
	defer p.Unlock()
	var out []Mail
	for _, m := range p.mails {
		if m.To == to {
			out = append(out, m)
		}
	}
	return out
}

// Calls returns the operations of the API that were called, in order.
func (p *Pool) Calls() []string {
	p.Lock()
	defer p.Unlock()
	return slices.Clone(p.calls)
}

// SignInOnPage is a person who signs in on the pool's own page with their password. It
// returns the authorization code that the page would return to the server with.
func (p *Pool) SignInOnPage(email, nonce string) string {
	p.Lock()
	defer p.Unlock()
	code := random(16)
	p.codes[code] = page{username: email, nonce: nonce}
	return code
}

func (p *Pool) token(w http.ResponseWriter, r *http.Request) {
	p.Lock()
	defer p.Unlock()
	code := r.FormValue("code")
	at, ok := p.codes[code]
	u := p.users[at.username]
	if !ok || u == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	delete(p.codes, code)
	result := p.tokens(u, at.nonce)
	writeJSON(w, http.StatusOK, map[string]any{
		"id_token": result["IdToken"], "access_token": result["AccessToken"], "token_type": "Bearer", "expires_in": 3600,
	})
}

// failure is an error of the API.
type failure struct{ code, message string }

func (f failure) Error() string { return f.code }

func fail(code, message string) error { return failure{code, message} }

type request struct {
	ClientID         string `json:"ClientId"`
	SecretHash       string
	Username         string
	Password         string
	ConfirmationCode string
	Session          string
	AuthFlow         string
	AuthParameters   map[string]string
	ChallengeName    string
	ChallengeAnswers map[string]string `json:"ChallengeResponses"`
	AccessToken      string
	CredentialID     string `json:"CredentialId"`
	Credential       json.RawMessage
	UserAttributes   []struct{ Name, Value string }
}

func (p *Pool) api(w http.ResponseWriter, r *http.Request) {
	operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AWSCognitoIdentityProviderService.")
	var in request
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "SerializationException"})
		return
	}
	if in.Username == "" {
		in.Username = in.AuthParameters["USERNAME"] + in.ChallengeAnswers["USERNAME"]
	}
	p.Lock()
	p.calls = append(p.calls, operation)
	before := p.Before
	p.Unlock()
	if before != nil {
		if code := before(operation, in.Username); code != "" {
			status := http.StatusBadRequest
			if code == "InternalErrorException" {
				status = http.StatusInternalServerError
			}
			writeJSON(w, status, map[string]string{"__type": code, "message": "about " + in.Username})
			return
		}
	}
	p.Lock()
	defer p.Unlock()
	out, err := p.do(operation, &in)
	if err != nil {
		f, ok := errors.AsType[failure](err)
		if !ok {
			f = failure{"InvalidParameterException", err.Error()}
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"__type": f.code, "message": f.message})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (p *Pool) do(operation string, in *request) (map[string]any, error) {
	switch operation {
	case "GetUserAuthFactors", "DeleteUser", "ListWebAuthnCredentials", "StartWebAuthnRegistration",
		"CompleteWebAuthnRegistration", "DeleteWebAuthnCredential":
		u := p.users[p.access[in.AccessToken]]
		if u == nil {
			return nil, fail("NotAuthorizedException", "Invalid Access Token")
		}
		return p.forUser(operation, u, in)
	}
	hash := in.SecretHash + in.AuthParameters["SECRET_HASH"] + in.ChallengeAnswers["SECRET_HASH"]
	if in.ClientID != ClientID || hash != secretHash(in.Username) {
		return nil, fail("NotAuthorizedException", "Unable to verify secret hash for client "+in.ClientID)
	}
	switch operation {
	case "SignUp":
		return p.signUp(in)
	case "ConfirmSignUp":
		return p.confirm(in)
	case "ResendConfirmationCode":
		u := p.users[in.Username]
		if u != nil && u.Confirmed {
			return nil, fail("InvalidParameterException", "User is already confirmed.")
		}
		if u != nil {
			u.confirmCode = p.mail(in.Username)
		}
		return map[string]any{"CodeDeliveryDetails": delivery}, nil
	case "InitiateAuth":
		return p.initiate(in)
	case "RespondToAuthChallenge":
		return p.respond(in)
	}
	return nil, fail("UnknownOperationException", operation)
}

var delivery = map[string]string{"AttributeName": "email", "DeliveryMedium": "EMAIL", "Destination": "a***@e***"}

func (p *Pool) signUp(in *request) (map[string]any, error) {
	if p.SelfServiceOff {
		return nil, fail("NotAuthorizedException", "SignUp is not permitted for this user pool")
	}
	if p.users[in.Username] != nil {
		return nil, fail("UsernameExistsException", "User already exists")
	}
	u := &User{Email: in.Username, Sub: "sub-" + random(8), Password: in.Password}
	p.users[in.Username] = u
	u.confirmCode = p.mail(in.Username)
	return map[string]any{
		"UserConfirmed": false, "UserSub": u.Sub, "CodeDeliveryDetails": delivery,
		"Session": p.session(&session{username: in.Username}),
	}, nil
}

func (p *Pool) confirm(in *request) (map[string]any, error) {
	u := p.users[in.Username]
	if u == nil {
		// PreventUserExistenceErrors: the same answer as for a wrong code.
		return nil, fail("CodeMismatchException", "Invalid verification code provided, please try again.")
	}
	if u.Confirmed {
		return nil, fail("NotAuthorizedException", "User cannot be confirmed. Current status is CONFIRMED")
	}
	if in.ConfirmationCode == "" || in.ConfirmationCode != u.confirmCode {
		return nil, fail("CodeMismatchException", "Invalid verification code provided, please try again.")
	}
	u.Confirmed, u.confirmCode = true, ""
	if p.NoSessionAfterConfirmation {
		return map[string]any{}, nil
	}
	return map[string]any{"Session": p.session(&session{username: in.Username, confirmed: true})}, nil
}

func (p *Pool) initiate(in *request) (map[string]any, error) {
	if in.AuthFlow != "USER_AUTH" {
		return nil, fail("InvalidParameterException", "the test double has only USER_AUTH")
	}
	u, preferred := p.users[in.Username], in.AuthParameters["PREFERRED_CHALLENGE"]
	if u == nil {
		// A made-up challenge: nothing is mailed, and no answer is right.
		return p.challenge(in.Username, "EMAIL_OTP", ""), nil
	}
	if u.Disabled {
		return nil, fail("NotAuthorizedException", "User is disabled.")
	}
	if in.Session != "" {
		s := p.sessions[in.Session]
		delete(p.sessions, in.Session)
		if s == nil || !s.confirmed || s.username != in.Username || time.Now().After(s.ends) {
			return nil, fail("NotAuthorizedException", "Invalid session for the user.")
		}
		return map[string]any{"AuthenticationResult": p.tokens(u, ""), "ChallengeParameters": map[string]string{}}, nil
	}
	if !u.Confirmed && p.UnconfirmedCannotSignIn {
		return nil, fail("UserNotConfirmedException", "User is not confirmed.")
	}
	switch {
	case preferred == "WEB_AUTHN" && len(u.Passkeys) > 0 && u.Confirmed:
		return p.passkeyChallenge(u), nil
	case preferred == "EMAIL_OTP":
		return p.challenge(in.Username, "EMAIL_OTP", p.mail(in.Username)), nil
	}
	return p.challenge(in.Username, "SELECT_CHALLENGE", ""), nil
}

func (p *Pool) challenge(username, name, code string) map[string]any {
	out := map[string]any{
		"ChallengeName":       name,
		"Session":             p.session(&session{username: username, challenge: name, code: code}),
		"AvailableChallenges": []string{"EMAIL_OTP"},
		"ChallengeParameters": map[string]string{},
	}
	if name == "EMAIL_OTP" {
		out["ChallengeParameters"] = map[string]string{"CODE_DELIVERY_DELIVERY_MEDIUM": "EMAIL", "CODE_DELIVERY_DESTINATION": "a***@e***"}
	}
	return out
}

func (p *Pool) respond(in *request) (map[string]any, error) {
	s := p.sessions[in.Session]
	if s == nil || s.username != in.Username || s.challenge != in.ChallengeName || time.Now().After(s.ends) {
		return nil, fail("NotAuthorizedException", "Invalid session for the user, session is expired.")
	}
	u := p.users[in.Username]
	switch in.ChallengeName {
	case "SELECT_CHALLENGE":
		if u == nil || in.ChallengeAnswers["ANSWER"] != "EMAIL_OTP" {
			return nil, fail("NotAuthorizedException", "Incorrect username or password.")
		}
		delete(p.sessions, in.Session)
		return p.challenge(in.Username, "EMAIL_OTP", p.mail(in.Username)), nil
	case "EMAIL_OTP":
		if u == nil || s.code == "" || in.ChallengeAnswers["EMAIL_OTP_CODE"] != s.code {
			return nil, fail("CodeMismatchException", "Invalid code or auth state for the user.")
		}
		u.Confirmed = true
	case "WEB_AUTHN":
		if u == nil || !verifyAssertion(p.RPID, u.Passkeys, s.webauthn, in.ChallengeAnswers["CREDENTIAL"]) {
			return nil, fail("NotAuthorizedException", "Incorrect passkey.")
		}
	default:
		return nil, fail("InvalidParameterException", "no such challenge")
	}
	delete(p.sessions, in.Session)
	return map[string]any{"AuthenticationResult": p.tokens(u, ""), "ChallengeParameters": map[string]string{}}, nil
}

func (p *Pool) forUser(operation string, u *User, in *request) (map[string]any, error) {
	switch operation {
	case "GetUserAuthFactors":
		factors := []string{"EMAIL_OTP"}
		if u.Password != "" {
			factors = append(factors, "PASSWORD")
		}
		if len(u.Passkeys) > 0 {
			factors = append(factors, "WEB_AUTHN")
		}
		return map[string]any{"Username": u.Sub, "ConfiguredUserAuthFactors": factors}, nil
	case "DeleteUser":
		delete(p.users, u.Email)
		for token, username := range p.access {
			if username == u.Email {
				delete(p.access, token)
			}
		}
		return map[string]any{}, nil
	}
	return p.passkeys(operation, u, in)
}

// mail sends a code to an address and returns it.
func (p *Pool) mail(to string) string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err)
	}
	code := fmt.Sprintf("%06d", n)
	p.mails = append(p.mails, Mail{To: to, Code: code})
	return code
}

func (p *Pool) session(s *session) string {
	id := random(32)
	s.ends = time.Now().Add(3 * time.Minute)
	p.sessions[id] = s
	return id
}

func (p *Pool) tokens(u *User, nonce string) map[string]any {
	now := time.Now()
	claims := map[string]any{
		"iss": p.URL, "aud": ClientID, "sub": u.Sub, "token_use": "id",
		"email": u.Email, "email_verified": true, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	access := "access-" + random(24)
	p.access[access] = u.Email
	return map[string]any{"IdToken": p.Sign(claims), "AccessToken": access, "RefreshToken": "refresh-" + random(24), "ExpiresIn": 3600, "TokenType": "Bearer"}
}

// Sign signs an ID token with the pool's key.
func (p *Pool) Sign(claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		panic(err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		panic(err)
	}
	return raw
}

func secretHash(username string) string {
	mac := hmac.New(sha256.New, []byte(ClientSecret))
	mac.Write([]byte(username + ClientID))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// WaitForMail returns the newest code to an address once there are n of them. It gives up
// after ten seconds.
func (p *Pool) WaitForMail(ctx context.Context, to string, n int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		if mails := p.Mails(to); len(mails) >= n {
			return mails[len(mails)-1].Code, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("no mail number %d to %s: %w", n, to, ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}
