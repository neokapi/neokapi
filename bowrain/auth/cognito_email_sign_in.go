package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	ciptypes "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/smithy-go"

	"github.com/neokapi/neokapi/bowrain/resilience"
)

// CognitoEmailSignIn implements EmailSignIn with the API of a Cognito user pool. The pool
// needs EMAIL_OTP as a first factor, which the WEB_AUTHN factor can stand beside, and the
// app client needs the flow ALLOW_USER_AUTH.
//
// The requests are not signed with AWS credentials: the secret of the app client
// authorizes them, or the person's own access.
type CognitoEmailSignIn struct {
	api          *cognitoidentityprovider.Client
	clientID     string
	clientSecret string
}

// NewCognitoEmailSignIn builds the client for an app client of the pool, with its secret.
func NewCognitoEmailSignIn(ctx context.Context, pool CognitoPool, clientID, clientSecret string) (*CognitoEmailSignIn, error) {
	if clientID == "" || clientSecret == "" {
		return nil, errors.New("the app client's id and secret are required")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(pool.Region),
		awsconfig.WithHTTPClient(resilience.Client("identity:cognito", resilience.KindIdentity, identityTimeout)),
		awsconfig.WithRetryer(func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.Retryables = append([]retry.IsErrorRetryable{retry.IsErrorRetryableFunc(limitIsAnAnswer)}, o.Retryables...)
			})
		}))
	if err != nil {
		return nil, fmt.Errorf("load aws config for cognito sign-in: %w", err)
	}
	return &CognitoEmailSignIn{
		api:          cognitoidentityprovider.NewFromConfig(cfg),
		clientID:     clientID,
		clientSecret: clientSecret,
	}, nil
}

// limitIsAnAnswer stops the SDK from repeating a request that is over a limit of one
// account. Another try does not help, and the wait before it would show in our response
// time that the address has reached such a limit, which depends on its account.
func limitIsAnAnswer(err error) aws.Ternary {
	api, ok := errors.AsType[smithy.APIError](err)
	if !ok {
		return aws.UnknownTernary
	}
	switch api.(type) {
	case *ciptypes.LimitExceededException, *ciptypes.TooManyFailedAttemptsException:
		return aws.FalseTernary
	}
	return aws.UnknownTernary
}

// The parameters of Cognito's sign-in flow.
const (
	paramUsername   = "USERNAME"
	paramSecretHash = "SECRET_HASH"
	paramPreferred  = "PREFERRED_CHALLENGE"
	paramEmailCode  = "EMAIL_OTP_CODE"
	paramAnswer     = "ANSWER"
	paramCredential = "CREDENTIAL"
	// paramPasskeyOptions holds WebAuthn's request options, as JSON in a string.
	paramPasskeyOptions = "CREDENTIAL_REQUEST_OPTIONS"
)

// SendCode signs the address up first, because that is the only request whose answer
// depends on whether the address has an account. Cognito makes up a challenge for an
// address that it does not know.
func (c *CognitoEmailSignIn) SendCode(ctx context.Context, email string) (*EmailCode, error) {
	code, err := c.signUp(ctx, email)
	if _, exists := errors.AsType[*ciptypes.UsernameExistsException](err); !exists {
		return code, err
	}
	code, err = c.sendSignInCode(ctx, email)
	if errors.Is(err, ErrSignInRefused) {
		// An account that is disabled. An error would show that the address has one.
		slog.WarnContext(ctx, "cognito sent no code to an account", "error", err)
		return &EmailCode{}, nil
	}
	return code, err
}

// signUp creates an account without a password. Cognito mails the code that confirms it.
func (c *CognitoEmailSignIn) signUp(ctx context.Context, email string) (*EmailCode, error) {
	out, err := c.api.SignUp(ctx, &cognitoidentityprovider.SignUpInput{
		ClientId:       aws.String(c.clientID),
		SecretHash:     c.secretHash(email),
		Username:       aws.String(email),
		UserAttributes: []ciptypes.AttributeType{{Name: aws.String(emailAttribute), Value: aws.String(email)}},
	})
	if err != nil {
		return nil, signInError("sign up", err)
	}
	if out.UserConfirmed {
		return nil, errors.New("cognito confirmed a new account without a code")
	}
	return &EmailCode{Confirms: true, Session: aws.ToString(out.Session), Created: aws.ToString(out.UserSub)}, nil
}

