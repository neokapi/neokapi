package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Readers copy the program and compare its output with the guide.
func TestPublishedPreview(t *testing.T) {
	guide, err := os.ReadFile("../../web/docs/framework/integration/go-quickstart.md")
	require.NoError(t, err)
	source, err := os.ReadFile("main.go")
	require.NoError(t, err)
	page := strings.ReplaceAll(string(guide), "\r\n", "\n")
	program := strings.ReplaceAll(string(source), "\r\n", "\n")
	require.Contains(t, page, "```go\n"+program+"```")

	var out bytes.Buffer
	require.NoError(t, preview(t.Context(), strings.NewReader(catalog), &out))
	require.Contains(t, page, "```json\n"+out.String()+"```")
}

func TestPreviewPreservesStructure(t *testing.T) {
	const input = "{\r\n  \"price_each\": \"{price} each\",\r\n  \"count\": 2\r\n}\r\n"
	var out bytes.Buffer
	require.NoError(t, preview(t.Context(), strings.NewReader(input), &out))
	require.Equal(t, strings.Replace(input, "{price} each", "▒ {price} éàćĥ ▒", 1), out.String())
}
