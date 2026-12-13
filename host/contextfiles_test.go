package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsContextFileNamesEveryKindOfContextFile(t *testing.T) {
	for _, rel := range []string{
		"context/voice.yaml",
		"context/terms.json",
		"seeds/web.terms.json",
		"context/memory/memory.json",
		"seeds/docs.memory.json",
		"context/state/d-0d589ceffe194564.jsonl",
		".kapi/state/d-0d589ceffe194564-2.jsonl",
		"context/context.kpz",
	} {
		assert.True(t, IsContextFile(rel), rel)
	}
	for _, rel := range []string{
		"web/en/home.json",
		"src/en/strings.yaml",
		"logs/state/events.jsonl",
		"state/d-notes.jsonl",
	} {
		assert.False(t, IsContextFile(rel), rel)
	}
}