// sendSignInCode mails a code to an address that has an account. The code of an account
// that was never confirmed confirms it.
func (c *CognitoEmailSignIn) sendSignInCode(ctx context.Context, email string) (*EmailCode, error) {
	out, err := c.start(ctx, email, ciptypes.ChallengeNameTypeEmailOtp, "")
	if _, unconfirmed := errors.AsType[*ciptypes.UserNotConfirmedException](err); unconfirmed {
		if _, err := c.api.ResendConfirmationCode(ctx, &cognitoidentityprovider.ResendConfirmationCodeInput{
			ClientId:   aws.String(c.clientID),
			SecretHash: c.secretHash(email),
			Username:   aws.String(email),
		}); err != nil {
			return nil, signInError("send a new confirmation code", err)
		}
		return &EmailCode{Confirms: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return c.codeSent(ctx, email, out.ChallengeName, out.AvailableChallenges, out.Session)
}

// codeSent reads Cognito's answer to a request for a code by email. Cognito returns a list
// of its challenges when it did not take the preferred one, and then it is asked again.
func (c *CognitoEmailSignIn) codeSent(ctx context.Context, email string, challenge ciptypes.ChallengeNameType,
	available []ciptypes.ChallengeNameType, session *string,
) (*EmailCode, error) {
	if challenge == ciptypes.ChallengeNameTypeSelectChallenge && slices.Contains(available, ciptypes.ChallengeNameTypeEmailOtp) {
		out, err := c.respond(ctx, email, challenge, session, map[string]string{
			paramAnswer: string(ciptypes.ChallengeNameTypeEmailOtp),
		})
		if err != nil {
			return nil, err
		}
		challenge, session = out.ChallengeName, out.Session
	}
	if challenge != ciptypes.ChallengeNameTypeEmailOtp || aws.ToString(session) == "" {
		return nil, fmt.Errorf("cognito sent no code by email: its challenge is %q", challenge)
	}
	return &EmailCode{Session: aws.ToString(session)}, nil
}

func (c *CognitoEmailSignIn) CheckCode(ctx context.Context, email string, sent *EmailCode, code string) (*EmailCodeResult, error) {
	if sent != nil && sent.Confirms {
		return c.confirm(ctx, email, sent, code)
	}
	if sent == nil || sent.Session == "" {
		return nil, ErrSignInRefused
	}
	out, err := c.respond(ctx, email, ciptypes.ChallengeNameTypeEmailOtp, aws.String(sent.Session),
		map[string]string{paramEmailCode: code})
	if err != nil {
		return nil, err
	}
	tokens, err := tokensOf(out.AuthenticationResult, out.ChallengeName)
	if err != nil {
		return nil, err
	}
	return &EmailCodeResult{Tokens: tokens}, nil
}

// confirm confirms an account with its code, and signs the person in with the session that
// Cognito returns for it. Without such a session the person needs a code for the sign-in.
func (c *CognitoEmailSignIn) confirm(ctx context.Context, email string, sent *EmailCode, code string) (*EmailCodeResult, error) {
	in := &cognitoidentityprovider.ConfirmSignUpInput{
		ClientId:         aws.String(c.clientID),
		SecretHash:       c.secretHash(email),
		Username:         aws.String(email),
		ConfirmationCode: aws.String(code),
	}
	if sent.Session != "" {
		in.Session = aws.String(sent.Session)
	}
	confirmed, err := c.api.ConfirmSignUp(ctx, in)
	if err != nil {
		return nil, signInError("confirm an account", err)
	}
	out, err := c.start(ctx, email, ciptypes.ChallengeNameTypeEmailOtp, aws.ToString(confirmed.Session))
	if err != nil {
		// The code was right, so this is not a refusal of it.
		return nil, fmt.Errorf("sign in after the confirmation: %s", err.Error())
	}
	if out.AuthenticationResult != nil {
		tokens, err := tokensOf(out.AuthenticationResult, out.ChallengeName)
		if err != nil {
			return nil, err
		}
		return &EmailCodeResult{Tokens: tokens}, nil
	}
	next, err := c.codeSent(ctx, email, out.ChallengeName, out.AvailableChallenges, out.Session)
	if err != nil {
		return nil, err
	}
	next.Created = sent.Created
	return &EmailCodeResult{Next: next}, nil
}

func (c *CognitoEmailSignIn) StartPasskey(ctx context.Context, email string) (*PasskeyChallenge, error) {
	out, err := c.start(ctx, email, ciptypes.ChallengeNameTypeWebAuthn, "")
	if _, unconfirmed := errors.AsType[*ciptypes.UserNotConfirmedException](err); unconfirmed {
		return nil, nil
	}
	if _, unknown := errors.AsType[*ciptypes.UserNotFoundException](err); unknown {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if out.ChallengeName != ciptypes.ChallengeNameTypeWebAuthn {
		return nil, nil
	}
	var options struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
	}
	if err := json.Unmarshal([]byte(out.ChallengeParameters[paramPasskeyOptions]), &options); err != nil {
		return nil, fmt.Errorf("read cognito's passkey options: %w", err)
	}
	if options.Challenge == "" || options.RPID == "" || aws.ToString(out.Session) == "" {
		return nil, errors.New("cognito's passkey options are not complete")
	}
	return &PasskeyChallenge{Session: aws.ToString(out.Session), Challenge: options.Challenge, RPID: options.RPID}, nil
}

func (c *CognitoEmailSignIn) CheckPasskey(ctx context.Context, email, session string, credential json.RawMessage) (*ProviderTokens, error) {
	if session == "" || !json.Valid(credential) {
		return nil, ErrSignInRefused
	}
	out, err := c.respond(ctx, email, ciptypes.ChallengeNameTypeWebAuthn, aws.String(session),
		map[string]string{paramCredential: string(credential)})
	if err != nil {
		return nil, err
	}
	return tokensOf(out.AuthenticationResult, out.ChallengeName)
}

func (c *CognitoEmailSignIn) HasPassword(ctx context.Context, accessToken string) (bool, error) {
	out, err := c.api.GetUserAuthFactors(ctx, &cognitoidentityprovider.GetUserAuthFactorsInput{
		AccessToken: aws.String(accessToken),
	})
	if err != nil {
		return false, signInError("read the factors of an account", err)
	}
	return slices.Contains(out.ConfiguredUserAuthFactors, ciptypes.AuthFactorTypePassword), nil
}

func (c *CognitoEmailSignIn) ReplaceAccount(ctx context.Context, accessToken, email string) (*EmailCode, error) {
	if _, err := c.api.DeleteUser(ctx, &cognitoidentityprovider.DeleteUserInput{AccessToken: aws.String(accessToken)}); err != nil {
		return nil, signInError("delete an account", err)
	}
	return c.signUp(ctx, email)
}

// start begins a choice-based sign-in. session is the one of a confirmation, or empty.
func (c *CognitoEmailSignIn) start(ctx context.Context, email string, preferred ciptypes.ChallengeNameType, session string,
) (*cognitoidentityprovider.InitiateAuthOutput, error) {
	in := &cognitoidentityprovider.InitiateAuthInput{
		AuthFlow: ciptypes.AuthFlowTypeUserAuth,
		ClientId: aws.String(c.clientID),
		AuthParameters: map[string]string{
			paramUsername:   email,
			paramSecretHash: aws.ToString(c.secretHash(email)),
			paramPreferred:  string(preferred),
		},
	}
	if session != "" {
		in.Session = aws.String(session)
	}
	out, err := c.api.InitiateAuth(ctx, in)
	if err != nil {
		return nil, signInError("start a sign-in", err)
	}
	return out, nil
}

// respond answers a challenge of Cognito.
func (c *CognitoEmailSignIn) respond(ctx context.Context, email string, challenge ciptypes.ChallengeNameType,
	session *string, answers map[string]string,
) (*cognitoidentityprovider.RespondToAuthChallengeOutput, error) {
	answers[paramUsername] = email
	answers[paramSecretHash] = aws.ToString(c.secretHash(email))
	out, err := c.api.RespondToAuthChallenge(ctx, &cognitoidentityprovider.RespondToAuthChallengeInput{
		ChallengeName:      challenge,
		ClientId:           aws.String(c.clientID),
		Session:            session,
		ChallengeResponses: answers,
	})
	if err != nil {
		return nil, signInError("answer a challenge", err)
	}
	return out, nil
}

// secretHash proves that a request comes from the app client:
// https://docs.aws.amazon.com/cognito/latest/developerguide/signing-up-users-in-your-app.html#cognito-user-pools-computing-secret-hash
func (c *CognitoEmailSignIn) secretHash(username string) *string {
	mac := hmac.New(sha256.New, []byte(c.clientSecret))
	mac.Write([]byte(username + c.clientID))
	return aws.String(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

func tokensOf(result *ciptypes.AuthenticationResultType, challenge ciptypes.ChallengeNameType) (*ProviderTokens, error) {
	if result == nil || aws.ToString(result.IdToken) == "" || aws.ToString(result.AccessToken) == "" {
		return nil, fmt.Errorf("cognito returned no tokens: its challenge is %q", challenge)
	}
	return &ProviderTokens{
		ID: aws.ToString(result.IdToken), Access: aws.ToString(result.AccessToken),
		AccessEnds: time.Now().Add(time.Duration(result.ExpiresIn) * time.Second),
	}, nil
}

// cognitoError is an error of Cognito without its message, which can quote the request:
// an address, or a code. It still matches Cognito's own error types.
type cognitoError struct {
	doing   string
	code    string
	meaning error
	cause   error
}

func (e *cognitoError) Error() string { return "cognito: " + e.doing + ": " + e.code }

func (e *cognitoError) Unwrap() []error {
	if e.meaning == nil {
		return []error{e.cause}
	}
	return []error{e.meaning, e.cause}
}

// signInError returns err with what it means for the person, and without Cognito's words.
func signInError(doing string, err error) error {
	out := &cognitoError{doing: doing, code: "no answer", cause: err}
	api, ok := errors.AsType[smithy.APIError](err)
	if !ok {
		return out
	}
	out.code = api.ErrorCode()
	switch api.(type) {
	case *ciptypes.CodeMismatchException, *ciptypes.ExpiredCodeException:
		out.meaning = ErrSignInRefused
	case *ciptypes.NotAuthorizedException:
		out.meaning = ErrSignInRefused
		// These words are Cognito's own, such as "Invalid session for the user", and tell
		// a wrong code from a wrong setting of the pool.
		out.code += ": " + api.ErrorMessage()
	case *ciptypes.LimitExceededException, *ciptypes.TooManyFailedAttemptsException, *ciptypes.TooManyRequestsException:
		out.meaning = ErrTooManySignIns
	}
	return out
}

// Compile-time assertion that the client satisfies the port.
var _ EmailSignIn = (*CognitoEmailSignIn)(nil)
