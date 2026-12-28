package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
)

// The Overview and Reader parity fixture: the sample samples/audience-context as
// the desktop reads it, and the Overview and the Reader the desktop draws for it.
// bowrain/server's Overview and Reader test stores the same blocks under the same
// voice and terms, and holds the server's answers to the same files.
//
//	pushed.json        the collections, the items with their blocks, and the
//	                   voice and terms at each collection's point
//	overview-summary.json   the Overview, after a checks run over the whole project
//	reader-file.json   the Reader of readerParityFile
//
// The fields the server cannot know are blanked in both files: the paths on
// disk, the blocks' keys, and when the files were read and checked. Regenerate after an
// intended change with
//
//	KAPI_UPDATE_GOLDEN=1 go test ./backend -run TestOverviewReaderParity
var overviewParityDir = filepath.Join("..", "..", "..", "host", "screens", "testdata", "overview-parity")

// readerParityFile is the file the fixture's Reader reads.
const readerParityFile = "site/locales/en/child.json"

// overviewParityKey is the fixture project's key.
const overviewParityKey workspace.ProjectKey = "prj_mapparityaaaaaaaaaaa"

// recordOverviewParityLog records the fixture's ledger through the calls kapi
// makes and writes the operations it added to path as one segment: an
// assistant's term rule a person kept, which the terms store already holds,
// and a note a person kept. Regenerate it with KAPI_UPDATE_MAP_LOG=1.
func recordOverviewParityLog(t *testing.T, app *host.App, recipe, path string) {
	t.Helper()
	ctx := t.Context()
	ws, err := app.Workspace(ctx)
	require.NoError(t, err)
	before, err := ws.Select(ctx, workspace.OpQuery{Project: overviewParityKey})
	require.NoError(t, err)
	var after int64
	for _, op := range before {
		after = max(after, op.Seq)
	}
	person := optypes.Actor{Kind: optypes.ActorPerson, Name: "asgeir"}
	term, err := app.RecordContextObservation(ctx, host.ContextObserveRequest{
		Project: recipe, Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "codex@build-01", Session: "s-map"},
		Term: "video appointment", InsteadOf: []string{"video call"},
		Evidence: []optypes.Evidence{{Path: readerParityFile, Quote: "Ask a trusted adult to book a video call with you."}},
	})
	require.NoError(t, err)
	_, err = app.DecideRule(ctx, host.RuleDecideRequest{Actor: person, Project: recipe, ID: term.ID, Answer: host.RuleAnswerKeep})
	require.NoError(t, err)
	note, err := app.RecordContextObservation(ctx, host.ContextObserveRequest{
		Project: recipe, Actor: person, Text: "Every page names the support line as the way to get help.",
	})
	require.NoError(t, err)
	_, err = app.DecideRule(ctx, host.RuleDecideRequest{Actor: person, Project: recipe, ID: note.ID, Answer: host.RuleAnswerKeep})
	require.NoError(t, err)

	ops, err := ws.Select(ctx, workspace.OpQuery{Project: overviewParityKey, After: after})
	require.NoError(t, err)
	require.NotEmpty(t, ops)
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
}

// OverviewParityPushed is pushed.json.
type OverviewParityPushed struct {
	SourceLanguage string                `json:"source_language"`
	Collections    []OverviewParityPoint `json:"collections"`
	Items          []OverviewParityItem  `json:"items"`
	Concepts       []termtypes.Concept   `json:"concepts"`
}

// OverviewParityPoint is one collection with the voice at its point.
type OverviewParityPoint struct {
	Name string `json:"name"`
	// Coordinates are the collection's point, as a push stores them.
	Coordinates map[string]string         `json:"coordinates"`
	Voice       *coreprofile.VoiceProfile `json:"voice"`
	// CarriedFrom and Carried are the word rules the voice's file carries,
	// which the profile's JSON does not hold.
	CarriedFrom string                 `json:"carried_from,omitempty"`
	Carried     []coreprofile.TermRule `json:"carried,omitempty"`
}

