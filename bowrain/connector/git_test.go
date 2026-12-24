package connector

import (
	"context"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitValidateRepoURL(t *testing.T) {
	tests := []struct {
		name    string
		repoURL string
		wantErr bool
	}{
		// Valid forms.
		{"https", "https://github.com/org/repo.git", false},
		{"https no .git", "https://github.com/org/repo", false},
		{"https with port", "https://ghe.example.com:8443/org/repo.git", false},
		{"https uppercase scheme", "HTTPS://github.com/org/repo.git", false},

		// Transports whose destination the connector cannot pin.
		{"ssh scheme", "ssh://git@github.com/org/repo.git", true},
		{"ssh scheme with port", "ssh://git@github.com:22/org/repo.git", true},
		{"git scheme", "git://github.com/org/repo.git", true},
		{"scp-like github", "git@github.com:org/repo.git", true},
		{"scp-like custom host", "user@host.example.com:path/to/repo", true},

		// Disallowed transports / RCE vectors.
		{"ext transport", "ext::sh -c 'touch /tmp/pwned'", true},
		{"ext transport double colon plain", "ext::git-remote-bad", true},
		{"fd transport", "fd::17", true},
		{"file scheme", "file:///etc/passwd", true},
		{"http insecure", "http://github.com/org/repo.git", true},
		{"unknown scheme", "ftp://example.com/repo", true},
		{"transport helper double colon", "transport::https://x", true},

		// Option injection.
		{"leading dash", "-oProxyCommand=evil", true},
		{"leading dash upload pack", "--upload-pack=evil", true},

		// Malformed / empty / control characters.
		{"empty", "", true},
		{"bare path", "/some/local/path", true},
		{"relative path", "./repo", true},
		{"control char", "https://github.com/org/repo\n.git", true},
		{"nul byte", "https://github.com/org/repo\x00", true},
		{"plain word", "notaurl", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRepoURL(tt.repoURL)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGitValidateBranch(t *testing.T) {
	tests := []struct {
		name    string
		branch  string
		wantErr bool
	}{
		// Valid.
		{"main", "main", false},
		{"feature slash", "feature/new-thing", false},
		{"dotted", "release/1.2.3", false},
		{"underscore", "my_branch", false},
		{"digit start", "1-hotfix", false},

		// Invalid.
		{"empty", "", true},
		{"leading dash", "-D", true},
		{"leading dash long opt", "--force", true},
		{"space", "main branch", true},
		{"tab", "main\tbranch", true},
		{"newline", "main\nrm -rf", true},
		{"control char", "main\x01", true},
		{"shell metachar", "main;rm", true},
		{"dollar", "main$(evil)", true},
		{"leading dot", ".hidden", true},
		{"leading slash", "/abs", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateBranch(tt.branch)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestNewGitConnectorRejectsUnsafeConfig(t *testing.T) {
	reg := registry.NewFormatRegistry()

	tests := []struct {
		name   string
		config map[string]string
	}{
		{"ext transport repo", map[string]string{"repo": "ext::sh -c evil"}},
		{"leading dash repo", map[string]string{"repo": "-oProxyCommand=evil"}},
		{"file scheme repo", map[string]string{"repo": "file:///etc/passwd"}},
		{"leading dash branch", map[string]string{"repo": "https://github.com/org/repo.git", "branch": "-D"}},
		{"newline branch", map[string]string{"repo": "https://github.com/org/repo.git", "branch": "main\nevil"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewGitConnector(reg, tt.config)
			require.Error(t, err)
			assert.Nil(t, c)
		})
	}
}

func TestNewGitConnectorAcceptsSafeConfig(t *testing.T) {
	reg := registry.NewFormatRegistry()

	c, err := NewGitConnector(reg, map[string]string{
		"repo":   "https://github.com/org/repo.git",
		"branch": "feature/x",
	})
	require.NoError(t, err)
	require.NotNil(t, c)
	assert.Equal(t, "https://github.com/org/repo.git", c.repoURL)
	assert.Equal(t, "feature/x", c.branch)
}

// TestNewGitConnectorHardeningConfig: the shallow knob used by one-shot
// harvesters (the context scan) parses into the expected clone behavior and
// stays off by default.
func TestNewGitConnectorHardeningConfig(t *testing.T) {
	reg := registry.NewFormatRegistry()

	hardened, err := NewGitConnector(reg, map[string]string{
		"repo":    "https://github.com/org/repo.git",
		"shallow": "true",
	})
	require.NoError(t, err)
	assert.True(t, hardened.shallow)

	plain, err := NewGitConnector(reg, map[string]string{
		"repo": "https://github.com/org/repo.git",
	})
	require.NoError(t, err)
	assert.False(t, plain.shallow)
}

// TestNewGitConnectorDefaultPatterns: the default content globs include
// Markdown/MDX (drill finding: a README/docs repository ingested zero
// content), and they match at any depth, including the repository root,
// under the shared doublestar semantics.
// Repositories that share their last name part do not share a checkout.
func TestNewGitConnectorDefaultCheckout(t *testing.T) {
	dir := func(config map[string]string) string {
		t.Helper()
		c, err := NewGitConnector(registry.NewFormatRegistry(), config)
		require.NoError(t, err)
		return c.localPath
	}
	a := dir(map[string]string{"repo": "https://example.com/acme/site.git"})
	assert.Equal(t, a, dir(map[string]string{"repo": "https://user:pass@example.com/acme/site.git"}), "a credential is no part of the name")
	for _, other := range []map[string]string{
		{"repo": "https://example.com/other/site.git"},
		{"repo": "https://example.org/acme/site.git"},
		{"repo": "https://example.com/acme/site.git", "id": "second"},
		{"repo": "https://example.com/acme/site.git", WorkspaceConfigKey: "ws"},
	} {
		assert.NotEqual(t, a, dir(other), other)
	}
}

func TestNewGitConnectorDefaultPatterns(t *testing.T) {
	reg := registry.NewFormatRegistry()
	c, err := NewGitConnector(reg, map[string]string{
		"repo": "https://github.com/org/repo.git",
	})
	require.NoError(t, err)
	assert.Equal(t, forge.DefaultContentPatterns(), c.patterns)

	for _, path := range []string{
		"README.md",                // root file: filepath.Match missed this
		"docs/guide/intro.mdx",     // deep file: filepath.Match missed this too
		"src/locales/en.json",      // nested catalog
		"index.html",               // root html
		"i18n/messages.properties", // properties bundle
		"config/locales/nb.yml",    // yaml catalog
	} {
		assert.True(t, forge.MatchesContentPatterns(c.patterns, path), "default patterns must match %s", path)
	}
	assert.False(t, forge.MatchesContentPatterns(c.patterns, "main.go"))
}

func TestNewGitConnectorDefaultsBranchToMain(t *testing.T) {
	reg := registry.NewFormatRegistry()

	c, err := NewGitConnector(reg, map[string]string{
		"repo": "https://github.com/org/repo.git",
	})
	require.NoError(t, err)
	require.NotNil(t, c)
	assert.Equal(t, "main", c.branch)
}

func TestGitRemoteCommandCarriesAuthEnv(t *testing.T) {
	reg := registry.NewFormatRegistry()
	c, err := NewGitConnector(reg, map[string]string{
		"repo":     "https://github.com/example/repo.git",
		"patterns": "**/*.json",
	})
	if err != nil {
		t.Fatalf("NewGitConnector: %v", err)
	}
	fakeGitDNS(t)

	cmd, err := c.remoteGitCommand(context.Background(), "https://"+publicGitHost+"/example/repo.git", "fetch")
	require.NoError(t, err)
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "GIT_CONFIG_KEY_0=") {
			t.Fatalf("auth env present before SetAuthEnv: %s", e)
		}
	}

	c.SetAuthEnv([]string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic abc",
	})
	cmd, err = c.remoteGitCommand(context.Background(), "https://"+publicGitHost+"/example/repo.git", "fetch")
	require.NoError(t, err)
	var found bool
	for _, e := range cmd.Env {
		if e == "GIT_CONFIG_VALUE_0=Authorization: Basic abc" {
			found = true
		}
	}
	if !found {
		t.Fatal("auth env not appended to remote git command")
	}
}
