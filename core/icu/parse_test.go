package icu

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/safeio"
)

func TestParseRefusesDeepNesting(t *testing.T) {
	message := func(n int) string {
		return strings.Repeat("{n, plural, other {", n) + "some words" + strings.Repeat("}}", n)
	}
	nodes, err := Parse(message(40))
	require.NoError(t, err)
	assert.True(t, HasPicker(nodes))

	_, err = Parse(message(5000))
	require.ErrorIs(t, err, safeio.ErrTooDeep)
	assert.EqualError(t, err, "the content is nested deeper than the limit of 512 levels")
}
