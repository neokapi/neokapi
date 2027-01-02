package auth

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// EmailSignIn signs a person in on Bowrain's own page: with a code that the identity
// provider mails, or with a passkey. An address without an account gets one, without a
// password. Only a provider that does this for a server has an implementation (Cognito).
//
// None of the methods tells the caller whether an address had an account before the
// person has shown that the address is theirs.
type EmailSignIn interface {
	// SendCode mails a code to the address. It creates the account when there is none. For
	// an account that the provider keeps from signing in, it returns a code that nothing
	// matches.
	SendCode(ctx context.Context, email string) (*EmailCode, error)
	// CheckCode checks the code that a person entered against the one that was sent. A
	// result with Next set means that the code was right, and that the provider asks for
	// one more, which it has mailed.
	CheckCode(ctx context.Context, email string, sent *EmailCode, code string) (*EmailCodeResult, error)
	// StartPasskey returns what the browser needs to use a passkey of the address, or nil
	// when the address has none.
	StartPasskey(ctx context.Context, email string) (*PasskeyChallenge, error)
	// CheckPasskey checks the browser's answer to a challenge. credential is the
	// AuthenticationResponseJSON of WebAuthn.
	CheckPasskey(ctx context.Context, email, session string, credential json.RawMessage) (*ProviderTokens, error)
	// HasPassword reports whether the account that the access belongs to has a password.
	HasPassword(ctx context.Context, accessToken string) (bool, error)
	// ReplaceAccount deletes the account that the access belongs to, creates a new one
	// without a password for the address, and mails its code.
	ReplaceAccount(ctx context.Context, accessToken, email string) (*EmailCode, error)
}

// EmailCode is a code that was mailed, as the provider knows it. Session is a secret: with
// the code it signs the person in.
type EmailCode struct {
	// Confirms is set for the code that confirms a new account.
	Confirms bool `json:"confirms,omitempty"`
	// Session is the provider's session that the code belongs to.
	Session string `json:"session,omitempty"`
	// Created is the subject of the account that was created for this code. Nobody has
	// set a password for it.
	Created string `json:"created,omitempty"`
}

// EmailCodeResult is what a right code led to: the tokens, or one more code.
type EmailCodeResult struct {
	Tokens *ProviderTokens
	Next   *EmailCode
}

// ProviderTokens are the tokens of a sign-in at the provider. Access can change the
// account there, so it stays on the server and is stored only as storeElevatedToken does.
type ProviderTokens struct {
	ID     string
	Access string
	// AccessEnds is when the access token expires.
	AccessEnds time.Time
}

// PasskeyChallenge is what the provider wants a passkey to sign.
type PasskeyChallenge struct {
	// Session is the provider's session that the answer belongs to. It is a secret.
	Session string
	// Challenge is base64url, as WebAuthn's JSON has it.
	Challenge string
	// RPID is the domain that the passkey belongs to.
	RPID string
}

// What an EmailSignIn's error means for the person. Any other error is a failure of the
// provider or of the server.
var (
	// ErrSignInRefused is a code or a passkey that the provider did not accept.
	ErrSignInRefused = errors.New("the identity provider did not accept the code or the passkey")
	// ErrTooManySignIns is a limit of the provider.
	ErrTooManySignIns = errors.New("the identity provider limits how often this can be tried")
)
