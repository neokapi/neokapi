package registry_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/registry"
)

func TestUnregister(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	format, err := reg.Detect("clip.mp4", registry.DetectOptions{ExtensionOnly: true})
	require.NoError(t, err)
	require.Equal(t, registry.FormatID("video"), format)

	reg.Unregister("video")
	_, err = reg.Detect("clip.mp4", registry.DetectOptions{ExtensionOnly: true})
	require.Error(t, err)
	_, err = reg.NewReader("video")
	require.ErrorIs(t, err, registry.ErrUnknownFormat)
	_, err = reg.ResolveReader("video")
	require.Error(t, err, "a format that reads another inside its files does not find it either")
	assert.False(t, reg.HasWriter("video"))
	assert.Nil(t, reg.FormatInfo("video"))
	assert.True(t, reg.HasReader("json"))
}
