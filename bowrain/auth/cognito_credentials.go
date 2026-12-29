package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	cipdocument "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/document"
	ciptypes "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
)

// cognitoCredentialAPI is the slice of the Cognito Identity Provider client the
// credential manager uses. Narrowing it to an interface keeps the adapter
// unit-testable with a fake that never reaches AWS. All of the operations are
// ACCESS-TOKEN authorized (they act as the signed-in user), so they need no IAM
// permission and no task-role policy.
type cognitoCredentialAPI interface {
	ListWebAuthnCredentials(ctx context.Context, in *cognitoidentityprovider.ListWebAuthnCredentialsInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.ListWebAuthnCredentialsOutput, error)
	StartWebAuthnRegistration(ctx context.Context, in *cognitoidentityprovider.StartWebAuthnRegistrationInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.StartWebAuthnRegistrationOutput, error)
	CompleteWebAuthnRegistration(ctx context.Context, in *cognitoidentityprovider.CompleteWebAuthnRegistrationInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.CompleteWebAuthnRegistrationOutput, error)
	DeleteWebAuthnCredential(ctx context.Context, in *cognitoidentityprovider.DeleteWebAuthnCredentialInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.DeleteWebAuthnCredentialOutput, error)
	DeleteUser(ctx context.Context, in *cognitoidentityprovider.DeleteUserInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.DeleteUserOutput, error)
	UpdateUserAttributes(ctx context.Context, in *cognitoidentityprovider.UpdateUserAttributesInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.UpdateUserAttributesOutput, error)
	VerifyUserAttribute(ctx context.Context, in *cognitoidentityprovider.VerifyUserAttributeInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.VerifyUserAttributeOutput, error)
	GetUser(ctx context.Context, in *cognitoidentityprovider.GetUserInput, optFns ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.GetUserOutput, error)
}

// CognitoCredentialManager implements CredentialManager against an AWS Cognito
// user pool. It relays the WebAuthn ceremony to the browser: the server holds
// the user's access token (minted on demand from the retained refresh token)
// and never exposes it; the browser only runs navigator.credentials.* on the
// relayed challenge. Safe for concurrent use — the underlying SDK client is.
type CognitoCredentialManager struct {
	api cognitoCredentialAPI
}

// NewCognitoCredentialManager builds a credential manager using the ambient AWS
// config (default credential chain) and the region of the pool, which falls back to
// the ambient config's region when empty. The pool ID is not needed: these
// operations are scoped by the caller's access token, not the pool.
func NewCognitoCredentialManager(ctx context.Context, pool CognitoPool) (*CognitoCredentialManager, error) {
	var opts []func(*awsconfig.LoadOptions) error
	if r := strings.TrimSpace(pool.Region); r != "" {
		opts = append(opts, awsconfig.WithRegion(r))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("load aws config for cognito credentials: %w", err)
	}
	return &CognitoCredentialManager{api: cognitoidentityprovider.NewFromConfig(awsCfg)}, nil
}

// InApp reports that Cognito supports the server-relayed in-app ceremony.
func (m *CognitoCredentialManager) InApp() bool { return true }

// AccountURL is empty for Cognito — management is in-app, not via a console.
func (m *CognitoCredentialManager) AccountURL(string) string { return "" }

func (m *CognitoCredentialManager) ListPasskeys(ctx context.Context, accessToken string) ([]Passkey, error) {
	if accessToken == "" {
		return nil, errors.New("access token is required")
	}
	out, err := m.api.ListWebAuthnCredentials(ctx, &cognitoidentityprovider.ListWebAuthnCredentialsInput{
		AccessToken: aws.String(accessToken),
	})
	if err != nil {
		return nil, fmt.Errorf("cognito list webauthn credentials: %w", err)
	}
	passkeys := make([]Passkey, 0, len(out.Credentials))
	for _, cred := range out.Credentials {
		pk := Passkey{
			ID:         aws.ToString(cred.CredentialId),
			Name:       aws.ToString(cred.FriendlyCredentialName),
			RPID:       aws.ToString(cred.RelyingPartyId),
			Transports: cred.AuthenticatorTransports,
		}
		if cred.CreatedAt != nil {
			pk.CreatedAt = *cred.CreatedAt
		}
		passkeys = append(passkeys, pk)
	}
	return passkeys, nil
}

