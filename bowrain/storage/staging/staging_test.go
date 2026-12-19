package staging_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage/staging"
)

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestChunkKey(t *testing.T) {
	d := digestOf("chunk")
	k := staging.ChunkKey("ws-a", "p-1", d)
	owner, digest, ok := staging.Parse(k)
	require.True(t, ok, k)
	assert.Equal(t, d, digest)
	assert.Equal(t, staging.Owner("ws-a", "p-1"), owner)

	assert.Equal(t, k, staging.ChunkKey("ws-a", "p-2", d), "projects of one workspace share its staging")
	assert.NotEqual(t, k, staging.ChunkKey("ws-b", "p-1", d), "workspaces do not")
	assert.NotEqual(t, staging.ChunkKey("", "p-1", d), staging.ChunkKey("", "p-2", d), "projects of no workspace do not")
	assert.NotEqual(t, staging.ChunkKey("p-1", "x", d), staging.ChunkKey("", "p-1", d), "a workspace id never names a project's staging")
}

func TestParseRefusesOtherKeys(t *testing.T) {
	d := digestOf("chunk")
	owner := staging.Owner("ws-a", "")
	for _, key := range []string{
		d,
		"staging/../" + d,
		"staging/" + owner + "/" + d + "/x",
		"staging/" + owner + "/../" + d,
		"staging/ws-a/" + d,
		"staging/" + strings.ToUpper(owner) + "/" + d,
		"staging/" + owner[:31] + "/" + d,
		"staging/" + owner + "/" + d[:63],
		"staging/" + owner + "//" + d,
		"blobs/staging/" + owner + "/" + d,
		"",
	} {
		_, _, ok := staging.Parse(key)
		assert.False(t, ok, "%q", key)
	}
}

func TestDigest(t *testing.T) {
	d := digestOf("chunk")
	got, ok := staging.Digest(d)
	assert.True(t, ok)
	assert.Equal(t, d, got)
	got, ok = staging.Digest(staging.ChunkKey("ws-a", "", d))
	assert.True(t, ok)
	assert.Equal(t, d, got)
	_, ok = staging.Digest("staging/../" + d)
	assert.False(t, ok)
	_, ok = staging.Digest("manifest.json")
	assert.False(t, ok)
}
