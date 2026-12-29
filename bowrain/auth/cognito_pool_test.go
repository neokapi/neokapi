package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCognitoPoolFromIssuer(t *testing.T) {
	tests := []struct {
		name       string
		issuer     string
		wantPool   string
		wantRegion string
		wantErr    bool
	}{
		{
			name:       "valid cognito issuer",
			issuer:     "https://cognito-idp.eu-north-1.amazonaws.com/eu-north-1_Q1N15Ny0P",
			wantPool:   "eu-north-1_Q1N15Ny0P",
			wantRegion: "eu-north-1",
		},
		{
			name:       "trailing slash tolerated",
			issuer:     "https://cognito-idp.us-east-1.amazonaws.com/us-east-1_AbCd1234/",
			wantPool:   "us-east-1_AbCd1234",
			wantRegion: "us-east-1",
		},
		{
			name:    "keycloak issuer rejected",
			issuer:  "https://auth.bowrain.cloud/realms/bowrain",
			wantErr: true,
		},
		{
			name:    "cognito host without pool rejected",
			issuer:  "https://cognito-idp.eu-north-1.amazonaws.com/",
			wantErr: true,
		},
		{
			name:    "empty issuer rejected",
			issuer:  "",
			wantErr: true,
		},
		{
			name:    "lookalike host rejected",
			issuer:  "https://cognito-idp.eu-north-1.amazonaws.com.evil.example/pool",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CognitoPoolFromIssuer(tt.issuer)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantPool, got.ID)
			assert.Equal(t, tt.wantRegion, got.Region)
		})
	}
}