func (m *CognitoCredentialManager) RegisterStart(ctx context.Context, accessToken string) (json.RawMessage, error) {
	if accessToken == "" {
		return nil, errors.New("access token is required")
	}
	out, err := m.api.StartWebAuthnRegistration(ctx, &cognitoidentityprovider.StartWebAuthnRegistrationInput{
		AccessToken: aws.String(accessToken),
	})
	if err != nil {
		return nil, fmt.Errorf("cognito start webauthn registration: %w", err)
	}
	if out.CredentialCreationOptions == nil {
		return nil, errors.New("cognito returned empty credential creation options")
	}
	// Cognito is a REST-JSON protocol, so the smithy document marshals straight
	// to JSON bytes — the opaque PublicKeyCredentialCreationOptions the browser
	// hands to navigator.credentials.create(). The server never interprets it.
	raw, err := out.CredentialCreationOptions.MarshalSmithyDocument()
	if err != nil {
		return nil, fmt.Errorf("marshal credential creation options: %w", err)
	}
	return json.RawMessage(raw), nil
}

func (m *CognitoCredentialManager) RegisterFinish(ctx context.Context, accessToken string, attestation json.RawMessage) error {
	if accessToken == "" {
		return errors.New("access token is required")
	}
	if len(attestation) == 0 {
		return errors.New("attestation is required")
	}
	// Round-trip the browser's attestation JSON through a generic value so the
	// lazy document marshals it as a JSON object (not as an opaque byte string).
	var v any
	if err := json.Unmarshal(attestation, &v); err != nil {
		return fmt.Errorf("parse attestation: %w", err)
	}
	_, err := m.api.CompleteWebAuthnRegistration(ctx, &cognitoidentityprovider.CompleteWebAuthnRegistrationInput{
		AccessToken: aws.String(accessToken),
		Credential:  cipdocument.NewLazyDocument(v),
	})
	if err != nil {
		return fmt.Errorf("cognito complete webauthn registration: %w", err)
	}
	return nil
}

func (m *CognitoCredentialManager) DeletePasskey(ctx context.Context, accessToken, credentialID string) error {
	if accessToken == "" {
		return errors.New("access token is required")
	}
	if credentialID == "" {
		return errors.New("credential id is required")
	}
	_, err := m.api.DeleteWebAuthnCredential(ctx, &cognitoidentityprovider.DeleteWebAuthnCredentialInput{
		AccessToken:  aws.String(accessToken),
		CredentialId: aws.String(credentialID),
	})
	if err != nil {
		return fmt.Errorf("cognito delete webauthn credential: %w", err)
	}
	return nil
}

// DeleteSignIn deletes the user that the access token belongs to. The caller has
// checked that the token is the one of subject.
func (m *CognitoCredentialManager) DeleteSignIn(ctx context.Context, _, accessToken string) error {
	if accessToken == "" {
		return errors.New("access token is required")
	}
	_, err := m.api.DeleteUser(ctx, &cognitoidentityprovider.DeleteUserInput{AccessToken: aws.String(accessToken)})
	if _, gone := errors.AsType[*ciptypes.UserNotFoundException](err); gone {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cognito delete user: %w", err)
	}
	return nil
}

const (
	// emailAttribute is the Cognito attribute with the address a person signs in with.
	emailAttribute = "email"
	// emailVerifiedAttribute is "true" for an address that the person has verified.
	emailVerifiedAttribute = "email_verified"
)

