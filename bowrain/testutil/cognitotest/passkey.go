package cognitotest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"time"
)

var b64 = base64.RawURLEncoding

// Passkey is a passkey that the pool holds the public key of.
type Passkey struct {
	ID        string
	Public    *ecdsa.PublicKey
	CreatedAt time.Time
}

// Authenticator is a person's device with a passkey.
type Authenticator struct {
	ID      string
	private *ecdsa.PrivateKey
}

// NewAuthenticator makes a passkey.
func NewAuthenticator() *Authenticator {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Authenticator{ID: b64.EncodeToString([]byte(random(8))), private: private}
}

// Passkey is what a pool keeps of it.
func (a *Authenticator) Passkey() Passkey { return Passkey{ID: a.ID, Public: &a.private.PublicKey} }

// Answer signs a challenge as a browser does, and returns the AuthenticationResponseJSON.
func (a *Authenticator) Answer(challenge, rpID string) json.RawMessage {
	client, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": challenge, "origin": "https://app." + rpID})
	domain := sha256.Sum256([]byte(rpID))
	// The flags are "user present" and "user verified", and the counter is zero.
	data := append(domain[:], 0x05, 0, 0, 0, 0)
	signature, err := ecdsa.SignASN1(rand.Reader, a.private, signedBytes(data, client))
	if err != nil {
		panic(err)
	}
	answer, _ := json.Marshal(map[string]any{
		"id": a.ID, "rawId": a.ID, "type": "public-key", "clientExtensionResults": map[string]any{},
		"response": map[string]string{
			"clientDataJSON": b64.EncodeToString(client), "authenticatorData": b64.EncodeToString(data),
			"signature": b64.EncodeToString(signature),
		},
	})
	return answer
}

func signedBytes(authenticatorData, clientData []byte) []byte {
	client := sha256.Sum256(clientData)
	sum := sha256.Sum256(append(bytes.Clone(authenticatorData), client[:]...))
	return sum[:]
}

func verifyAssertion(rpID string, passkeys []Passkey, challenge, answer string) bool {
	var in struct {
		ID       string `json:"id"`
		Response struct {
			ClientData string `json:"clientDataJSON"`
			Data       string `json:"authenticatorData"`
			Signature  string `json:"signature"`
		} `json:"response"`
	}
	if challenge == "" || json.Unmarshal([]byte(answer), &in) != nil {
		return false
	}
	client, err1 := b64.DecodeString(in.Response.ClientData)
	data, err2 := b64.DecodeString(in.Response.Data)
	signature, err3 := b64.DecodeString(in.Response.Signature)
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	var signed struct{ Type, Challenge string }
	domain := sha256.Sum256([]byte(rpID))
	if json.Unmarshal(client, &signed) != nil || signed.Type != "webauthn.get" || signed.Challenge != challenge ||
		!bytes.HasPrefix(data, domain[:]) {
		return false
	}
	for _, k := range passkeys {
		if k.ID == in.ID {
			return ecdsa.VerifyASN1(k.Public, signedBytes(data, client), signature)
		}
	}
	return false
}

func (p *Pool) passkeyChallenge(u *User) map[string]any {
	challenge := b64.EncodeToString([]byte(random(16)))
	allowed := []map[string]any{}
	for _, k := range u.Passkeys {
		allowed = append(allowed, map[string]any{"type": "public-key", "id": k.ID, "transports": []string{"internal"}})
	}
	options, _ := json.Marshal(map[string]any{
		"challenge": challenge, "timeout": 180000, "rpId": p.RPID, "allowCredentials": allowed, "userVerification": "required",
	})
	return map[string]any{
		"ChallengeName":       "WEB_AUTHN",
		"Session":             p.session(&session{username: u.Email, challenge: "WEB_AUTHN", webauthn: challenge}),
		"ChallengeParameters": map[string]string{"CREDENTIAL_REQUEST_OPTIONS": string(options)},
		"AvailableChallenges": []string{"EMAIL_OTP", "WEB_AUTHN"},
	}
}

// passkeys are the operations on a person's own passkeys.
func (p *Pool) passkeys(operation string, u *User, in *request) (map[string]any, error) {
	switch operation {
	case "ListWebAuthnCredentials":
		list := []map[string]any{}
		for _, k := range u.Passkeys {
			list = append(list, map[string]any{
				"CredentialId": k.ID, "FriendlyCredentialName": "Passkey", "RelyingPartyId": p.RPID,
				"CreatedAt": float64(k.CreatedAt.Unix()), "AuthenticatorTransports": []string{"internal"},
			})
		}
		return map[string]any{"Credentials": list}, nil
	case "StartWebAuthnRegistration":
		return map[string]any{"CredentialCreationOptions": map[string]any{
			"rp": map[string]string{"id": p.RPID, "name": p.RPID},
			"user": map[string]string{
				"id": b64.EncodeToString([]byte(u.Sub)), "name": u.Email, "displayName": u.Email,
			},
			"challenge":              b64.EncodeToString([]byte(random(16))),
			"pubKeyCredParams":       []map[string]any{{"type": "public-key", "alg": -7}},
			"timeout":                60000,
			"excludeCredentials":     []any{},
			"authenticatorSelection": map[string]any{"requireResidentKey": true, "residentKey": "required", "userVerification": "required"},
		}}, nil
	case "CompleteWebAuthnRegistration":
		var credential struct {
			ID       string `json:"id"`
			Response struct {
				Attestation string `json:"attestationObject"`
			} `json:"response"`
		}
		if err := json.Unmarshal(in.Credential, &credential); err != nil {
			return nil, err
		}
		attestation, err := b64.DecodeString(credential.Response.Attestation)
		if err != nil {
			return nil, err
		}
		public := publicKey(attestation)
		if public == nil {
			return nil, fail("WebAuthnCredentialNotSupportedException", "no P-256 key in the credential")
		}
		u.Passkeys = append(u.Passkeys, Passkey{ID: credential.ID, Public: public, CreatedAt: time.Now()})
		return map[string]any{}, nil
	case "DeleteWebAuthnCredential":
		for i, k := range u.Passkeys {
			if k.ID == in.CredentialID {
				u.Passkeys = append(u.Passkeys[:i:i], u.Passkeys[i+1:]...)
				return map[string]any{}, nil
			}
		}
		return nil, fail("ResourceNotFoundException", "no such passkey")
	}
	return nil, fail("UnknownOperationException", operation)
}

// publicKey finds the P-256 key in an attestation object: the coordinates of its COSE key,
// which CBOR writes as the labels -2 and -3, each before 32 bytes.
func publicKey(attestation []byte) *ecdsa.PublicKey {
	x := bytes.Index(attestation, []byte{0x21, 0x58, 0x20})
	if x < 0 || len(attestation) < x+3+32+3+32 || !bytes.Equal(attestation[x+35:x+38], []byte{0x22, 0x58, 0x20}) {
		return nil
	}
	// The uncompressed form of a point is a 4 before its two coordinates.
	point := slices.Concat([]byte{4}, attestation[x+3:x+35], attestation[x+38:x+70])
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	if err != nil {
		return nil
	}
	return key
}
