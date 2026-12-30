package auth

import (
	"context"
	"errors"
)

// IdentityAdmin is the seam for writes to an identity provider with an admin
// account of the server, as with Keycloak. Bowrain owns its own user records and
// mints its own session, so it only reaches into the provider to keep the email
// address there in sync with a change that Bowrain has verified. Cognito has
// EmailChanger instead.
type IdentityAdmin interface {
	// UpdateUserEmail sets a new email for the user identified by subject (the
	// OIDC `sub`) and marks it verified. Bowrain calls it once the person has
	// opened the link that was mailed to the new address.
	UpdateUserEmail(ctx context.Context, subject, newEmail string) error
}

// EmailChanger changes the address that a person signs in with by their own access,
// which a fresh sign-in gives. The provider sends a code to the new address, and the
// old one stays until the person has entered it.
type EmailChanger interface {
	// SendEmailCode asks the provider to send a code to newEmail.
	SendEmailCode(ctx context.Context, accessToken, newEmail string) error
	// ConfirmEmailCode changes the address, with the code from that email.
	ConfirmEmailCode(ctx context.Context, accessToken, code string) error
	// VerifiedEmail returns the address that the person signs in with now. A code
	// belongs to the address that was asked for last, so only the provider has the one
	// that a code changed it to. An address that is not verified is an error.
	VerifiedEmail(ctx context.Context, accessToken string) (string, error)
}

// What an EmailChanger's error means for the person.
var (
	// ErrEmailTaken is an address that another sign-in has.
	ErrEmailTaken = errors.New("the email address belongs to another sign-in")
	// ErrWrongEmailCode is a code that is not the one from the email.
	ErrWrongEmailCode = errors.New("the code is wrong")
	// ErrEmailChangeEnded is a code or an access that is no longer valid. The
	// person starts again.
	ErrEmailChangeEnded = errors.New("the change of the email address has ended")
	// ErrTooManyEmailCodes is a limit of the provider. The person waits.
	ErrTooManyEmailCodes = errors.New("too many tries to change the email address")
)

// SignInDeleter deletes the sign-in of a person at the identity provider, after
// they confirmed it with a fresh sign-in. subject is their OIDC sub, and
// accessToken is the access of that fresh sign-in. A sign-in that is gone already
// is no error.
type SignInDeleter interface {
	DeleteSignIn(ctx context.Context, subject, accessToken string) error
}

// Compile-time assertions that the clients of the providers satisfy the ports.
var (
	_ IdentityAdmin = (*KeycloakAdminClient)(nil)
	_ SignInDeleter = (*KeycloakAdminClient)(nil)
	_ SignInDeleter = (*CognitoCredentialManager)(nil)
	_ EmailChanger  = (*CognitoCredentialManager)(nil)
)