// SendEmailCode asks Cognito to send a code to newEmail. The pool has to keep the old
// address active until the code is entered (user_attribute_update_settings). Without
// that setting the person can sign in with neither address in the meantime.
func (m *CognitoCredentialManager) SendEmailCode(ctx context.Context, accessToken, newEmail string) error {
	if accessToken == "" {
		return errors.New("access token is required")
	}
	if newEmail == "" {
		return errors.New("new email is required")
	}
	out, err := m.api.UpdateUserAttributes(ctx, &cognitoidentityprovider.UpdateUserAttributesInput{
		AccessToken:    aws.String(accessToken),
		UserAttributes: []ciptypes.AttributeType{{Name: aws.String(emailAttribute), Value: aws.String(newEmail)}},
	})
	if err != nil {
		return fmt.Errorf("cognito update the email address: %w", emailChangeError(err))
	}
	if len(out.CodeDeliveryDetailsList) == 0 {
		return errors.New("cognito sent no code to the new email address")
	}
	return nil
}

// ConfirmEmailCode hands Cognito the code that it sent to the new address.
func (m *CognitoCredentialManager) ConfirmEmailCode(ctx context.Context, accessToken, code string) error {
	if accessToken == "" {
		return errors.New("access token is required")
	}
	if code == "" {
		return ErrWrongEmailCode
	}
	_, err := m.api.VerifyUserAttribute(ctx, &cognitoidentityprovider.VerifyUserAttributeInput{
		AccessToken:   aws.String(accessToken),
		AttributeName: aws.String(emailAttribute),
		Code:          aws.String(code),
	})
	if err != nil {
		return fmt.Errorf("cognito verify the email address: %w", emailChangeError(err))
	}
	return nil
}

// VerifiedEmail reads the address that the person signs in with now.
func (m *CognitoCredentialManager) VerifiedEmail(ctx context.Context, accessToken string) (string, error) {
	if accessToken == "" {
		return "", errors.New("access token is required")
	}
	out, err := m.api.GetUser(ctx, &cognitoidentityprovider.GetUserInput{AccessToken: aws.String(accessToken)})
	if err != nil {
		return "", fmt.Errorf("cognito get user: %w", err)
	}
	attributes := make(map[string]string, len(out.UserAttributes))
	for _, a := range out.UserAttributes {
		attributes[aws.ToString(a.Name)] = aws.ToString(a.Value)
	}
	if attributes[emailAttribute] == "" || attributes[emailVerifiedAttribute] != "true" {
		return "", errors.New("the user has no verified email address in cognito")
	}
	return attributes[emailAttribute], nil
}

// emailChangeError adds what an error of Cognito means for the person.
func emailChangeError(err error) error {
	is := func(meaning error) error { return fmt.Errorf("%w: %w", meaning, err) }
	if _, ok := errors.AsType[*ciptypes.AliasExistsException](err); ok {
		return is(ErrEmailTaken)
	}
	if _, ok := errors.AsType[*ciptypes.CodeMismatchException](err); ok {
		return is(ErrWrongEmailCode)
	}
	if _, ok := errors.AsType[*ciptypes.ExpiredCodeException](err); ok {
		return is(ErrEmailChangeEnded)
	}
	if _, ok := errors.AsType[*ciptypes.NotAuthorizedException](err); ok {
		return is(ErrEmailChangeEnded)
	}
	if _, ok := errors.AsType[*ciptypes.LimitExceededException](err); ok {
		return is(ErrTooManyEmailCodes)
	}
	if _, ok := errors.AsType[*ciptypes.TooManyFailedAttemptsException](err); ok {
		return is(ErrTooManyEmailCodes)
	}
	if _, ok := errors.AsType[*ciptypes.TooManyRequestsException](err); ok {
		return is(ErrTooManyEmailCodes)
	}
	return err
}

// Compile-time assertion that the Cognito credential manager satisfies the port.
var _ CredentialManager = (*CognitoCredentialManager)(nil)
