package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// logLines keeps the lines written to the service log.
type logLines struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

// with are the lines that hold a word.
func (l *logLines) with(word string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for line := range strings.Lines(l.text.String()) {
		if strings.Contains(line, word) {
			out = append(out, line)
		}
	}
	return out
}

// A project bound to a voice the workspace no longer holds is drafted without
// the voice. Its run says so once, with what to do about it, in the lines that
// the web and kapi up show, and the service log gets one line from the drafting,
// however many files and languages the run has. A project nobody has claimed is
// in no workspace, so a voice it names is gone in the same way.
func TestRun_SaysOnceThatItsVoiceIsGone(t *testing.T) {
	for name, workspace := range map[string]string{"in a workspace": "ws-voice-gone", "in none": ""} {
		t.Run(name, func(t *testing.T) { runWithoutItsVoice(t, workspace) })
	}
}

func runWithoutItsVoice(t *testing.T, workspace string) {
	const files, languages = 2, 3
	var logs logLines
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.projectIn("voice-gone", workspace)
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"fr", "de", "nb"}
	proj.Properties = map[string]string{coreprofile.PropertyProfileID: "house-gone"}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	run := h.start(h.s, p)
	h.await(run.ID)

	const why = `the voice profile "house-gone" bound at the project is not held in this workspace; bind a voice profile the workspace holds at the project`
	all, err := h.jobs.ListJobs(ctx, workspace, nil, 100)
	require.NoError(t, err)
	drafted := 0
	for _, j := range all {
		if j.ProjectID == p {
			drafted++
			assert.Equal(t, []string{why}, j.LeftOut, "%s in %s", j.ItemName, j.TargetLocale)
		}
	}
	assert.Equal(t, files*languages, drafted, "a job for each file and language")
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"), "the drafts are made all the same")

	_, payloads, err := h.runs.ListEvents(ctx, run.ID, 0)
	require.NoError(t, err)
	var said []string
	for _, payload := range payloads {
		var ev convergence.Event
		require.NoError(t, json.Unmarshal(payload, &ev))
		if strings.Contains(ev.Message, "house-gone") {
			said = append(said, ev.Message)
		}
	}
	assert.Equal(t, []string{jobs.LeftOutLine(why)}, said)
	assert.Len(t, logs.with("drafts are written without"), 1)
	assert.Less(t, len(logs.with("house-gone")), files*languages, "no line for each job: %s", strings.Join(logs.with("house-gone"), ""))
}