// OverviewParityItem is one file and its source blocks.
type OverviewParityItem struct {
	Name       string                `json:"name"`
	Format     string                `json:"format"`
	Collection string                `json:"collection"`
	Blocks     []OverviewParityBlock `json:"blocks"`
}

// OverviewParityBlock is one block as the check reads it.
type OverviewParityBlock struct {
	ID           string      `json:"id"`
	Translatable bool        `json:"translatable"`
	Runs         []model.Run `json:"runs"`
}

func TestOverviewReaderParity(t *testing.T) {
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	app := newTestApp(t)
	t.Cleanup(func() { app.shutdownEngine() })
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "..", "samples", "audience-context"))))
	recipe := filepath.Join(dir, "kapi.yaml")
	// The sample passes its checks; one sentence breaks a word rule and the
	// voice's prohibited wording, so the comparison has findings to make.
	child := filepath.Join(dir, filepath.FromSlash(readerParityFile))
	data, err := os.ReadFile(child)
	require.NoError(t, err)
	broken := strings.Replace(string(data), "Ask a trusted adult to book a video appointment with you.",
		"Ask a trusted adult to book a video call with you. It is risk-free.", 1)
	require.NotEqual(t, string(data), broken)
	require.NoError(t, os.WriteFile(child, []byte(broken), 0o644))
	// A fixed project key, so the recorded ledger reads back as this
	// project's.
	recipeData, err := os.ReadFile(recipe)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipe, []byte(strings.Replace(string(recipeData),
		"version: v1\n", "version: v1\nid: "+string(overviewParityKey)+"\n", 1)), 0o644))

	// The sample's context read into the workspace the app reads, as `kapi
	// store import ./context` reads it.
	importer := &host.App{}
	importer.InitRegistries()
	importer.ActAs(optypes.Actor{Kind: optypes.ActorPerson})
	_, err = importer.ProjectDB(t.Context(), dir)
	require.NoError(t, err)
	_, err = importer.ImportProjectContext(t.Context(), recipe, host.ContextImportRequest{Dir: filepath.Join(dir, "context")})
	require.NoError(t, err)

	// The ledger: a kept term rule the terms store also holds, and a kept
	// note, so the Overview and the Reader count each rule once.
	logPath := filepath.Join(overviewParityDir, "log.jsonl")
	if os.Getenv("KAPI_UPDATE_MAP_LOG") != "" {
		recordOverviewParityLog(t, importer, recipe, logPath)
	} else {
		segment, err := os.ReadFile(logPath)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(segment, overviewParityKey)
		require.NoError(t, err)
		ws, err := importer.Workspace(t.Context())
		require.NoError(t, err)
		_, err = ws.Record(t.Context(), ops...)
		require.NoError(t, err)
	}
	importer.Shutdown()

	tab, err := app.OpenProject(recipe)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	_, err = app.SyncProjectStore(tab.ID)
	require.NoError(t, err)
	_, err = app.RunChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)

	summary, err := app.OverviewSummary(tab.ID)
	require.NoError(t, err)
	require.NotNil(t, summary.Findings)
	require.Positive(t, *summary.Findings, "the sample holds findings to compare")
	reader, err := app.ReaderFile(tab.ID, readerParityFile)
	require.NoError(t, err)
	require.Positive(t, reader.Findings)

	// `kapi explain` reports the rule count the desktop's Overview reports.
	lookCmd := host.NewEnvCommand(t.Context(), "look")
	lookCmd.Flags().String("project", recipe, "")
	look, err := app.hostEngine().LookProject(lookCmd)
	require.NoError(t, err)
	assert.Equal(t, look.Rules, summary.Rules, "the Overview and `kapi explain` count the same rules")

	// What a push of the project carries, with the voice and terms the
	// desktop's checks ran under at each collection's point.
	op := app.getOpenProject(tab.ID)
	points := app.newPointResolver(op, false)
	pushed := OverviewParityPushed{SourceLanguage: string(op.Project.Defaults.SourceLanguage)}
	var concepts []termtypes.Concept
	for _, row := range summary.FileRows {
		profile := points.at(t.Context(), row.Collection, row.Relative)
		require.NoError(t, points.err)
		require.NotNil(t, profile, "a voice governs %s", row.Relative)
		// The voice as stored, without the times this run stored it at.
		voice := *profile.VoiceOnly()
		voice.CreatedAt, voice.UpdatedAt = time.Time{}, time.Time{}
		at := project.GovernancePoint{Collection: row.Collection, Path: row.Relative}
		rc, err := op.Project.ResolveGovernanceFor(at)
		require.NoError(t, err)
		point := OverviewParityPoint{Name: row.Collection, Coordinates: op.Project.CoordinatesAt(at, rc), Voice: &voice}
		if carried := profile.CarriedTerms(); len(carried.Rules) > 0 {
			point.CarriedFrom, point.Carried = carried.From, carried.Rules
		}
		pushed.Collections = append(pushed.Collections, point)

		tb := points.termsAt(t.Context(), row.Collection, row.Relative)
		require.NoError(t, points.err)
		require.NotNil(t, tb, "terms govern %s", row.Relative)
		list, err := tb.Concepts(t.Context())
		require.NoError(t, err)
		if concepts == nil {
			concepts = list
		}
		assert.Equal(t, concepts, list, "one terms store governs every file")

		var blocks []*model.Block
		_, err = app.runChecks(tab.ID, ProjectFilter{}, checkScope{file: row.Relative, blocks: &blocks})
		require.NoError(t, err)
		item := OverviewParityItem{Name: row.Relative, Format: row.Format, Collection: row.Collection}
		for _, b := range blocks {
			item.Blocks = append(item.Blocks, OverviewParityBlock{ID: b.ID, Translatable: b.Translatable, Runs: b.SourceRuns()})
		}
		pushed.Items = append(pushed.Items, item)
	}
	for i := range concepts {
		concepts[i].CreatedAt, concepts[i].UpdatedAt = time.Time{}, time.Time{}
	}
	pushed.Concepts = concepts

	golden(t, filepath.Join(overviewParityDir, "pushed.json"), pushed)
	golden(t, filepath.Join(overviewParityDir, "overview-summary.json"), OverviewParityView(*summary))
	golden(t, filepath.Join(overviewParityDir, "reader-file.json"), ReaderParityView(*reader))
}

