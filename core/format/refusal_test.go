package format_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAsBlockRefusal(t *testing.T) {
	reason := errors.New("a header value is one line")
	block := &model.Block{ID: "tu3", Name: "subject"}

	t.Run("a refused block, wrapped by its caller", func(t *testing.T) {
		err := fmt.Errorf("write mail.eml: %w", format.RefuseBlock("eml", "fr", block, reason))
		got, ok := format.AsBlockRefusal(err)
		require.True(t, ok)
		assert.Equal(t, format.BlockRefusal{BlockID: "tu3", Locale: "fr", Reason: reason}, got)
		require.ErrorIs(t, err, reason, "the reason stays in the chain")
		assert.Equal(t, "write mail.eml: eml writer: block tu3 (subject) [fr]: a header value is one line", err.Error())
	})

	t.Run("the source edition has no locale", func(t *testing.T) {
		err := format.RefuseBlock("eml", "", &model.Block{ID: "subject", Name: "subject"}, reason)
		got, ok := format.AsBlockRefusal(err)
		require.True(t, ok)
		assert.Empty(t, got.Locale)
		assert.Equal(t, "eml writer: block subject: a header value is one line", err.Error())
	})

	t.Run("a character the format cannot represent", func(t *testing.T) {
		err := format.CheckXMLText("xliff", "fr", block, "Pain\x01frais")
		require.Error(t, err)
		got, ok := format.AsBlockRefusal(err)
		require.True(t, ok)
		assert.Equal(t, "tu3", got.BlockID)
		assert.Equal(t, model.LocaleID("fr"), got.Locale)
	})

	t.Run("an error that names no block", func(t *testing.T) {
		for _, err := range []error{
			errors.New("the disk is full"),
			format.RefuseBlock("eml", "fr", nil, reason),
			nil,
		} {
			_, ok := format.AsBlockRefusal(err)
			assert.False(t, ok, "%v", err)
		}
	})
}
