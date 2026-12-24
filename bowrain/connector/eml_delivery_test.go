package connector

import (
	"testing"

	"github.com/stretchr/testify/require"

	platform "github.com/neokapi/neokapi/bowrain/core/connector"
)

func TestEmailDelivery(t *testing.T) {
	dir := t.TempDir()
	const original = "From: editor@example.org\r\nSubject: Hello\r\nX-Reference: 123\r\n\r\nContent from the message.\r\n"
	writeFile(t, dir, "source.eml", original)
	c := setupFileConnector(t, dir)
	doc := translated(t, c, "source.eml", "target.eml", map[string]string{"Hello": "Bonjour"})
	require.Equal(t, "eml", doc.Format)
	require.Len(t, doc.Texts, 2)

	_, err := c.Publish(t.Context(), []platform.DocumentTranslation{doc}, platform.PublishOptions{})
	require.NoError(t, err)
	require.Equal(t,
		"From: editor@example.org\r\nSubject: Bonjour\r\nX-Reference: 123\r\n\r\nContent from the message.\r\n",
		readFile(t, dir, "target.eml"))
}