// OverviewParityView is the Overview without the fields the server cannot know: the
// paths on disk, the workspace key of a project the server has not bound,
// when the files were read and checked, the first steps and the assistants.
func OverviewParityView(m screentypes.OverviewSummaryDTO) screentypes.OverviewSummaryDTO {
	m.ProjectKey, m.ReadAt, m.CheckedAt = "", "", ""
	// The first steps and the assistants are read on this machine: the files of
	// the checkout and what the person dismissed. A server has neither.
	m.Steps, m.Assistant = nil, ""
	rows := make([]screentypes.OverviewFileDTO, len(m.FileRows))
	for i, r := range m.FileRows {
		r.Path = ""
		rows[i] = r
	}
	m.FileRows = rows
	return m
}

// ReaderParityView is the Reader without the path on disk and the blocks'
// keys: a push stores a block under its key, so the server's id is the key.
func ReaderParityView(r screentypes.ReaderFileDTO) screentypes.ReaderFileDTO {
	r.Abs = ""
	r.Blocks = slices.Clone(r.Blocks)
	for i := range r.Blocks {
		r.Blocks[i].Key = ""
	}
	return r
}

// golden holds value's JSON to the file at path, or writes it there under
// KAPI_UPDATE_GOLDEN.
func golden(t *testing.T, path string, value any) {
	t.Helper()
	got, err := json.MarshalIndent(value, "", "  ")
	require.NoError(t, err)
	got = append(got, '\n')
	if os.Getenv("KAPI_UPDATE_GOLDEN") != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, got, 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "fixture missing; run with KAPI_UPDATE_GOLDEN=1 to create it")
	assert.Equal(t, string(want), string(got), "%s differs from what the desktop reads; regenerate with KAPI_UPDATE_GOLDEN=1 if the change is intended", path)
}
