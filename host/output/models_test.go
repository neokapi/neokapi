package output

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/plugin/manifest"
)

func TestModelsListShowsTheLicenseAndTheCredits(t *testing.T) {
	credits := []manifest.ModelCredit{
		{Role: "model", Name: "Parser", Author: "An author", License: "Apache-2.0"},
		{Role: "training_data", Name: "A treebank", License: "CC BY-SA 4.0"},
	}
	var b bytes.Buffer
	require.NoError(t, ModelsListOutput{Total: 2, Models: []ModelRow{
		{Source: ModelSourcePlugin, Provider: "check", Model: "plain", Status: "installed", License: "MIT"},
		{Source: ModelSourcePlugin, Provider: "check", Model: "parser", Status: "available", License: "Apache-2.0", Credits: credits},
	}}.FormatText(&b))
	text := b.String()
	assert.Contains(t, text, "LICENSE")
	assert.Contains(t, text, "MIT")
	assert.NotContains(t, text, "Credits for plain")
	assert.Contains(t, text, "  Credits for parser\n    model: Parser, An author (Apache-2.0)\n    training data: A treebank (CC BY-SA 4.0)\n")
}
