package auth

import (
	"fmt"
	"net/url"
	"strings"
)

// CognitoPool is an AWS Cognito user pool.
type CognitoPool struct {
	// ID is the user pool ID, e.g. "eu-north-1_XXXXXXXXX".
	ID string
	// Region is the AWS region the pool lives in.
	Region string
}

// CognitoPoolFromIssuer derives the pool from a Cognito OIDC issuer URL of the form
// "https://cognito-idp.<region>.amazonaws.com/<userPoolId>", which the server is
// already configured with as OIDCIssuerURL. It errors if the URL is not a recognizable
// Cognito issuer, so a misconfiguration disables what needs the pool loudly rather than
// pointing it at the wrong one.
func CognitoPoolFromIssuer(issuerURL string) (CognitoPool, error) {
	u, err := url.Parse(strings.TrimSpace(issuerURL))
	if err != nil {
		return CognitoPool{}, fmt.Errorf("parse cognito issuer: %w", err)
	}
	host := u.Hostname()
	if !strings.HasPrefix(host, "cognito-idp.") || !strings.HasSuffix(host, ".amazonaws.com") {
		return CognitoPool{}, fmt.Errorf("not a cognito issuer host: %q", host)
	}
	region := strings.TrimSuffix(strings.TrimPrefix(host, "cognito-idp."), ".amazonaws.com")
	poolID := strings.Trim(u.Path, "/")
	if region == "" || poolID == "" || strings.ContainsRune(poolID, '/') {
		return CognitoPool{}, fmt.Errorf("cannot derive pool/region from cognito issuer %q", issuerURL)
	}
	return CognitoPool{ID: poolID, Region: region}, nil
}
