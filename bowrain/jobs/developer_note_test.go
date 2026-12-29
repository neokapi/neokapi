package jobs

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A block keeps the developer's note in the store, and a job sends it with the
// block: in a request for a whole file, and in one for a single changed block.
// A reviewer's comment in the same place is not sent.
func TestWorker_SendsTheDevelopersNote(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		var all strings.Builder
		for _, m := range ex.Messages {
			all.WriteString(m.Text() + "\n")
		}
		sent = append(sent, all.String())
	}))
	requests := func() string {
		mu.Lock()
		defer mu.Unlock()
		out := strings.Join(sent, "\n")
		sent = nil
		return out
	}

	f := newPriorFixture(t)
	block := func(id, source string) *model.Block {
		b := model.NewBlock(id, source)
		b.SourceLocale = "en"
		return b
	}
	android := block("close", "Close")
	android.AddNote(&model.NoteAnnotation{Text: "Adjective: near", From: model.NoteFromDeveloper})
	android.AddNote(&model.NoteAnnotation{Text: "Sounds odd", From: "reviewer"})
	react := block("open", "Open")
	react.Properties[model.PropLocNote] = "Verb: opens the file"
	f.storePage(t, []*model.Block{android, react, block("save", "Save")})

	f.run(t, "all", nil)
	got := requests()
	assert.Contains(t, got, `"note": "Adjective: near"`)
	assert.Contains(t, got, `"note": "Verb: opens the file"`)
	assert.NotContains(t, got, "Sounds odd")

	one := f.blockOf(t, "Open")
	f.run(t, "one", func(job *TranslationJob) { job.RedraftBlock = one.Block.ID })
	got = requests()
	require.NotEmpty(t, got)
	assert.Contains(t, got, "Verb: opens the file")
	assert.NotContains(t, got, "Adjective: near", "the note of a block beside it")
}
