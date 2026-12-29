//go:build e2e

package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

const frenchCatalog = "l10n/app_fr.arb"

// corrected is a checkout with French drafts that a pull wrote, and what a member
// reads on the server.
type corrected struct {
	e2eSession
	c *Connector
}

func newCorrected(t *testing.T) corrected {
	t.Helper()
	s := newE2ESession(t)
	c := s.checkout(t)
	s.push(t, c)
	s.draftFrench(t)
	x := corrected{s, c}
	x.pull(t)
	return x
}

func (x corrected) pull(t *testing.T) *venueconn.PullResult {
	t.Helper()
	res, err := x.c.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	return res
}

func (x corrected) pushes(t *testing.T) *venueconn.PushedTranslations {
	t.Helper()
	return pushReport(t, x.e2eSession, x.c).Translations
}

// file reads a catalog of the checkout.
func (x corrected) file(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(x.c.project.Root, filepath.FromSlash(name)))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

// edits changes one message of a catalog as an editor does.
func (x corrected) edits(t *testing.T, name, key, words string) {
	t.Helper()
	m := x.file(t, name)
	m[key] = words
	raw, err := json.MarshalIndent(m, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(x.c.project.Root, filepath.FromSlash(name)), append(raw, '\n'), 0o644))
}

// french is the French translation of key on the server, with the id of its block.
func (x corrected) french(t *testing.T, key string) (words, block, rev string) {
	t.Helper()
	pr, err := x.c.client.Pull(context.Background(), 0, nil, 0)
	require.NoError(t, err)
	for _, sb := range pr.Blocks {
		if sb.ItemName == arbSource && sb.Name == key {
			b := apiclient.SyncBlockToBlock(sb)
			return b.TargetText("fr"), sb.ID, model.TargetRevision(b, "fr")
		}
	}
	require.Failf(t, "the server has no such block", "%s", key)
	return "", "", ""
}

// writes changes the French translation of key as a member does in the editor.
func (x corrected) writes(t *testing.T, key, words string) {
	t.Helper()
	_, block, rev := x.french(t, key)
	resp := x.call(t, http.MethodPost, "/api/v1/"+x.ws+"/projects/"+x.pid+"/streams/main/changes",
		fmt.Sprintf(`{"schema":"kapi.change/v1","ops":[{"op":"set_content","at":{"doc":%q,"block":%q,"edition":"fr"},"if_match":%q,"text":%q}]}`,
			arbSource, block, rev, words))
	require.Equal(t, http.StatusOK, resp.code, resp.body)
	require.Contains(t, resp.body, `"applied"`)
	got, _, _ := x.french(t, key)
	require.Equal(t, words, got)
}

// A person corrects a draft that a pull wrote, twice, and pushes each time. Each
// test here stays within the three pushes that the server takes at once.
func TestCorrectionE2E_ACorrectionInAFileReachesTheServer(t *testing.T) {
	x := newCorrected(t)
	for _, words := range []string{"Au revoir", "À bientôt"} {
		x.edits(t, frenchCatalog, "farewell", words)
		got := x.pushes(t)
		require.NotNil(t, got)
		assert.Equal(t, map[string]int{"fr": 1}, got.Corrected)
		assert.Empty(t, got.Kept)
		on, _, _ := x.french(t, "farewell")
		assert.Equal(t, words, on)
		assert.Empty(t, x.pull(t).Held)
		assert.Equal(t, words, x.file(t, frenchCatalog)["farewell"])
		assert.Nil(t, x.pushes(t))
	}
}

// The original changes after a correction. The correction stays, and the server
// shows it for review.
func TestCorrectionE2E_ACorrectionOfAnEarlierOriginalIsForReview(t *testing.T) {
	x := newCorrected(t)
	x.edits(t, frenchCatalog, "farewell", "Au revoir")
	require.NotNil(t, x.pushes(t))
	assert.Zero(t, x.grade(t, x.c, "farewell").staleCount)

	x.edits(t, arbSource, "farewell", "See you soon")
	x.push(t, x.c)
	on, _, _ := x.french(t, "farewell")
	assert.Equal(t, "Au revoir", on)
	assert.Equal(t, 1, x.grade(t, x.c, "farewell").staleCount, "it was made for the earlier original")
	x.pull(t)
	assert.Equal(t, "Au revoir", x.file(t, frenchCatalog)["farewell"])
}

// A member changed the translation on the server after the pull, and somebody
// corrected the same one in the file. Both stay where they are, and the push and
// the pull report it.
func TestCorrectionE2E_AMembersChangeOnTheServerStays(t *testing.T) {
	x := newCorrected(t)
	x.writes(t, "farewell", "Salut")
	x.edits(t, frenchCatalog, "farewell", "Au revoir")
	got := x.pushes(t)
	require.NotNil(t, got)
	assert.Equal(t, map[string]int{"fr": 1}, got.Kept)
	assert.Empty(t, got.Corrected)
	on, _, _ := x.french(t, "farewell")
	assert.Equal(t, "Salut", on)

	held := x.pull(t).Held
	require.Len(t, held, 1)
	assert.Equal(t, venueconn.HeldUnsent, held[0].Rule)
	assert.Equal(t, "Au revoir", x.file(t, frenchCatalog)["farewell"])
}

// A clone has the files and no record of them, as a checkout in CI does.
func TestCorrectionE2E_ACorrectionInAClone(t *testing.T) {
	x := newCorrected(t)
	files := map[string]string{}
	for _, name := range []string{arbSource, frenchCatalog} {
		raw, err := os.ReadFile(filepath.Join(x.c.project.Root, filepath.FromSlash(name)))
		require.NoError(t, err)
		files[name] = string(raw)
	}
	drafted := x.file(t, frenchCatalog)["farewell"].(string)
	clone := func(french string) corrected {
		files := map[string]string{arbSource: files[arbSource], frenchCatalog: strings.Replace(files[frenchCatalog], drafted, french, 1)}
		return corrected{x.e2eSession, checkoutAt(t, x.url, "/"+x.ws+"/"+x.pid, x.pid, x.token, "en-US", files,
			coreproj.Collection{Name: "app", Path: arbSource, Target: "l10n/app_{lang}.arb"})}
	}
	got := clone("Au revoir").pushes(t)
	require.NotNil(t, got)
	assert.Equal(t, map[string]int{"fr": 1}, got.Corrected)
	on, _, _ := x.french(t, "farewell")
	assert.Equal(t, "Au revoir", on)

	// A branch that is behind has the draft, which the server had.
	assert.Nil(t, clone(drafted).pushes(t))
	on, _, _ = x.french(t, "farewell")
	assert.Equal(t, "Au revoir", on)
}
